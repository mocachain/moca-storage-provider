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
		oldVersions[i] = &corespdb.OldVersion{
			ID:              row.ID,
			ObjectID:        row.ObjectID,
			RedundancyIndex: row.RedundancyIndex,
			Version:         row.Version,
			PieceCount:      row.PieceCount,
		}
	}
	return oldVersions, nil
}

// DeleteOldVersion deletes the record of an old version.
func (s *SpDBImpl) DeleteOldVersion(objectID uint64, redundancyIndex int32, version int64) error {
	return s.db.Where("object_id = ? and redundancy_index = ? and version = ?", objectID, redundancyIndex, version).
		Delete(&OldVersionTable{}).Error
}
