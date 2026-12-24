package sqldb

import (
	"errors"

	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"gorm.io/gorm"

	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
)

// SetPendingIntegrity sets the integrity meta info of the upload of the object.
func (s *SpDBImpl) SetPendingIntegrity(object *storagetypes.ObjectInfo, meta *corespdb.IntegrityMeta) error {
	if !object.GetIsUpdating() {
		return s.SetObjectIntegrity(meta)
	}
	if err := s.keepSealedShadowIntegrity(object, meta.RedundancyIndex); err != nil {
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

// keepSealedShadowIntegrity makes the shadow integrity meta info of an earlier version of the object, which is
// sealed by now, the integrity meta info of the object. That is the version before the one of the object info.
func (s *SpDBImpl) keepSealedShadowIntegrity(object *storagetypes.ObjectInfo, redundancyIndex int32) error {
	meta, err := s.GetShadowObjectIntegrity(object.Id.Uint64(), redundancyIndex)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && meta.Version != object.GetVersion()-1) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.SetObjectIntegrity(&corespdb.IntegrityMeta{
		ObjectID:          meta.ObjectID,
		RedundancyIndex:   meta.RedundancyIndex,
		IntegrityChecksum: meta.IntegrityChecksum,
		PieceChecksumList: meta.PieceChecksumList,
		ObjectSize:        meta.ObjectSize,
	})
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
