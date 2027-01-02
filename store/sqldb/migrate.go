package sqldb

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/store/types"
	"github.com/mocachain/moca-storage-provider/util"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

const (
	SPExitProgressKey          = "sp_exit_progress"
	SwapOutProgressKey         = "swap_out_progress"
	BucketMigrateProgressKey   = "bucket_migrate_progress"
	BucketMigrateGCProgressKey = "bucket_migrate_gc_progress"
)

// UpdateSPExitSubscribeProgress is used to update progress.
// insert a new one if it is not found in db.
func (s *SpDBImpl) UpdateSPExitSubscribeProgress(blockHeight uint64) error {
	var (
		result       *gorm.DB
		queryReturn  *MigrateSubscribeProgressTable
		updateRecord *MigrateSubscribeProgressTable
		needInsert   = false
	)
	queryReturn = &MigrateSubscribeProgressTable{}
	result = s.db.First(queryReturn, "event_name = ?", SPExitProgressKey)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	if result.Error != nil {
		needInsert = errors.Is(result.Error, gorm.ErrRecordNotFound)
	}
	updateRecord = &MigrateSubscribeProgressTable{
		EventName:                 SPExitProgressKey,
		LastSubscribedBlockHeight: blockHeight,
	}

	if needInsert {
		result = s.db.Create(updateRecord)
		if result.Error != nil || result.RowsAffected != 1 {
			return fmt.Errorf("failed to insert record in subscribe progress table: %s", result.Error)
		}
	} else { // update
		result = s.db.Model(&MigrateSubscribeProgressTable{}).
			Where("event_name = ?", SPExitProgressKey).Updates(updateRecord)
		if result.Error != nil {
			return fmt.Errorf("failed to update record in subscribe progress table: %s", result.Error)
		}
	}
	return nil
}

func (s *SpDBImpl) QuerySPExitSubscribeProgress() (uint64, error) {
	var (
		result      *gorm.DB
		queryReturn *MigrateSubscribeProgressTable
	)
	queryReturn = &MigrateSubscribeProgressTable{}
	result = s.db.First(queryReturn, "event_name = ?", SPExitProgressKey)
	if result.Error != nil && errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if result.Error != nil {
		return 0, result.Error
	}
	return queryReturn.LastSubscribedBlockHeight, nil
}

func (s *SpDBImpl) UpdateSwapOutSubscribeProgress(blockHeight uint64) error {
	var (
		result       *gorm.DB
		queryReturn  *MigrateSubscribeProgressTable
		updateRecord *MigrateSubscribeProgressTable
		needInsert   = false
	)
	queryReturn = &MigrateSubscribeProgressTable{}
	result = s.db.First(queryReturn, "event_name = ?", SwapOutProgressKey)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	if result.Error != nil {
		needInsert = errors.Is(result.Error, gorm.ErrRecordNotFound)
	}
	updateRecord = &MigrateSubscribeProgressTable{
		EventName:                 SwapOutProgressKey,
		LastSubscribedBlockHeight: blockHeight,
	}

	if needInsert {
		result = s.db.Create(updateRecord)
		if result.Error != nil || result.RowsAffected != 1 {
			return fmt.Errorf("failed to insert record in subscribe progress table: %s", result.Error)
		}
	} else { // update
		result = s.db.Model(&MigrateSubscribeProgressTable{}).
			Where("event_name = ?", SwapOutProgressKey).Updates(updateRecord)
		if result.Error != nil {
			return fmt.Errorf("failed to update record in subscribe progress table: %s", result.Error)
		}
	}
	return nil
}

func (s *SpDBImpl) QuerySwapOutSubscribeProgress() (uint64, error) {
	var (
		result      *gorm.DB
		queryReturn *MigrateSubscribeProgressTable
	)
	queryReturn = &MigrateSubscribeProgressTable{}
	result = s.db.First(queryReturn, "event_name = ?", SwapOutProgressKey)
	if result.Error != nil && errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if result.Error != nil {
		return 0, result.Error
	}
	return queryReturn.LastSubscribedBlockHeight, nil
}

func (s *SpDBImpl) UpdateBucketMigrateSubscribeProgress(blockHeight uint64) error {
	var (
		result       *gorm.DB
		queryReturn  *MigrateSubscribeProgressTable
		updateRecord *MigrateSubscribeProgressTable
		needInsert   = false
	)
	queryReturn = &MigrateSubscribeProgressTable{}
	result = s.db.First(queryReturn, "event_name = ?", BucketMigrateProgressKey)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	if result.Error != nil {
		needInsert = errors.Is(result.Error, gorm.ErrRecordNotFound)
	}
	updateRecord = &MigrateSubscribeProgressTable{
		EventName:                 BucketMigrateProgressKey,
		LastSubscribedBlockHeight: blockHeight,
	}

	if needInsert {
		result = s.db.Create(updateRecord)
		if result.Error != nil || result.RowsAffected != 1 {
			return fmt.Errorf("failed to insert record in subscribe progress table: %s", result.Error)
		}
	} else { // update
		result = s.db.Model(&MigrateSubscribeProgressTable{}).
			Where("event_name = ?", BucketMigrateProgressKey).Updates(updateRecord)
		if result.Error != nil {
			return fmt.Errorf("failed to update record in subscribe progress table: %s", result.Error)
		}
	}
	return nil
}

func (s *SpDBImpl) UpdateBucketMigrateGCSubscribeProgress(blockHeight uint64) error {
	var (
		result       *gorm.DB
		queryReturn  *MigrateSubscribeProgressTable
		updateRecord *MigrateSubscribeProgressTable
		needInsert   = false
	)
	queryReturn = &MigrateSubscribeProgressTable{}
	result = s.db.First(queryReturn, "event_name = ?", BucketMigrateGCProgressKey)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	if result.Error != nil {
		needInsert = errors.Is(result.Error, gorm.ErrRecordNotFound)
	}
	updateRecord = &MigrateSubscribeProgressTable{
		EventName:                 BucketMigrateGCProgressKey,
		LastSubscribedBlockHeight: blockHeight,
	}

	if needInsert {
		result = s.db.Create(updateRecord)
		if result.Error != nil || result.RowsAffected != 1 {
			return fmt.Errorf("failed to insert record in subscribe progress table: %s", result.Error)
		}
	} else { // update
		result = s.db.Model(&MigrateSubscribeProgressTable{}).
			Where("event_name = ?", BucketMigrateGCProgressKey).Updates(updateRecord)
		if result.Error != nil {
			return fmt.Errorf("failed to update record in subscribe progress table: %s", result.Error)
		}
	}
	return nil
}

func (s *SpDBImpl) QueryBucketMigrateSubscribeProgress() (uint64, error) {
	return s.querySubscribeProgress(BucketMigrateProgressKey)
}

func (s *SpDBImpl) QueryBucketMigrateGCSubscribeProgress() (uint64, error) {
	return s.querySubscribeProgress(BucketMigrateGCProgressKey)
}

// querySubscribeProgress returns the saved block height of the event, or 0 if none is saved.
func (s *SpDBImpl) querySubscribeProgress(eventName string) (uint64, error) {
	var (
		result      *gorm.DB
		queryReturn *MigrateSubscribeProgressTable
	)
	queryReturn = &MigrateSubscribeProgressTable{}
	result = s.db.First(queryReturn, "event_name = ?", eventName)
	if result.Error != nil && errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if result.Error != nil {
		return 0, result.Error
	}
	return queryReturn.LastSubscribedBlockHeight, nil
}

func (s *SpDBImpl) InsertSwapOutUnit(meta *spdb.SwapOutMeta) error {
	var (
		err            error
		result         *gorm.DB
		insertSwapOut  *SwapOutTable
		swapOutMarshal []byte
	)
	if swapOutMarshal, err = json.Marshal(meta.SwapOutMsg); err != nil {
		return err
	}

	insertSwapOut = &SwapOutTable{
		SwapOutKey:       meta.SwapOutKey,
		IsDestSP:         meta.IsDestSP,
		SwapOutMsg:       hex.EncodeToString(swapOutMarshal),
		CompletedGVGList: util.Uint32SliceToString(meta.CompletedGVGs),
	}
	result = s.db.Create(insertSwapOut)
	if result.Error != nil || result.RowsAffected != 1 {
		err = fmt.Errorf("failed to insert swap out table: %s", result.Error)
		return err
	}
	return nil
}

func (s *SpDBImpl) UpdateSwapOutUnitCompletedGVGList(swapOutKey string, completedGVGList []uint32) error {
	result := s.db.Model(&SwapOutTable{}).
		Where("swap_out_key = ? and is_dest_sp = 1", swapOutKey).
		Update("completed_gvg_list", util.Uint32SliceToString(completedGVGList))
	return result.Error
}

func (s *SpDBImpl) ListDestSPSwapOutUnits() ([]*spdb.SwapOutMeta, error) {
	var queryReturns []SwapOutTable
	result := s.db.Where("is_dest_sp = true").Find(&queryReturns)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to list swap out table: %s", result.Error)
	}
	returns := make([]*spdb.SwapOutMeta, 0)
	for _, queryReturn := range queryReturns {
		var (
			err            error
			swapOutMarshal []byte
			completedGVGs  []uint32
		)
		if swapOutMarshal, err = hex.DecodeString(queryReturn.SwapOutMsg); err != nil {
			return nil, err
		}
		swapOut := virtualgrouptypes.MsgSwapOut{}
		if err = json.Unmarshal(swapOutMarshal, &swapOut); err != nil {
			return nil, err
		}
		if completedGVGs, err = util.StringToUint32Slice(queryReturn.CompletedGVGList); err != nil {
			return nil, err
		}
		returns = append(returns, &spdb.SwapOutMeta{
			SwapOutKey:    queryReturn.SwapOutKey,
			IsDestSP:      queryReturn.IsDestSP,
			SwapOutMsg:    &swapOut,
			CompletedGVGs: completedGVGs,
		})
	}
	return returns, nil
}

func (s *SpDBImpl) InsertMigrateGVGUnit(meta *spdb.MigrateGVGUnitMeta) error {
	var (
		result           *gorm.DB
		insertMigrateGVG *MigrateGVGTable
		queryReturn      *MigrateGVGTable
		needInsert       bool
	)
	queryReturn = &MigrateGVGTable{}
	insertMigrateGVG = &MigrateGVGTable{
		MigrateKey:               meta.MigrateGVGKey,
		SwapOutKey:               meta.SwapOutKey,
		GlobalVirtualGroupID:     meta.GlobalVirtualGroupID,
		DestGlobalVirtualGroupID: meta.DestGlobalVirtualGroupID,
		VirtualGroupFamilyID:     meta.VirtualGroupFamilyID,
		BucketID:                 meta.BucketID,
		RedundancyIndex:          meta.RedundancyIndex,

		SrcSPID:              meta.SrcSPID,
		DestSPID:             meta.DestSPID,
		LastMigratedObjectID: meta.LastMigratedObjectID,
		MigrateStatus:        meta.MigrateStatus,
		RetryTime:            meta.RetryTime,
	}
	result = s.db.First(queryReturn, "migrate_key = ?", meta.MigrateGVGKey)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	if result.Error != nil {
		needInsert = errors.Is(result.Error, gorm.ErrRecordNotFound)
	}

	if needInsert {
		result = s.db.Create(insertMigrateGVG)
		if result.Error != nil || result.RowsAffected != 1 {
			return fmt.Errorf("failed to insert record in migrate gvg table: %s", result.Error)
		}
	} else { // update
		result = s.db.Model(&MigrateGVGTable{}).
			Where("migrate_key = ?", meta.MigrateGVGKey).Updates(insertMigrateGVG)
		if result.Error != nil {
			return fmt.Errorf("failed to update record in subscribe progress table: %s", result.Error)
		}
	}

	return nil
}

func (s *SpDBImpl) DeleteMigrateGVGUnit(meta *spdb.MigrateGVGUnitMeta) error {
	var (
		err              error
		result           *gorm.DB
		deleteMigrateGVG *MigrateGVGTable
	)
	deleteMigrateGVG = &MigrateGVGTable{
		MigrateKey: meta.MigrateGVGKey,
	}
	result = s.db.Delete(deleteMigrateGVG)
	if result.Error != nil || result.RowsAffected != 1 {
		err = fmt.Errorf("failed to insert migrate gvg table: %s", result.Error)
		return err
	}
	return nil
}

func (s *SpDBImpl) UpdateMigrateGVGUnitStatus(migrateKey string, migrateStatus int) error {
	if result := s.db.Model(&MigrateGVGTable{}).Where("migrate_key = ?", migrateKey).Updates(&MigrateGVGTable{
		MigrateStatus: migrateStatus,
	}); result.Error != nil {
		return fmt.Errorf("failed to update migrate gvg status: %s", result.Error)
	}
	return nil
}

func (s *SpDBImpl) UpdateMigrateGVGUnitLastMigrateObjectID(migrateKey string, lastMigratedObjectID uint64) error {
	if result := s.db.Model(&MigrateGVGTable{}).Where("migrate_key = ?", migrateKey).Updates(&MigrateGVGTable{
		LastMigratedObjectID: lastMigratedObjectID,
	}); result.Error != nil {
		return fmt.Errorf("failed to update migrate gvg progress: %s", result.Error)
	}
	return nil
}

func (s *SpDBImpl) UpdateMigrateGVGRetryCount(migrateKey string, retryTime int) error {
	if result := s.db.Model(&MigrateGVGTable{}).Where("migrate_key = ?", migrateKey).Updates(&MigrateGVGTable{
		RetryTime: retryTime,
	}); result.Error != nil {
		return fmt.Errorf("failed to update migrate gvg retry time: %s", result.Error)
	}
	return nil
}

func (s *SpDBImpl) UpdateMigrateGVGProgress(migrateKey string, lastMigratedObjectID, migratedBytes uint64) error {
	if result := s.db.Model(&MigrateGVGTable{}).Where("migrate_key = ?", migrateKey).Updates(&MigrateGVGTable{
		LastMigratedObjectID: lastMigratedObjectID,
		MigratedBytesSize:    migratedBytes,
	}); result.Error != nil {
		return fmt.Errorf("failed to update migrate gvg progress: %s", result.Error)
	}
	return nil
}

func (s *SpDBImpl) QueryMigrateGVGUnit(migrateKey string) (*spdb.MigrateGVGUnitMeta, error) {
	var (
		result      *gorm.DB
		queryReturn *MigrateGVGTable
	)
	queryReturn = &MigrateGVGTable{}
	result = s.db.First(queryReturn, "migrate_key = ?", migrateKey)
	if result.Error != nil {
		return nil, result.Error
	}
	return &spdb.MigrateGVGUnitMeta{
		GlobalVirtualGroupID:     queryReturn.GlobalVirtualGroupID,
		DestGlobalVirtualGroupID: queryReturn.DestGlobalVirtualGroupID,
		VirtualGroupFamilyID:     queryReturn.VirtualGroupFamilyID,
		RedundancyIndex:          queryReturn.RedundancyIndex,
		BucketID:                 queryReturn.BucketID,
		SrcSPID:                  queryReturn.SrcSPID,
		DestSPID:                 queryReturn.DestSPID,
		LastMigratedObjectID:     queryReturn.LastMigratedObjectID,
		MigrateStatus:            queryReturn.MigrateStatus,
		RetryTime:                queryReturn.RetryTime,
	}, nil
}

func (s *SpDBImpl) ListMigrateGVGUnitsByBucketID(bucketID uint64) ([]*spdb.MigrateGVGUnitMeta, error) {
	var queryReturns []MigrateGVGTable
	result := s.db.Where("bucket_id = ?", bucketID).Find(&queryReturns)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to query migrate gvg table: %s", result.Error)
	}
	returns := make([]*spdb.MigrateGVGUnitMeta, 0)
	for _, queryReturn := range queryReturns {
		returns = append(returns, &spdb.MigrateGVGUnitMeta{
			GlobalVirtualGroupID:     queryReturn.GlobalVirtualGroupID,
			DestGlobalVirtualGroupID: queryReturn.DestGlobalVirtualGroupID,
			VirtualGroupFamilyID:     queryReturn.VirtualGroupFamilyID,
			RedundancyIndex:          queryReturn.RedundancyIndex,
			BucketID:                 queryReturn.BucketID,
			SrcSPID:                  queryReturn.SrcSPID,
			DestSPID:                 queryReturn.DestSPID,
			LastMigratedObjectID:     queryReturn.LastMigratedObjectID,
			MigrateStatus:            queryReturn.MigrateStatus,
			MigratedBytesSize:        queryReturn.MigratedBytesSize,
		})
	}
	return returns, nil
}

func (s *SpDBImpl) DeleteMigrateGVGUnitsByBucketID(bucketID uint64) error {
	var results []MigrateGVGTable
	result := s.db.Where("bucket_id = ?", bucketID).Find(&results).Delete(&results)
	if result.Error != nil {
		return fmt.Errorf("failed to delete migrate gvg table: %s", result.Error)
	}
	return nil
}

func (s *SpDBImpl) StartBucketMigration(bucketID uint64, block uint64, migrateState int) error {
	err := s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("bucket_id = ?", bucketID).Delete(&MigrateBucketProgressTable{}).Error; err != nil {
			return err
		}
		return tx.Create(&MigrateBucketProgressTable{BucketID: bucketID, SubscribedBlockHeight: block, MigrationState: migrateState}).Error
	})
	if err != nil {
		return fmt.Errorf("failed to start the migration in migrate bucket table: %w", err)
	}
	return nil
}

func (s *SpDBImpl) UpdateBucketMigrationProgress(bucketID uint64, migrateState int) error {
	var (
		result              *gorm.DB
		insertMigrateBucket *MigrateBucketProgressTable
		queryReturn         *MigrateBucketProgressTable
		needInsert          bool
	)
	queryReturn = &MigrateBucketProgressTable{}
	insertMigrateBucket = &MigrateBucketProgressTable{
		BucketID:       bucketID,
		MigrationState: migrateState,
	}
	result = s.db.First(queryReturn, "bucket_id = ?", bucketID)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	if result.Error != nil {
		needInsert = errors.Is(result.Error, gorm.ErrRecordNotFound)
	}

	if needInsert {
		result = s.db.Create(insertMigrateBucket)
		if result.Error != nil || result.RowsAffected != 1 {
			return fmt.Errorf("failed to insert record in migrate bucket table: %s", result.Error)
		}
	} else { // update
		result = s.db.Model(&MigrateBucketProgressTable{}).
			Where("bucket_id = ?", bucketID).Updates(insertMigrateBucket)
		if result.Error != nil {
			return fmt.Errorf("failed to update record in migrate bucket table: %s", result.Error)
		}
	}

	return nil
}

func (s *SpDBImpl) QueryMigrateBucketState(bucketID uint64) (int, error) {
	var (
		result              *gorm.DB
		insertMigrateBucket *MigrateBucketProgressTable
		queryReturn         *MigrateBucketProgressTable
		needInsert          bool
		state               = int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_INIT_UNSPECIFIED)
	)
	queryReturn = &MigrateBucketProgressTable{}
	insertMigrateBucket = &MigrateBucketProgressTable{
		BucketID:       bucketID,
		MigrationState: state,
	}
	result = s.db.First(queryReturn, "bucket_id = ?", bucketID)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return state, result.Error
	}
	if result.Error != nil {
		needInsert = errors.Is(result.Error, gorm.ErrRecordNotFound)
	}

	if needInsert {
		result = s.db.Create(insertMigrateBucket)
		if result.Error != nil || result.RowsAffected != 1 {
			return 0, fmt.Errorf("failed to insert record in migrate bucket table: %s", result.Error)
		}
	} else {
		state = queryReturn.MigrationState
	}

	return state, nil
}

func (s *SpDBImpl) QueryMigrateBucketProgress(bucketID uint64) (*spdb.MigrateBucketProgressMeta, error) {
	var (
		result      *gorm.DB
		queryReturn *MigrateBucketProgressTable
	)

	progress := &spdb.MigrateBucketProgressMeta{}
	queryReturn = &MigrateBucketProgressTable{}
	result = s.db.First(queryReturn, "bucket_id = ?", bucketID)
	if result.Error != nil {
		return &spdb.MigrateBucketProgressMeta{}, result.Error
	}

	progress.BucketID = queryReturn.BucketID
	progress.SubscribedBlockHeight = queryReturn.SubscribedBlockHeight
	progress.LastGcObjectID = queryReturn.LastGcObjectID
	progress.LastGcGvgID = queryReturn.LastGcGvgID
	progress.RecoupQuota = queryReturn.RecoupQuota
	progress.MigrateState = queryReturn.MigrationState

	return progress, nil
}

func (s *SpDBImpl) ListBucketMigrationToConfirm(migrationStates []int) ([]*spdb.MigrateBucketProgressMeta, error) {
	var queryReturns []MigrateBucketProgressTable
	result := s.db.Where("migration_state IN (?)", migrationStates).Find(&queryReturns)
	if result.Error != nil {
		return nil, fmt.Errorf("failed to list bucket migration progress table: %s", result.Error)
	}
	returns := make([]*spdb.MigrateBucketProgressMeta, 0)
	for _, queryReturn := range queryReturns {
		returns = append(returns, &spdb.MigrateBucketProgressMeta{
			BucketID:              queryReturn.BucketID,
			SubscribedBlockHeight: queryReturn.SubscribedBlockHeight,
			MigrateState:          queryReturn.MigrationState,
		})
	}
	return returns, nil
}

// PreDeductBucketMigrationQuota opens the pre-deduction of a bucket migration, in one transaction: the size of the read
// record is deducted from the bucket's quota of the month, the read record is added, and the quota is saved together with
// the migration that it is for. An open pre-deduction of another migration is closed first. It returns false and changes
// nothing if the migration has or had its pre-deduction, and ErrLaterMigration if a later one has or had one.
func (s *SpDBImpl) PreDeductBucketMigrationQuota(migration spdb.BucketMigration, record *spdb.ReadRecord, quota *spdb.BucketQuota) (bool, error) {
	opened := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var progress MigrateBucketProgressTable
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("bucket_id = ?", migration.BucketID).First(&progress).Error
		missing := errors.Is(err, gorm.ErrRecordNotFound)
		if err != nil && !missing {
			return fmt.Errorf("failed to query migrate bucket table: %v", err)
		}
		if migration.StartBlock < progress.PreDeductedStartBlock {
			return ErrLaterMigration
		}
		if progress.PreDeductedDstSPID == migration.DstSPID && progress.PreDeductedStartBlock == migration.StartBlock {
			return nil
		}
		if progress.MigrationState == preDeductedState {
			if _, err = closePreDeduction(tx, &progress); err != nil {
				return err
			}
		}
		// a new month can have begun since the read record got its time, and has taken over the free quota then
		var latest BucketTrafficTable
		if err = lockLatestTraffic(tx, migration.BucketID, &latest); err != nil {
			return fmt.Errorf("failed to query bucket traffic table: %v", err)
		}
		month := max(TimestampYearMonth(record.ReadTimestampUs), latest.Month)
		if err = consumeQuota(tx, month, record, quota); err != nil {
			return err
		}
		if err = addReadRecord(tx, record); err != nil {
			return err
		}
		opened = true
		open := &MigrateBucketProgressTable{
			BucketID:              migration.BucketID,
			MigrationState:        preDeductedState,
			PreDeductedQuota:      record.ReadSize,
			PreDeductedDstSPID:    migration.DstSPID,
			PreDeductedStartBlock: migration.StartBlock,
			PreDeductedMonth:      month,
		}
		if missing {
			err = tx.Create(open).Error
		} else {
			err = tx.Model(&MigrateBucketProgressTable{}).Where("bucket_id = ?", migration.BucketID).
				Select("migration_state", "pre_deducted_quota", "recoup_quota", "pre_deducted_dst_sp_id", "pre_deducted_start_block",
					"pre_deducted_month", "served_bytes").
				Updates(open).Error
		}
		if err != nil {
			return fmt.Errorf("failed to save the pre-deducted quota in migrate bucket table: %v", err)
		}
		return nil
	})
	return opened && err == nil, err
}

// AddBucketMigrationServedBytes adds to the served bytes of the open pre-deduction of a bucket migration, and returns
// false if there is none. A pre-deduction that the version before made names no migration: it gets the name of this one.
func (s *SpDBImpl) AddBucketMigrationServedBytes(migration spdb.BucketMigration, servedBytes uint64) (bool, error) {
	if migration.DstSPID == 0 || migration.StartBlock == 0 {
		return false, fmt.Errorf("the served bytes name no migration of bucket %d", migration.BucketID)
	}
	result := s.db.Model(&MigrateBucketProgressTable{}).
		Where("bucket_id = ? AND migration_state = ?", migration.BucketID, preDeductedState).
		Where("(pre_deducted_dst_sp_id = ? AND pre_deducted_start_block = ?) OR (pre_deducted_dst_sp_id = 0 AND pre_deducted_start_block = 0)",
			migration.DstSPID, migration.StartBlock).
		UpdateColumns(map[string]any{
			"pre_deducted_dst_sp_id":   migration.DstSPID,
			"pre_deducted_start_block": migration.StartBlock,
			"served_bytes":             gorm.Expr("served_bytes + ?", servedBytes),
		})
	if result.Error != nil {
		return false, fmt.Errorf("failed to add served bytes in migrate bucket table: %s", result.Error)
	}
	return result.RowsAffected > 0, nil
}

// RecoupBucketMigrationQuota closes the open pre-deduction of a bucket migration, in one transaction: the pre-deducted
// quota that was not served goes back to the traffic of the bucket, and is saved as the recouped quota with the finished
// state. It returns the quota that went back. It changes nothing if the open pre-deduction is for another migration.
func (s *SpDBImpl) RecoupBucketMigrationQuota(migration spdb.BucketMigration) (uint64, error) {
	var recouped uint64
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var progress MigrateBucketProgressTable
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("bucket_id = ?", migration.BucketID).First(&progress).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("failed to query migrate bucket table: %v", err)
		}
		if progress.MigrationState != preDeductedState {
			return nil
		}
		named := progress.PreDeductedDstSPID != 0 || progress.PreDeductedStartBlock != 0
		if named && (progress.PreDeductedDstSPID != migration.DstSPID ||
			migration.StartBlock != 0 && progress.PreDeductedStartBlock != migration.StartBlock) {
			return nil
		}
		recouped, err = closePreDeduction(tx, &progress)
		return err
	})
	if err != nil {
		return 0, err
	}
	return recouped, nil
}

// preDeductedState is the state of a bucket whose quota is pre-deducted for a migration away from this sp.
const preDeductedState = int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_PRE_DEDUCT_QUOTA_DONE)

// closePreDeduction does what RecoupBucketMigrationQuota does to the open pre-deduction in progress, a locked row.
func closePreDeduction(tx *gorm.DB, progress *MigrateBucketProgressTable) (recouped uint64, err error) {
	if progress.PreDeductedQuota > progress.ServedBytes {
		if recouped, err = returnPreDeductedQuota(tx, progress, progress.PreDeductedQuota-progress.ServedBytes); err != nil {
			return 0, err
		}
	}
	err = tx.Model(&MigrateBucketProgressTable{}).Where("bucket_id = ?", progress.BucketID).
		Select("recoup_quota", "migration_state").Updates(MigrateBucketProgressTable{
		RecoupQuota:    recouped,
		MigrationState: int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED),
	}).Error
	if err != nil {
		return 0, fmt.Errorf("failed to update record in migrate bucket table: %v", err)
	}
	return recouped, nil
}

// returnPreDeductedQuota gives pre-deducted quota that was not served back to the latest traffic of the bucket, and
// returns how much. In the month of the deduction it is taken off the consumed quota, and so is quota whose month is not
// saved: the version before saved none. In a later month see returnQuotaOfAnEarlierMonth.
func returnPreDeductedQuota(tx *gorm.DB, progress *MigrateBucketProgressTable, quota uint64) (uint64, error) {
	var traffic BucketTrafficTable
	if err := lockLatestTraffic(tx, progress.BucketID, &traffic); err != nil {
		return 0, fmt.Errorf("failed to query bucket traffic table: %v", err)
	}
	var err error
	sameMonth := progress.PreDeductedMonth == traffic.Month && traffic.Month == GetCurrentYearMonth()
	if progress.PreDeductedMonth == "" || sameMonth {
		err = returnConsumedQuota(tx, &traffic, quota)
	} else {
		quota, err = returnQuotaOfAnEarlierMonth(tx, &traffic, progress.PreDeductedMonth, quota)
	}
	if err != nil {
		return 0, fmt.Errorf("failed to update bucket traffic table: %v", err)
	}
	return quota, nil
}

// bucketMigrationGCStates are the states of a bucket whose gc has started and is not finished.
var bucketMigrationGCStates = []int{
	int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_GC_DOING),
	int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING),
}

// StartBucketMigrationGC sets the state of a bucket that has moved away from this sp to SRC_SP_GC_DOING. It does so
// from the states of a source sp, of a finished migration and of the gc, and for a bucket without a record. The other
// ones belong to a migration to this sp: it returns false for them and changes nothing. completedBlock is the block in
// which the bucket moved away: if a later migration has or had a pre-deduction it returns ErrLaterMigration.
func (s *SpDBImpl) StartBucketMigrationGC(bucketID, completedBlock uint64) (bool, error) {
	gcDoing := int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_GC_DOING)
	started := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var progress MigrateBucketProgressTable
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("bucket_id = ?", bucketID).First(&progress).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			started = true
			return tx.Create(&MigrateBucketProgressTable{BucketID: bucketID, MigrationState: gcDoing}).Error
		}
		if err != nil {
			return err
		}
		if progress.PreDeductedStartBlock > completedBlock {
			return ErrLaterMigration
		}
		started = slices.Contains(append([]int{
			int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_INIT_UNSPECIFIED),
			int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_PRE_DEDUCT_QUOTA_DONE),
			int(types.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED),
		}, bucketMigrationGCStates...), progress.MigrationState)
		if !started {
			return nil
		}
		return tx.Model(&MigrateBucketProgressTable{}).Where("bucket_id = ?", bucketID).Update("migration_state", gcDoing).Error
	})
	if err != nil {
		return false, fmt.Errorf("failed to start the gc in migrate bucket table: %w", err)
	}
	return started, nil
}

func (s *SpDBImpl) UpdateBucketMigrationGCProgress(progressMeta spdb.MigrateBucketProgressMeta) error {
	result := s.db.Model(&MigrateBucketProgressTable{}).
		Where("bucket_id = ? AND migration_state IN ?", progressMeta.BucketID, bucketMigrationGCStates).
		Updates(&MigrateBucketProgressTable{
			MigrationState:   progressMeta.MigrateState,
			TotalGvgNum:      progressMeta.TotalGvgNum,
			GcFinishedGvgNum: progressMeta.GcFinishedGvgNum,
			LastGcGvgID:      progressMeta.LastGcGvgID,
			LastGcObjectID:   progressMeta.LastGcObjectID,
		})
	if result.Error != nil {
		return fmt.Errorf("failed to update record in migrate bucket table: %w", result.Error)
	}
	return nil
}

func (s *SpDBImpl) UpdateBucketMigrationMigratingProgress(bucketID uint64, gvgUnits uint32, gvgUnitsFinished uint32) error {
	var (
		result              *gorm.DB
		insertMigrateBucket *MigrateBucketProgressTable
		queryReturn         *MigrateBucketProgressTable
		needInsert          bool
	)
	queryReturn = &MigrateBucketProgressTable{}
	insertMigrateBucket = &MigrateBucketProgressTable{
		BucketID:               bucketID,
		TotalGvgNum:            gvgUnits,
		MigratedFinishedGvgNum: gvgUnitsFinished,
	}
	result = s.db.First(queryReturn, "bucket_id = ?", bucketID)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	if result.Error != nil {
		needInsert = errors.Is(result.Error, gorm.ErrRecordNotFound)
	}

	if needInsert {
		result = s.db.Create(insertMigrateBucket)
		if result.Error != nil || result.RowsAffected != 1 {
			return fmt.Errorf("failed to insert record in migrate bucket table: %s", result.Error)
		}
	} else { // update
		result = s.db.Model(&MigrateBucketProgressTable{}).
			Where("bucket_id = ?", bucketID).Updates(insertMigrateBucket)
		if result.Error != nil {
			return fmt.Errorf("failed to update record in migrate bucket table: %s", result.Error)
		}
	}

	return nil
}

func (s *SpDBImpl) DeleteMigrateBucket(bucketID uint64) error {
	var results []MigrateBucketProgressTable
	result := s.db.Where("bucket_id = ?", bucketID).Find(&results).Delete(&results)
	if result.Error != nil {
		return fmt.Errorf("failed to delete migrate bucket table: %s", result.Error)
	}
	return nil
}
