package sqldb

import (
	"errors"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mocachain/moca-storage-provider/core/spdb"
)

// GCObjectBlockHeightKey is the event name of the gc object block height in the subscribe progress table.
const GCObjectBlockHeightKey = "gc_object_block_height"

// InsertGCObjectProgress is used to insert gc object progress.
func (s *SpDBImpl) InsertGCObjectProgress(gcMeta *spdb.GCObjectMeta) error {
	if result := s.db.Create(&GCObjectProgressTable{
		TaskKey:               gcMeta.TaskKey,
		StartGCBlockID:        gcMeta.StartBlockHeight,
		EndGCBlockID:          gcMeta.EndBlockHeight,
		CurrentGCBlockID:      0,
		LastDeletedObjectID:   0,
		CreateTimestampSecond: GetCurrentUnixTime(),
		UpdateTimestampSecond: GetCurrentUnixTime(),
	}); result.Error != nil || result.RowsAffected != 1 {
		return fmt.Errorf("failed to insert gc record: %s", result.Error)
	}
	return nil
}

// DeleteGCObjectProgress is used to delete gc object task.
func (s *SpDBImpl) DeleteGCObjectProgress(taskKey string) error {
	return s.db.Delete(&GCObjectProgressTable{
		TaskKey: taskKey, // should be the primary key
	}).Error
}

func (s *SpDBImpl) UpdateGCObjectProgress(gcMeta *spdb.GCObjectMeta) error {
	if result := s.db.Model(&GCObjectProgressTable{}).Where("task_key = ?", gcMeta.TaskKey).Updates(&GCObjectProgressTable{
		CurrentGCBlockID:      gcMeta.CurrentBlockHeight,
		LastDeletedObjectID:   gcMeta.LastDeletedObjectID,
		UpdateTimestampSecond: GetCurrentUnixTime(),
	}); result.Error != nil {
		return fmt.Errorf("failed to update gc task record: %s", result.Error)
	}
	return nil
}

func (s *SpDBImpl) GetGCMetasToGC(limit int) ([]*spdb.GCObjectMeta, error) {
	var (
		result        *gorm.DB
		gcProgresses  []GCObjectProgressTable
		returnGCMetas []*spdb.GCObjectMeta
	)
	result = s.db.Order("update_timestamp_second DESC").Limit(limit).Find(&gcProgresses)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to query gc table: %s", result.Error)
	}
	for _, g := range gcProgresses {
		returnGCMetas = append(returnGCMetas, &spdb.GCObjectMeta{
			TaskKey:             g.TaskKey,
			StartBlockHeight:    g.StartGCBlockID,
			EndBlockHeight:      g.EndGCBlockID,
			CurrentBlockHeight:  g.CurrentGCBlockID,
			LastDeletedObjectID: g.LastDeletedObjectID,
		})
	}
	return returnGCMetas, nil
}

// SetGCObjectBlockHeight saves the block height after the last block range that was handed out to gc.
func (s *SpDBImpl) SetGCObjectBlockHeight(blockHeight uint64) error {
	return s.db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&MigrateSubscribeProgressTable{
		EventName:                 GCObjectBlockHeightKey,
		LastSubscribedBlockHeight: blockHeight,
	}).Error
}

// GetGCObjectBlockHeight returns the saved block height, or 0 if none is saved.
func (s *SpDBImpl) GetGCObjectBlockHeight() (uint64, error) {
	progress := &MigrateSubscribeProgressTable{}
	err := s.db.First(progress, "event_name = ?", GCObjectBlockHeightKey).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	return progress.LastSubscribedBlockHeight, err
}
