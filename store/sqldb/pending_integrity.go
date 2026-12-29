package sqldb

import (
	"bytes"
	"database/sql"
	"errors"
	"fmt"

	"github.com/mocachain/moca-common/go/hash"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/util"
)

var errLaterUpdate = errors.New("the SP has the integrity meta info of a later update of the object")

// SetPendingIntegrity sets the integrity meta info of the upload of the object. For an update, the one of an earlier
// update that it replaces is recorded as an old version, and the one of a later update stays, with an error.
func (s *SpDBImpl) SetPendingIntegrity(object *storagetypes.ObjectInfo, meta *corespdb.IntegrityMeta) error {
	if !object.GetIsUpdating() {
		integrity := *meta
		integrity.Version = object.GetVersion()
		return s.SetObjectIntegrity(&integrity)
	}
	// a shadow integrity meta info of the version before is the one of the sealed version
	if err := s.PromoteShadowObjectIntegrity(object.Id.Uint64(), meta.RedundancyIndex, object.GetVersion()-1); err != nil {
		return err
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		row := &ShadowIntegrityMetaTable{}
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("object_id = ? and redundancy_index = ?", object.Id.Uint64(), meta.RedundancyIndex).Take(row).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && row.Version > object.GetVersion() {
			return errLaterUpdate
		}
		if err == nil && row.Version < object.GetVersion() {
			if err = recordOldVersion(tx, row.ObjectID, row.RedundancyIndex, row.Version, row.PieceChecksumList); err != nil {
				return err
			}
		}
		return (&SpDBImpl{db: tx}).SetShadowObjectIntegrity(&corespdb.ShadowIntegrityMeta{
			ObjectID:          meta.ObjectID,
			RedundancyIndex:   meta.RedundancyIndex,
			IntegrityChecksum: meta.IntegrityChecksum,
			PieceChecksumList: meta.PieceChecksumList,
			Version:           object.GetVersion(),
			ObjectSize:        meta.ObjectSize,
		})
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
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

// DropPendingIntegrity deletes the integrity meta info of the upload of an object that is being updated.
func (s *SpDBImpl) DropPendingIntegrity(object *storagetypes.ObjectInfo, redundancyIndex int32) error {
	if !object.GetIsUpdating() {
		return nil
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
	return s.db.Transaction(func(tx *gorm.DB) error {
		return replaceIntegrity(tx, newIntegrityMetaTable(meta), false)
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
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
	return s.db.Transaction(func(tx *gorm.DB) error {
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
		err = replaceIntegrity(tx, &IntegrityMetaTable{
			ObjectID:          row.ObjectID,
			RedundancyIndex:   row.RedundancyIndex,
			IntegrityChecksum: row.IntegrityChecksum,
			PieceChecksumList: row.PieceChecksumList,
			ObjectSize:        row.ObjectSize,
			Version:           &row.Version,
		}, true)
		if err != nil {
			return err
		}
		return tx.Delete(row).Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}

// replaceIntegrity makes the row the integrity meta info of the object, and records those of earlier versions as old
// versions. If the SP has the one of a later version, that one stays, and the version of the row is recorded as an old
// version. isUpdate tells that the version of the row is an update that is sealed now: then all rows without a version are
// of the version before.
func replaceIntegrity(tx *gorm.DB, row *IntegrityMetaTable, isUpdate bool) error {
	tableName := GetIntegrityMetasTableName(row.ObjectID)
	var stored []*IntegrityMetaTable
	err := tx.Table(tableName).Clauses(clause.Locking{Strength: "UPDATE"}).Where("object_id = ?", row.ObjectID).Find(&stored).Error
	if err != nil {
		return err
	}
	for _, other := range stored {
		if other.Version != nil && *other.Version > *row.Version {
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
	// a row of a later version that was inserted after the read stays. MySQL sets the columns in the order in which gorm
	// writes them, by their names, so that the version is the last one
	set := make(map[string]interface{})
	for _, column := range []string{"integrity_checksum", "object_size", "piece_checksum_list", "version"} {
		set[column] = gorm.Expr(fmt.Sprintf("IF(version > VALUES(version), %[1]s, VALUES(%[1]s))", column))
	}
	if err = tx.Table(tableName).Clauses(clause.OnConflict{DoUpdates: clause.Assignments(set)}).Create(row).Error; err != nil {
		return err
	}
	after := &IntegrityMetaTable{}
	err = tx.Table(tableName).Select("version").Where("object_id = ? and redundancy_index = ?", row.ObjectID, row.RedundancyIndex).Take(after).Error
	if err != nil || after.Version == nil || *after.Version <= *row.Version {
		return err
	}
	return recordOldVersion(tx, row.ObjectID, row.RedundancyIndex, *row.Version, row.PieceChecksumList)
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
		IntegrityChecksum: integrityChecksum,
	})
}
