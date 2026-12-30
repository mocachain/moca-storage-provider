package sqldb

import (
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
)

// ListOldVersion lists the old versions that follow the id and were replaced at the time or earlier, in the order
// of their ids and up to the limit.
func (s *SpDBImpl) ListOldVersion(afterID uint64, replacedAt int64, limit int) ([]*corespdb.OldVersion, error) {
	var rows []*OldVersionTable
	err := s.db.Where("id > ? and replaced_at <= ?", afterID, replacedAt).Order("id").Limit(limit).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	oldVersions := make([]*corespdb.OldVersion, len(rows))
	for i, row := range rows {
		oldVersions[i] = row.toOldVersion()
	}
	return oldVersions, nil
}

// GetOldVersion gets the record of an old version.
func (s *SpDBImpl) GetOldVersion(objectID uint64, redundancyIndex int32, version int64) (*corespdb.OldVersion, error) {
	row := &OldVersionTable{}
	err := s.db.Where("object_id = ? and redundancy_index = ? and version = ?", objectID, redundancyIndex, version).Take(row).Error
	if err != nil {
		return nil, err
	}
	return row.toOldVersion(), nil
}

func (row *OldVersionTable) toOldVersion() *corespdb.OldVersion {
	return &corespdb.OldVersion{
		ID:              row.ID,
		ObjectID:        row.ObjectID,
		RedundancyIndex: row.RedundancyIndex,
		Version:         row.Version,
		PieceCount:      row.PieceCount,
		ReplacedAt:      row.ReplacedAt,
	}
}

// DeleteOldVersion deletes the record of an old version.
func (s *SpDBImpl) DeleteOldVersion(objectID uint64, redundancyIndex int32, version int64) error {
	return s.db.Where("object_id = ? and redundancy_index = ? and version = ?", objectID, redundancyIndex, version).
		Delete(&OldVersionTable{}).Error
}
