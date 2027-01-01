package manager

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"
	"github.com/mocachain/moca-storage-provider/util"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

func (m *ManageModular) getSPID() (uint32, error) {
	if m.spID != 0 {
		return m.spID, nil
	}
	spInfo, err := m.baseApp.Consensus().QuerySP(context.Background(), m.baseApp.OperatorAddress())
	if err != nil {
		return 0, err
	}
	m.spID = spInfo.GetId()
	return m.spID, nil
}

// NotifyMigrateSwapOut is used to receive migrate gvg task from src sp.
func (m *ManageModular) NotifyMigrateSwapOut(ctx context.Context, swapOut *virtualgrouptypes.MsgSwapOut) error {
	var (
		err      error
		selfSPID uint32
	)
	if m.spExitScheduler == nil {
		log.CtxError(ctx, "sp exit scheduler has no init")
		return ErrNotifyMigrateSwapOut
	}
	selfSPID, err = m.getSPID()
	if err != nil {
		log.CtxErrorw(ctx, "failed to get self sp id", "error", err)
		return err
	}
	if selfSPID != swapOut.SuccessorSpId {
		log.CtxErrorw(ctx, "successor sp id is mismatch", "self_sp_id", selfSPID, "swap_out_successor_sp_id", swapOut.SuccessorSpId)
		return fmt.Errorf("successor sp id is mismatch")
	}

	return m.spExitScheduler.AddSwapOutToTaskRunner(swapOut)
}

// NotifyPreMigrateBucketAndDeductQuota is used to notify record bucket is migrating. It takes one notice at a time. The
// quota is deducted once for each migration of the bucket.
func (m *ManageModular) NotifyPreMigrateBucketAndDeductQuota(ctx context.Context, migration spdb.BucketMigration) (*gfsptask.GfSpBucketQuotaInfo, error) {
	var (
		state      int
		err        error
		bucketSize uint64
		bucketID   = migration.BucketID
		quota      = &gfsptask.GfSpBucketQuotaInfo{}
	)
	if migration.DstSPID == 0 || migration.StartBlock == 0 {
		return quota, fmt.Errorf("the notice names no migration of bucket %d", bucketID)
	}
	m.preMigrateMux.Lock()
	defer m.preMigrateMux.Unlock()

	if state, err = m.baseApp.GfSpDB().QueryMigrateBucketState(bucketID); err != nil {
		log.CtxErrorw(ctx, "failed to query migrate bucket state", "error", err)
		return quota, err
	}
	if migrationRunning(state) || state == int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_COMPLETE_TX_EVENT_DONE) {
		// the dest sp sends the notice again
		return quota, fmt.Errorf("the migration of bucket %d to this sp has not ended here yet", bucketID)
	}

	// get bucket quota and check, lock quota
	if bucketSize, err = m.getBucketTotalSize(ctx, bucketID); err != nil {
		return quota, err
	}

	if quota, err = m.baseApp.GfSpClient().GetLatestBucketReadQuota(ctx, bucketID); err != nil {
		log.CtxErrorw(ctx, "failed to get bucket read quota", "bucket_id", bucketID, "error", err)
		return quota, err
	}

	readTimestampUs := sqldb.GetCurrentTimestampUs()
	yearMonth := sqldb.TimeToYearMonth(sqldb.TimestampUsToTime(readTimestampUs))

	bucketTraffic, err := m.baseApp.GfSpDB().GetBucketTraffic(bucketID, yearMonth)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		log.CtxErrorw(ctx, "failed to get bucket traffic", "bucket_id", bucketID, "error", err)
		return quota, err
	}

	bucketInfo, err := m.baseApp.Consensus().QueryBucketInfoById(ctx, bucketID)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get bucketInfo on chain", "bucket_id", bucketID, "error", err)
		return quota, err
	}
	spID, err := m.getSPID()
	if err != nil {
		return quota, err
	}
	primarySPID, err := util.GetBucketPrimarySPID(ctx, m.baseApp.Consensus(), bucketInfo)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get the primary sp of the bucket", "bucket_id", bucketID, "error", err)
		return quota, err
	}
	if primarySPID != spID {
		return quota, fmt.Errorf("bucket %d is at sp %d, not at this sp", bucketID, primarySPID)
	}
	readRecord := &spdb.ReadRecord{
		BucketID:        bucketID,
		ReadSize:        bucketSize,
		ReadTimestampUs: readTimestampUs,
	}
	bucketQuota := &spdb.BucketQuota{
		ChargedQuotaSize:     bucketInfo.GetChargedReadQuota(),
		MonthlyFreeQuotaSize: m.spMonthlyFreeQuota,
	}

	// init the bucket traffic table when checking quota for the first time
	if bucketTraffic == nil {
		if bucketQuota.FreeQuotaSize, err = m.baseApp.Consensus().QuerySPFreeQuota(ctx, m.baseApp.OperatorAddress()); err != nil {
			return quota, err
		}
		// only need to set the free quota when init the traffic table for every month
		if err = m.baseApp.GfSpDB().InitBucketTraffic(readRecord, bucketQuota); err != nil {
			log.CtxErrorw(ctx, "failed to init bucket traffic", "error", err)
			return quota, err
		}
	}

	opened, err := m.baseApp.GfSpDB().PreDeductBucketMigrationQuota(migration, readRecord, bucketQuota)
	if err != nil {
		log.CtxErrorw(ctx, "failed to pre deduct the quota of the bucket migration", "migration", migration, "error", err)
		return quota, err
	}
	if !opened {
		log.CtxInfow(ctx, "the bucket has already notified", "migration", migration)
		return quota, fmt.Errorf("the bucket has already notified, pre deduct quota done")
	}
	return quota, nil
}

// NotifyPostMigrateBucketAndRecoupQuota is used to notify src sp that a bucket migration has ended. If it was not
// finished, the src sp gives back the quota that it pre-deducted and has not served to the dest sp, and closes the
// pre-deduction. It goes by its own count of the served bytes, not by what the dest sp reports as migrated.
func (m *ManageModular) NotifyPostMigrateBucketAndRecoupQuota(ctx context.Context, migration spdb.BucketMigration, bmInfo *gfsptask.GfSpBucketMigrationInfo) (*gfsptask.GfSpBucketQuotaInfo, error) {
	bucketID := migration.BucketID
	if migration.DstSPID == 0 {
		return &gfsptask.GfSpBucketQuotaInfo{}, fmt.Errorf("the notice names no migration of bucket %d", bucketID)
	}

	latestQuota, err := m.baseApp.GfSpClient().GetLatestBucketReadQuota(ctx, bucketID)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get bucket read quota", "bucket_id", bucketID, "error", err)
		return latestQuota, err
	}
	// If dest sp notify src sp migration succeed, bucket migration gc trigger by bucket migration complete event in src sp
	if bmInfo.GetFinished() {
		return latestQuota, nil
	}

	extraQuota, err := m.baseApp.GfSpDB().RecoupBucketMigrationQuota(migration)
	if err != nil {
		log.CtxErrorw(ctx, "failed to recoup extra quota to user", "bucket_id", bucketID, "error", err)
		return latestQuota, err
	}
	log.CtxInfow(ctx, "succeed to close the pre-deduction of the bucket migration", "migration", migration,
		"extra_quota", extraQuota, "reported_migrated_bytes", bmInfo.GetMigratedBytesSize())
	return latestQuota, nil
}

// getBucketTotalSize return the total size of the bucket
func (m *ManageModular) getBucketTotalSize(ctx context.Context, bucketID uint64) (uint64, error) {
	var (
		bucketSizeStr string
		bucketSize    uint64
		err           error
	)

	if bucketSizeStr, err = m.baseApp.GfSpClient().GetBucketSize(ctx, bucketID); err != nil {
		log.CtxErrorw(ctx, "failed to get bucket size", "bucket_id", bucketID, "error", err)
		return 0, err
	}
	if bucketSize, err = util.StringToUint64(bucketSizeStr); err != nil {
		log.CtxErrorw(ctx, "failed to convert bucket size to uint64", "bucket_id",
			bucketID, "bucket_size", bucketSizeStr, "error", err)
		return 0, err
	}
	return bucketSize, nil
}
