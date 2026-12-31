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

// NotifyPreMigrateBucketAndDeductQuota is used to notify record bucket is migrating. It takes one notice at a time.
func (m *ManageModular) NotifyPreMigrateBucketAndDeductQuota(ctx context.Context, bucketID uint64) (*gfsptask.GfSpBucketQuotaInfo, error) {
	var (
		state      int
		err        error
		bucketSize uint64
		quota      = &gfsptask.GfSpBucketQuotaInfo{}
	)
	m.preMigrateMux.Lock()
	defer m.preMigrateMux.Unlock()

	if state, err = m.baseApp.GfSpDB().QueryMigrateBucketState(bucketID); err != nil {
		log.CtxErrorw(ctx, "failed to query migrate bucket state", "error", err)
		return quota, err
	}
	if state == int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_PRE_DEDUCT_QUOTA_DONE) {
		log.CtxInfow(ctx, "the bucket has already notified", "bucket_id", bucketID)
		return quota, fmt.Errorf("the bucket has already notified, pre deduct quota done")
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

	// init the bucket traffic table when checking quota for the first time
	if bucketTraffic == nil {
		readRecord := &spdb.ReadRecord{
			BucketID:        bucketID,
			ReadTimestampUs: readTimestampUs,
		}

		freeQuotaSize, querySPFreeQuotaErr := m.baseApp.Consensus().QuerySPFreeQuota(ctx, m.baseApp.OperatorAddress())
		if querySPFreeQuotaErr != nil {
			return quota, querySPFreeQuotaErr
		}

		var chargedQuotaSize uint64
		bucketInfo, queryBucketInfoErr := m.baseApp.Consensus().QueryBucketInfoById(ctx, bucketID)
		if queryBucketInfoErr != nil {
			log.Errorw("failed to get bucketInfo on chain", "bucket_id", bucketID, "error", err)
			chargedQuotaSize = 0
		} else {
			chargedQuotaSize = bucketInfo.ChargedReadQuota
		}

		// only need to set the free quota when init the traffic table for every month
		err = m.baseApp.GfSpDB().InitBucketTraffic(readRecord, &spdb.BucketQuota{
			ChargedQuotaSize:     chargedQuotaSize,
			FreeQuotaSize:        freeQuotaSize,
			MonthlyFreeQuotaSize: m.spMonthlyFreeQuota,
		})
		if err != nil {
			log.CtxErrorw(ctx, "failed to init bucket traffic", "error", err)
			return quota, err
		}
	}

	// reduce quota, sql db
	if err = m.baseApp.GfSpClient().DeductQuotaForBucketMigrate(ctx, bucketID, bucketSize, quota.GetMonth()); err != nil {
		log.CtxErrorw(ctx, "failed to get bucket read quota", "bucket_id", bucketID, "error", err)
		return quota, err
	}

	// update state
	if err = m.baseApp.GfSpDB().UpdateBucketMigrationPreDeductedQuota(bucketID, bucketSize, int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_PRE_DEDUCT_QUOTA_DONE)); err != nil {
		log.CtxErrorw(ctx, "failed to update migrate bucket state and deduct quota", "bucket_id", bucketID, "error", err)
		// if failed to update migrate bucket state, recoup quota and return error
		if quotaUpdateErr := m.baseApp.GfSpClient().RecoupQuota(ctx, bucketID, bucketSize, quota.GetMonth()); quotaUpdateErr != nil {
			log.CtxErrorw(ctx, "failed to recoup extra quota to user", "error", quotaUpdateErr)
		}
		return quota, err
	}

	return quota, nil
}

// NotifyPostMigrateBucketAndRecoupQuota is used to notify src sp that a bucket migration has ended. If it was not
// finished, the src sp gives back the quota that it pre-deducted and has not served to the dest sp, and closes the
// pre-deduction. It goes by its own count of the served bytes, not by what the dest sp reports as migrated.
func (m *ManageModular) NotifyPostMigrateBucketAndRecoupQuota(ctx context.Context, bmInfo *gfsptask.GfSpBucketMigrationInfo) (*gfsptask.GfSpBucketQuotaInfo, error) {
	bucketID := bmInfo.GetBucketId()

	latestQuota, err := m.baseApp.GfSpClient().GetLatestBucketReadQuota(ctx, bucketID)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get bucket read quota", "bucket_id", bucketID, "error", err)
		return latestQuota, err
	}
	// If dest sp notify src sp migration succeed, bucket migration gc trigger by bucket migration complete event in src sp
	if bmInfo.GetFinished() {
		return latestQuota, nil
	}

	extraQuota, err := m.baseApp.GfSpDB().RecoupBucketMigrationQuota(bucketID, latestQuota.GetMonth())
	if err != nil {
		log.CtxErrorw(ctx, "failed to recoup extra quota to user", "bucket_id", bucketID, "error", err)
		return latestQuota, err
	}
	log.CtxInfow(ctx, "succeed to close the pre-deduction of the bucket migration", "bucket_id", bucketID,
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
