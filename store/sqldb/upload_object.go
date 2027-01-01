package sqldb

import (
	"fmt"

	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/core/piecestore"
	corespdb "github.com/mocachain/moca-storage-provider/core/spdb"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"
	"github.com/mocachain/moca-storage-provider/util"
)

// InsertUploadProgress inserts the upload progress of the object. A progress that is not of the update that the
// object info is of belongs to an earlier upload: it is deleted first, with the pending integrity of the primary SP.
func (s *SpDBImpl) InsertUploadProgress(object *storagetypes.ObjectInfo, isAgentUpload bool) error {
	objectID := object.Id.Uint64()
	var sameUpdate int64
	err := s.db.Model(&UploadObjectProgressTable{}).
		Where("object_id = ? and object_updated_at = ?", objectID, object.GetUpdatedAt()).Count(&sameUpdate).Error
	if err == nil && sameUpdate == 0 {
		if err = s.DeleteUploadProgress(objectID); err == nil && object.GetIsUpdating() {
			err = s.DropPendingIntegrity(object, piecestore.PrimarySPRedundancyIndex)
		}
	}
	if err != nil {
		return fmt.Errorf("failed to delete the upload record of an earlier upload: %s", err)
	}
	taskState := storetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED
	if result := s.db.Create(&UploadObjectProgressTable{
		ObjectID:              objectID,
		ObjectUpdatedAt:       object.GetUpdatedAt(),
		TaskState:             int32(taskState),
		IsAgentUpload:         isAgentUpload,
		TaskStateDescription:  taskState.String(),
		CreateTimestampSecond: GetCurrentUnixTime(),
		UpdateTimestampSecond: GetCurrentUnixTime(),
	}); result.Error != nil || result.RowsAffected != 1 {
		return fmt.Errorf("failed to insert upload record: %s", result.Error)
	}
	return nil
}

func (s *SpDBImpl) DeleteUploadProgress(objectID uint64) error {
	return s.db.Delete(&UploadObjectProgressTable{
		ObjectID: objectID, // should be the primary key
	}).Error
}

func (s *SpDBImpl) UpdateUploadProgress(uploadMeta *corespdb.UploadObjectMeta) error {
	if len(uploadMeta.SecondaryEndpoints) != 0 {
		if result := s.db.Model(&UploadObjectProgressTable{}).Where("object_id = ?", uploadMeta.ObjectID).
			Updates(&UploadObjectProgressTable{
				TaskState:             int32(uploadMeta.TaskState),
				TaskStateDescription:  uploadMeta.TaskState.String(),
				GlobalVirtualGroupID:  uploadMeta.GlobalVirtualGroupID,
				ErrorDescription:      uploadMeta.ErrorDescription,
				SecondaryEndpoints:    util.JoinWithComma(uploadMeta.SecondaryEndpoints),
				SecondarySignatures:   util.BytesSliceToString(uploadMeta.SecondarySignatures),
				UpdateTimestampSecond: GetCurrentUnixTime(),
			}); result.Error != nil || result.RowsAffected != 1 {
			return fmt.Errorf("failed to update upload task record: %s", result.Error)
		}
	} else {
		if result := s.db.Model(&UploadObjectProgressTable{}).Where("object_id = ?", uploadMeta.ObjectID).
			Updates(&UploadObjectProgressTable{
				TaskState:             int32(uploadMeta.TaskState),
				TaskStateDescription:  uploadMeta.TaskState.String(),
				ErrorDescription:      uploadMeta.ErrorDescription,
				UpdateTimestampSecond: GetCurrentUnixTime(),
			}); result.Error != nil || result.RowsAffected != 1 {
			return fmt.Errorf("failed to update upload task record: %s", result.Error)
		}
	}
	return nil
}

func (s *SpDBImpl) GetUploadState(objectID uint64) (storetypes.TaskState, string, error) {
	queryReturn := &UploadObjectProgressTable{}
	result := s.db.First(queryReturn, "object_id = ?", objectID)
	if result.Error != nil {
		return storetypes.TaskState_TASK_STATE_INIT_UNSPECIFIED, "failed to query upload table", fmt.Errorf(
			"failed to query upload table: %s", result.Error)
	}
	return storetypes.TaskState(queryReturn.TaskState), queryReturn.ErrorDescription, nil
}

// GetUploadProgress returns the upload progress of the object. Without one, the error is gorm.ErrRecordNotFound.
func (s *SpDBImpl) GetUploadProgress(objectID uint64) (*corespdb.UploadObjectMeta, error) {
	progress := &UploadObjectProgressTable{}
	if err := s.db.Take(progress, "object_id = ?", objectID).Error; err != nil {
		return nil, fmt.Errorf("failed to query upload table: %w", err)
	}
	// a list that does not decode is incomplete, and does not verify
	secondarySignatures, _ := util.StringToBytesSlice(progress.SecondarySignatures)
	return &corespdb.UploadObjectMeta{
		ObjectID:              progress.ObjectID,
		TaskState:             storetypes.TaskState(progress.TaskState),
		GlobalVirtualGroupID:  progress.GlobalVirtualGroupID,
		SecondaryEndpoints:    util.SplitByComma(progress.SecondaryEndpoints),
		SecondarySignatures:   secondarySignatures,
		ErrorDescription:      progress.ErrorDescription,
		CreateTimeStampSecond: progress.CreateTimestampSecond,
		IsAgentUpload:         progress.IsAgentUpload,
		ObjectUpdatedAt:       progress.ObjectUpdatedAt,
	}, nil
}

func (s *SpDBImpl) GetUploadMetasToReplicate(limit int, timeoutSecond int64) ([]*corespdb.UploadObjectMeta, error) {
	var (
		result                  *gorm.DB
		uploadObjectProgresses  []UploadObjectProgressTable
		returnUploadObjectMetas []*corespdb.UploadObjectMeta
	)
	result = s.db.Where("task_state IN ?", []string{
		util.Uint32ToString(uint32(storetypes.TaskState_TASK_STATE_UPLOAD_OBJECT_DONE)),
		util.Uint32ToString(uint32(storetypes.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING)),
	}).Order("update_timestamp_second DESC").Limit(limit).Find(&uploadObjectProgresses)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to query upload table: %s", result.Error)
	}
	expired := GetCurrentUnixTime() - timeoutSecond
	for _, u := range uploadObjectProgresses {
		if expired > u.UpdateTimestampSecond {
			break
		}
		returnUploadObjectMetas = append(returnUploadObjectMetas, &corespdb.UploadObjectMeta{
			ObjectID:              u.ObjectID,
			CreateTimeStampSecond: u.CreateTimestampSecond,
			IsAgentUpload:         u.IsAgentUpload,
			ObjectUpdatedAt:       u.ObjectUpdatedAt,
		})
	}
	return returnUploadObjectMetas, nil
}

func (s *SpDBImpl) GetUploadMetasToSeal(limit int, timeoutSecond int64) ([]*corespdb.UploadObjectMeta, error) {
	var (
		result                  *gorm.DB
		uploadObjectProgresses  []UploadObjectProgressTable
		returnUploadObjectMetas []*corespdb.UploadObjectMeta
	)
	result = s.db.Where("task_state IN ?", []string{
		util.Uint32ToString(uint32(storetypes.TaskState_TASK_STATE_REPLICATE_OBJECT_DONE)),
		util.Uint32ToString(uint32(storetypes.TaskState_TASK_STATE_SEAL_OBJECT_DOING)),
	}).Order("update_timestamp_second DESC").Limit(limit).Find(&uploadObjectProgresses)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to query upload table: %s", result.Error)
	}
	expired := GetCurrentUnixTime() - timeoutSecond
	for _, u := range uploadObjectProgresses {
		if expired > u.UpdateTimestampSecond {
			break
		}
		secondarySignatures, err := util.StringToBytesSlice(u.SecondarySignatures)
		if err != nil {
			return nil, err
		}
		returnUploadObjectMetas = append(returnUploadObjectMetas, &corespdb.UploadObjectMeta{
			ObjectID:              u.ObjectID,
			GlobalVirtualGroupID:  u.GlobalVirtualGroupID,
			SecondaryEndpoints:    util.SplitByComma(u.SecondaryEndpoints),
			SecondarySignatures:   secondarySignatures,
			CreateTimeStampSecond: u.CreateTimestampSecond,
			IsAgentUpload:         u.IsAgentUpload,
			ObjectUpdatedAt:       u.ObjectUpdatedAt,
		})
	}
	return returnUploadObjectMetas, nil
}

func (s *SpDBImpl) GetUploadMetasToReplicateByStartTS(limit int, startTS int64) ([]*corespdb.UploadObjectMeta, error) {
	var (
		result                  *gorm.DB
		uploadObjectProgresses  []UploadObjectProgressTable
		returnUploadObjectMetas []*corespdb.UploadObjectMeta
	)
	result = s.db.Where("task_state IN ? and create_timestamp_second > ?", []string{
		util.Uint32ToString(uint32(storetypes.TaskState_TASK_STATE_UPLOAD_OBJECT_DONE)),
		util.Uint32ToString(uint32(storetypes.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING)),
		util.Uint32ToString(uint32(storetypes.TaskState_TASK_STATE_REPLICATE_OBJECT_ERROR)),
	}, startTS).Order("create_timestamp_second ASC").Limit(limit).Find(&uploadObjectProgresses)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to query upload table: %s", result.Error)
	}
	for _, u := range uploadObjectProgresses {
		secondarySignatures, err := util.StringToBytesSlice(u.SecondarySignatures)
		if err != nil {
			return nil, err
		}
		returnUploadObjectMetas = append(returnUploadObjectMetas, &corespdb.UploadObjectMeta{
			ObjectID:              u.ObjectID,
			GlobalVirtualGroupID:  u.GlobalVirtualGroupID,
			SecondaryEndpoints:    util.SplitByComma(u.SecondaryEndpoints),
			SecondarySignatures:   secondarySignatures,
			CreateTimeStampSecond: u.CreateTimestampSecond,
			IsAgentUpload:         u.IsAgentUpload,
			ObjectUpdatedAt:       u.ObjectUpdatedAt,
		})
	}
	return returnUploadObjectMetas, nil
}

func (s *SpDBImpl) GetUploadMetasToSealByStartTS(limit int, startTS int64) ([]*corespdb.UploadObjectMeta, error) {
	var (
		result                  *gorm.DB
		uploadObjectProgresses  []UploadObjectProgressTable
		returnUploadObjectMetas []*corespdb.UploadObjectMeta
	)
	result = s.db.Where("task_state IN ? and create_timestamp_second > ?", []string{
		util.Uint32ToString(uint32(storetypes.TaskState_TASK_STATE_REPLICATE_OBJECT_DONE)),
		util.Uint32ToString(uint32(storetypes.TaskState_TASK_STATE_SEAL_OBJECT_DOING)),
		util.Uint32ToString(uint32(storetypes.TaskState_TASK_STATE_SEAL_OBJECT_ERROR)),
	}, startTS).Order("create_timestamp_second ASC").Limit(limit).Find(&uploadObjectProgresses)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to query upload table: %s", result.Error)
	}
	for _, u := range uploadObjectProgresses {
		secondarySignatures, err := util.StringToBytesSlice(u.SecondarySignatures)
		if err != nil {
			return nil, err
		}
		returnUploadObjectMetas = append(returnUploadObjectMetas, &corespdb.UploadObjectMeta{
			ObjectID:              u.ObjectID,
			GlobalVirtualGroupID:  u.GlobalVirtualGroupID,
			SecondaryEndpoints:    util.SplitByComma(u.SecondaryEndpoints),
			SecondarySignatures:   secondarySignatures,
			CreateTimeStampSecond: u.CreateTimestampSecond,
			IsAgentUpload:         u.IsAgentUpload,
			ObjectUpdatedAt:       u.ObjectUpdatedAt,
		})
	}
	return returnUploadObjectMetas, nil
}

func (s *SpDBImpl) GetUploadMetasToRejectUnsealByRangeTS(limit int, startTS int64, endTS int64) ([]*corespdb.UploadObjectMeta, error) {
	var (
		result                  *gorm.DB
		uploadObjectProgresses  []UploadObjectProgressTable
		returnUploadObjectMetas []*corespdb.UploadObjectMeta
	)
	result = s.db.Where("create_timestamp_second > ? and create_timestamp_second <= ?",
		startTS, endTS).Order("create_timestamp_second ASC").Limit(limit).Find(&uploadObjectProgresses)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to query upload table: %s", result.Error)
	}
	for _, u := range uploadObjectProgresses {
		// a list that does not decode is incomplete, and does not verify
		secondarySignatures, _ := util.StringToBytesSlice(u.SecondarySignatures)
		returnUploadObjectMetas = append(returnUploadObjectMetas, &corespdb.UploadObjectMeta{
			ObjectID:              u.ObjectID,
			GlobalVirtualGroupID:  u.GlobalVirtualGroupID,
			SecondaryEndpoints:    util.SplitByComma(u.SecondaryEndpoints),
			SecondarySignatures:   secondarySignatures,
			CreateTimeStampSecond: u.CreateTimestampSecond,
			IsAgentUpload:         u.IsAgentUpload,
			ObjectUpdatedAt:       u.ObjectUpdatedAt,
		})
	}
	return returnUploadObjectMetas, nil
}
