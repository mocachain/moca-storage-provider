package sqldb

import (
	"bytes"
	"database/sql"
	"errors"

	"github.com/mocachain/moca-common/go/hash"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/util"
)

var errLaterUpdate = errors.New("the SP has the integrity meta info of a later update of the object")

// integrityTransactionAttempts is how often the steps of a transaction run if MySQL ends it because of a deadlock.
const integrityTransactionAttempts = 10

// integrityTransaction runs the steps in one transaction. When MySQL ends it to resolve a deadlock with another one, the
// steps run again in a new transaction.
func (s *SpDBImpl) integrityTransaction(steps func(tx *gorm.DB) error) (err error) {
	for range integrityTransactionAttempts {
		err = s.db.Transaction(steps, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
		if MysqlErrCode(err) != ErrDeadlockCode {
			return err
		}
	}
	return err
}

// SetPendingIntegrity sets the integrity meta info of the upload of the object. For an update, the one of an earlier
// update that it replaces is recorded as an old version, and the one of a later update stays, with an error.
func (s *SpDBImpl) SetPendingIntegrity(object *storagetypes.ObjectInfo, meta *corespdb.IntegrityMeta) error {
	if !object.GetIsUpdating() {
		integrity := *meta
		integrity.Version = object.GetVersion()
		return s.SetObjectIntegrity(&integrity)
	}
	return s.integrityTransaction(func(tx *gorm.DB) error {
		pending := newShadowIntegrityMetaTable(&corespdb.ShadowIntegrityMeta{
			ObjectID:          object.Id.Uint64(),
			RedundancyIndex:   meta.RedundancyIndex,
			IntegrityChecksum: meta.IntegrityChecksum,
			PieceChecksumList: meta.PieceChecksumList,
			Version:           object.GetVersion(),
			ObjectSize:        meta.ObjectSize,
		})
		// with the row in place, the lock on it makes concurrent calls run one after the other, the first ones too
		err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(pending).Error
		if err != nil {
			return err
		}
		stored := &ShadowIntegrityMetaTable{}
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("object_id = ? and redundancy_index = ?", pending.ObjectID, pending.RedundancyIndex).Take(stored).Error
		if err != nil {
			return err
		}
		switch {
		case stored.Version > pending.Version:
			return errLaterUpdate
		case stored.Version == pending.Version-1:
			// the version before an update is the sealed one
			err = replaceIntegrity(tx, stored.toIntegrityMetaTable(), true)
		case stored.Version < pending.Version:
			err = recordOldVersion(tx, stored.ObjectID, stored.RedundancyIndex, stored.Version, stored.PieceChecksumList)
		}
		if err != nil {
			return err
		}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(pending).Error
	})
}

// GetPendingIntegrity gets the integrity meta info of the upload of the object by redundancy index.
func (s *SpDBImpl) GetPendingIntegrity(object *storagetypes.ObjectInfo, redundancyIndex int32) (*corespdb.IntegrityMeta, error) {
	if !object.GetIsUpdating() {
		return s.GetObjectIntegrity(object.Id.Uint64(), redundancyIndex)
	}
	meta, err := s.GetShadowObjectIntegrity(object.Id.Uint64(), redundancyIndex)
	if err != nil {
		return nil, err
	}
	if meta.Version != object.GetVersion() {
		return nil, gorm.ErrRecordNotFound
	}
	return &corespdb.IntegrityMeta{
		ObjectID:          meta.ObjectID,
		RedundancyIndex:   meta.RedundancyIndex,
		IntegrityChecksum: meta.IntegrityChecksum,
		PieceChecksumList: meta.PieceChecksumList,
		ObjectSize:        meta.ObjectSize,
		Version:           meta.Version,
	}, nil
}

// AppendPendingPieceChecksum appends to the PieceChecksumList of the upload of the object, or creates it.
func (s *SpDBImpl) AppendPendingPieceChecksum(object *storagetypes.ObjectInfo, redundancyIndex int32, checksum []byte, dataLength uint64) error {
	if !object.GetIsUpdating() {
		return s.UpdatePieceChecksum(object.Id.Uint64(), redundancyIndex, checksum, dataLength)
	}
	meta, err := s.GetPendingIntegrity(object, redundancyIndex)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		meta, err = &corespdb.IntegrityMeta{ObjectID: object.Id.Uint64(), RedundancyIndex: redundancyIndex}, nil
	}
	if err != nil {
		return err
	}
	meta.PieceChecksumList = append(meta.PieceChecksumList, checksum)
	meta.ObjectSize += dataLength
	return s.SetPendingIntegrity(object, meta)
}

// DropPendingIntegrity deletes the integrity meta info of the upload of the object.
func (s *SpDBImpl) DropPendingIntegrity(object *storagetypes.ObjectInfo, redundancyIndex int32) error {
	if !object.GetIsUpdating() {
		return s.DeleteObjectIntegrity(object.Id.Uint64(), redundancyIndex)
	}
	return s.DeleteShadowObjectIntegrity(object.Id.Uint64(), redundancyIndex, object.GetVersion())
}

// GetSealedIntegrity gets the integrity meta info of the sealed object: the one whose piece checksums make the integrity
// checksum that the object has on chain. If only the shadow integrity meta info of the sealed version does, it becomes the
// one of the object.
func (s *SpDBImpl) GetSealedIntegrity(object *storagetypes.ObjectInfo, redundancyIndex int32) (*corespdb.IntegrityMeta, error) {
	objectID, sealed := object.Id.Uint64(), util.GetExpectedChecksum(object.GetChecksums(), redundancyIndex)
	meta, err := s.getIntegrityOfChecksum(objectID, redundancyIndex, sealed)
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return meta, err
	}
	shadow, err := s.GetShadowObjectIntegrity(objectID, redundancyIndex)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err == nil && shadow.Version == object.GetVersion() && bytes.Equal(hash.GenerateIntegrityHash(shadow.PieceChecksumList), sealed) {
		if err = s.PromoteShadowObjectIntegrity(objectID, redundancyIndex, shadow.Version); err != nil {
			return nil, err
		}
	}
	// another caller might have made the shadow integrity meta info the one of the object since the first read
	return s.getIntegrityOfChecksum(objectID, redundancyIndex, sealed)
}

// getIntegrityOfChecksum gets the integrity meta info of the object if its piece checksums make the integrity checksum.
func (s *SpDBImpl) getIntegrityOfChecksum(objectID uint64, redundancyIndex int32, integrityChecksum []byte) (*corespdb.IntegrityMeta, error) {
	meta, err := s.GetObjectIntegrity(objectID, redundancyIndex)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(hash.GenerateIntegrityHash(meta.PieceChecksumList), integrityChecksum) {
		return nil, gorm.ErrRecordNotFound
	}
	meta.IntegrityChecksum = integrityChecksum
	return meta, nil
}

// SetSealedIntegrity makes the integrity meta info of the sealed version the one of the object, and records those of
// earlier versions that it replaces as old versions. If the SP has the one of a later version, that one stays, and the
// given version is recorded as an old version.
func (s *SpDBImpl) SetSealedIntegrity(meta *corespdb.IntegrityMeta) error {
	return s.integrityTransaction(func(tx *gorm.DB) error {
		return replaceIntegrity(tx, newIntegrityMetaTable(meta), false)
	})
}

// PromoteShadowObjectIntegrity makes the shadow integrity meta info of the version the integrity meta info of the
// object, and records the version before it as an old version. Without a shadow integrity meta info of the version it
// does nothing. If the SP has the integrity meta info of a later version, that one stays, and the version of the shadow
// integrity meta info is recorded as an old version.
func (s *SpDBImpl) PromoteShadowObjectIntegrity(objectID uint64, redundancyIndex int32, version int64) error {
	shadow, err := s.GetShadowObjectIntegrity(objectID, redundancyIndex)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && shadow.Version != version) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.integrityTransaction(func(tx *gorm.DB) error {
		row := &ShadowIntegrityMetaTable{}
		// the lock on the row makes concurrent calls run one after the other
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("object_id = ? and redundancy_index = ? and version = ?", objectID, redundancyIndex, version).Take(row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		err = replaceIntegrity(tx, row.toIntegrityMetaTable(), true)
		if err != nil {
			return err
		}
		return tx.Delete(row).Error
	})
}

// replaceIntegrity makes the row the integrity meta info of the object, and records those of earlier versions as old
// versions. If the SP has the one of a later version, that one stays, and the version of the row is recorded as an old
// version. isUpdate tells that the version of the row is an update that is sealed now: then all rows without a version are
// of the version before.
func replaceIntegrity(tx *gorm.DB, row *IntegrityMetaTable, isUpdate bool) error {
	stored, err := lockIntegrity(tx, row)
	if err != nil {
		return err
	}
	tableName := GetIntegrityMetasTableName(row.ObjectID)
	for _, other := range stored {
		if other.Version != nil && *other.Version > *row.Version {
			err = tx.Table(tableName).Where("version = ?", *row.Version).Delete(row).Error
			if err != nil {
				return err
			}
			return recordOldVersion(tx, row.ObjectID, row.RedundancyIndex, *row.Version, row.PieceChecksumList)
		}
	}
	for _, other := range stored {
		// the update might have moved the SP to another redundancy index
		isMoved := other.RedundancyIndex != row.RedundancyIndex
		version := *row.Version - 1
		if other.Version != nil {
			version = *other.Version
		} else if isMoved && !isUpdate {
			continue
		}
		if version < 0 || version == *row.Version {
			continue
		}
		err = recordOldVersion(tx, other.ObjectID, other.RedundancyIndex, version, other.PieceChecksumList)
		if err == nil && isMoved {
			err = tx.Table(tableName).Delete(other).Error
		}
		if err != nil {
			return err
		}
	}
	return tx.Table(tableName).Clauses(clause.OnConflict{UpdateAll: true}).Create(row).Error
}

// lockIntegrity locks the integrity meta infos of the object and returns them. If there is none for the redundancy index
// of the row, it inserts the row first: with the lock on it, concurrent calls run one after the other.
func lockIntegrity(tx *gorm.DB, row *IntegrityMetaTable) ([]*IntegrityMetaTable, error) {
	tableName := GetIntegrityMetasTableName(row.ObjectID)
	for {
		var stored []*IntegrityMetaTable
		err := tx.Table(tableName).Clauses(clause.Locking{Strength: "UPDATE"}).Where("object_id = ?", row.ObjectID).Find(&stored).Error
		if err != nil {
			return nil, err
		}
		for _, other := range stored {
			if other.RedundancyIndex == row.RedundancyIndex {
				return stored, nil
			}
		}
		if err = tx.Table(tableName).Clauses(clause.OnConflict{DoNothing: true}).Create(row).Error; err != nil {
			return nil, err
		}
	}
}

// recordOldVersion records a version whose pieces are deleted after the keep time. A version that is recorded already
// keeps its piece count and its time.
func recordOldVersion(tx *gorm.DB, objectID uint64, redundancyIndex int32, version int64, pieceChecksumList string) error {
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&OldVersionTable{
		ObjectID:        objectID,
		RedundancyIndex: redundancyIndex,
		Version:         version,
		PieceCount:      uint32(len(util.SplitByComma(pieceChecksumList))),
		ReplacedAt:      GetCurrentUnixTime(),
	}).Error
}

// SetPendingIntegrityChecksum sets the integrity checksum of the upload of the object.
func (s *SpDBImpl) SetPendingIntegrityChecksum(object *storagetypes.ObjectInfo, redundancyIndex int32, integrityChecksum []byte) error {
	if !object.GetIsUpdating() {
		return s.UpdateIntegrityChecksum(&corespdb.IntegrityMeta{
			ObjectID:          object.Id.Uint64(),
			RedundancyIndex:   redundancyIndex,
			IntegrityChecksum: integrityChecksum,
		})
	}
	return s.UpdateShadowIntegrityChecksum(&corespdb.ShadowIntegrityMeta{
		ObjectID:          object.Id.Uint64(),
		RedundancyIndex:   redundancyIndex,
		Version:           object.GetVersion(),
		IntegrityChecksum: integrityChecksum,
	})
}
