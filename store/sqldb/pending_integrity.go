package sqldb

import (
	"bytes"
	"errors"

	"github.com/mocachain/moca-common/go/hash"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/util"
)

// SetPendingIntegrity sets the integrity meta info of the upload of the object.
func (s *SpDBImpl) SetPendingIntegrity(object *storagetypes.ObjectInfo, meta *corespdb.IntegrityMeta) error {
	if !object.GetIsUpdating() {
		return s.SetObjectIntegrity(meta)
	}
	// a shadow integrity meta info of the version before is the one of the sealed version
	if err := s.PromoteShadowObjectIntegrity(object.Id.Uint64(), meta.RedundancyIndex, object.GetVersion()-1); err != nil {
		return err
	}
	return s.SetShadowObjectIntegrity(&corespdb.ShadowIntegrityMeta{
		ObjectID:          meta.ObjectID,
		RedundancyIndex:   meta.RedundancyIndex,
		IntegrityChecksum: meta.IntegrityChecksum,
		PieceChecksumList: meta.PieceChecksumList,
		Version:           object.GetVersion(),
		ObjectSize:        meta.ObjectSize,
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

// GetSealedIntegrity gets the integrity meta info whose piece checksums make the given integrity checksum, which is
// the one of the sealed object. If only the shadow integrity meta info does, it becomes the one of the object.
func (s *SpDBImpl) GetSealedIntegrity(objectID uint64, redundancyIndex int32, integrityChecksum []byte) (*corespdb.IntegrityMeta, error) {
	meta, err := s.GetObjectIntegrity(objectID, redundancyIndex)
	if err == nil && bytes.Equal(hash.GenerateIntegrityHash(meta.PieceChecksumList), integrityChecksum) {
		meta.IntegrityChecksum = integrityChecksum
		return meta, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	shadow, err := s.GetShadowObjectIntegrity(objectID, redundancyIndex)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(hash.GenerateIntegrityHash(shadow.PieceChecksumList), integrityChecksum) {
		return nil, gorm.ErrRecordNotFound
	}
	shadow.IntegrityChecksum = integrityChecksum
	return s.promoteShadowIntegrity(shadow)
}

// PromoteShadowObjectIntegrity makes the shadow integrity meta info of the version the integrity meta info of the
// object, and records the version before it as an old version. Without a shadow integrity meta info of the
// version it does nothing.
func (s *SpDBImpl) PromoteShadowObjectIntegrity(objectID uint64, redundancyIndex int32, version int64) error {
	shadow, err := s.GetShadowObjectIntegrity(objectID, redundancyIndex)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && shadow.Version != version) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.promoteShadowIntegrity(shadow)
	return err
}

// promoteShadowIntegrity records the integrity meta info that the SP has of the version before the shadow one as
// an old version, makes the shadow integrity meta info the one of the object, and deletes the shadow one.
func (s *SpDBImpl) promoteShadowIntegrity(shadow *corespdb.ShadowIntegrityMeta) (*corespdb.IntegrityMeta, error) {
	replaced := &IntegrityMetaTable{}
	query := s.db.Table(GetIntegrityMetasTableName(shadow.ObjectID)).Where("object_id = ?", shadow.ObjectID)
	if shadow.RedundancyIndex == piecestore.PrimarySPRedundancyIndex {
		query = query.Where("redundancy_index = ?", piecestore.PrimarySPRedundancyIndex)
	} else {
		// a secondary SP might have stored the version before for another redundancy index
		query = query.Where("redundancy_index <> ?", piecestore.PrimarySPRedundancyIndex)
	}
	err := query.Take(replaced).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err == nil {
		// an old version that is recorded already keeps its piece count and its time
		err = s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&OldVersionTable{
			ObjectID:        shadow.ObjectID,
			RedundancyIndex: replaced.RedundancyIndex,
			Version:         shadow.Version - 1,
			PieceCount:      uint32(len(util.SplitByComma(replaced.PieceChecksumList))),
			ReplacedAt:      GetCurrentUnixTime(),
		}).Error
		if err == nil && replaced.RedundancyIndex != shadow.RedundancyIndex {
			err = s.DeleteObjectIntegrity(shadow.ObjectID, replaced.RedundancyIndex)
		}
		if err != nil {
			return nil, err
		}
	}
	meta := &corespdb.IntegrityMeta{
		ObjectID:          shadow.ObjectID,
		RedundancyIndex:   shadow.RedundancyIndex,
		IntegrityChecksum: shadow.IntegrityChecksum,
		PieceChecksumList: shadow.PieceChecksumList,
		ObjectSize:        shadow.ObjectSize,
	}
	if err = s.SetObjectIntegrity(meta); err != nil {
		return nil, err
	}
	return meta, s.DeleteShadowObjectIntegrity(shadow.ObjectID, shadow.RedundancyIndex, shadow.Version)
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
