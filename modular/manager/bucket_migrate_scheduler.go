package manager

import (
	"cmp"
	"container/list"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"cosmossdk.io/math"
	sdkmath "cosmossdk.io/math"
	"github.com/0xPolygon/polygon-edge/bls"
	"github.com/cometbft/cometbft/votepool"

	sdk "github.com/cosmos/cosmos-sdk/types"
	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/gfspvgmgr"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	"github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"
	"github.com/mocachain/moca-storage-provider/util"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

const (
	bucketCacheSize   = int(100)
	bucketCacheExpire = 30 * time.Minute

	SigExpireTimeSecond    = 60 * 60
	migrateGVGTaskMaxRetry = int(5)
	blockInterval          = 4 * time.Second

	// settleMaxRounds bounds the wait for a source sp that cannot be told how a cancelled or rejected migration
	// ended: it is told in the 1st, 2nd, 4th, 8th round of the subscribe loop and so on, for the last time in this one.
	settleMaxRounds = 1 << 12

	// maxGCWait is the longest wait of the gc of a migrated bucket after a failed run
	maxGCWait = 24 * time.Hour

	// before it ends a migration on the chain, a plan asks up to indexWaitNumber times more for the block that the chain has
	indexWaitNumber   = 10
	indexWaitInterval = time.Second

	// createdGVGMaxWait is how long a gvg that was created and cannot be picked is waited for before another is created
	createdGVGMaxWait = time.Hour
)

var _ vgmgr.GVGPickFilter = &PickDestGVGFilter{}

// PickDestGVGFilter is used to pick dest gvg for bucket migrate.
type PickDestGVGFilter struct {
	expectedFamilyID       uint32
	expectedSecondarySPIDs []uint32
	expectedMinFreeSize    uint64
}

func NewPickDestGVGFilter(familyID uint32, secondarySPIDs []uint32, minFreeSize uint64) *PickDestGVGFilter {
	return &PickDestGVGFilter{expectedFamilyID: familyID, expectedSecondarySPIDs: secondarySPIDs, expectedMinFreeSize: minFreeSize}
}

func (f *PickDestGVGFilter) CheckFamily(familyID uint32) bool {
	if f.expectedFamilyID == 0 {
		return true
	}
	return f.expectedFamilyID == familyID
}

func (f *PickDestGVGFilter) CheckGVG(gvgMeta *vgmgr.GlobalVirtualGroupMeta) bool {
	if len(f.expectedSecondarySPIDs) == len(gvgMeta.SecondarySPIDs) {
		if gvgMeta.UsedStorageSize+2*f.expectedMinFreeSize > gvgMeta.StakingStorageSize {
			return false
		}
		for index, expectedSPID := range f.expectedSecondarySPIDs {
			if expectedSPID != gvgMeta.SecondarySPIDs[index] {
				return false
			}
		}
		return true
	}
	return false
}

// CheckGVGMetaConsistent verifies whether expectedSPGVGList completely matches with the migrateGVGUnitMeta loaded from the database.
func CheckGVGMetaConsistent(chainMetaList []*virtualgrouptypes.GlobalVirtualGroup, dbMetaList []*spdb.MigrateGVGUnitMeta) bool {
	if len(chainMetaList) == len(dbMetaList) {
		chainGVGMap := make(map[uint32]*virtualgrouptypes.GlobalVirtualGroup)
		dbGVGMap := make(map[uint32]*spdb.MigrateGVGUnitMeta)
		for _, gvg := range chainMetaList {
			chainGVGMap[gvg.GetId()] = gvg
		}
		for _, dbGVG := range dbMetaList {
			dbGVGMap[dbGVG.GlobalVirtualGroupID] = dbGVG
		}

		for _, chainGVG := range chainMetaList {
			_, ok := dbGVGMap[chainGVG.GetId()]
			if !ok {
				return false
			}
		}

		for _, dbGVG := range dbMetaList {
			_, ok := chainGVGMap[dbGVG.GlobalVirtualGroupID]
			if !ok {
				return false
			}
		}

		return true
	}
	return false
}

// savedUnitsUsable reports whether a plan can continue from the units saved for a bucket: they cover the gvgs of the
// bucket on chain, and none carries the dest sp id as its dest gvg id. A dest gvg whose id is the same number belongs to
// the dest sp.
func (s *BucketMigrateScheduler) savedUnitsUsable(chainMetaList []*virtualgrouptypes.GlobalVirtualGroup, dbMetaList []*spdb.MigrateGVGUnitMeta) (bool, error) {
	for _, dbGVG := range dbMetaList {
		if dbGVG.DestGlobalVirtualGroupID != dbGVG.DestSPID {
			continue
		}
		destGVG, err := s.manager.baseApp.Consensus().QueryGlobalVirtualGroup(context.Background(), dbGVG.DestGlobalVirtualGroupID)
		if err != nil {
			return false, err
		}
		if destGVG.GetPrimarySpId() != dbGVG.DestSPID {
			return false, nil
		}
	}
	return CheckGVGMetaConsistent(chainMetaList, dbMetaList), nil
}

// BucketMigrateExecutePlan is used to manage bucket migrate process.
type BucketMigrateExecutePlan struct {
	manager        *ManageModular
	scheduler      *BucketMigrateScheduler
	bucketID       uint64
	taskCreateTime int64                                   // the create time of its migrate gvg tasks, 0 before the first one is pushed
	startBlock     uint64                                  // the block of the event that started the migration, 0 if it is not known
	gvgUnitMap     map[uint32]*BucketMigrateGVGExecuteUnit // gvgID -> BucketMigrateGVGExecuteUnit
	ctx            context.Context                         // done once the plan is stopped
	cancel         context.CancelFunc
	srcSP          *sptypes.StorageProvider
	mux            sync.Mutex // held while the plan schedules, takes a report or completes; protects the units' progress
}

func newBucketMigrateExecutePlan(manager *ManageModular, bucketID uint64, scheduler *BucketMigrateScheduler, srcSp *sptypes.StorageProvider) *BucketMigrateExecutePlan {
	ctx, cancel := context.WithCancel(context.Background())
	executePlan := &BucketMigrateExecutePlan{
		manager:    manager,
		scheduler:  scheduler,
		bucketID:   bucketID,
		gvgUnitMap: make(map[uint32]*BucketMigrateGVGExecuteUnit),
		ctx:        ctx,
		cancel:     cancel,
		srcSP:      srcSp,
	}

	return executePlan
}

// migratedUnits returns the number of units that are migrated.
func (plan *BucketMigrateExecutePlan) migratedUnits() int {
	migrated := 0
	for _, unit := range plan.gvgUnitMap {
		if unit.MigrateStatus == Migrated {
			migrated++
		}
	}
	return migrated
}

// storeToDB persist the BucketMigrateExecutePlan to the database
func (plan *BucketMigrateExecutePlan) storeToDB() error {
	var err error
	for _, migrateGVGUnit := range plan.gvgUnitMap {
		if err = plan.manager.baseApp.GfSpDB().InsertMigrateGVGUnit(&spdb.MigrateGVGUnitMeta{
			MigrateGVGKey:            migrateGVGUnit.Key(),
			GlobalVirtualGroupID:     migrateGVGUnit.SrcGVG.GetId(),
			DestGlobalVirtualGroupID: migrateGVGUnit.DestGVG.GetId(),
			VirtualGroupFamilyID:     migrateGVGUnit.SrcGVG.GetFamilyId(),
			RedundancyIndex:          piecestore.PrimarySPRedundancyIndex,
			BucketID:                 migrateGVGUnit.BucketID,
			SrcSPID:                  migrateGVGUnit.SrcSP.GetId(),
			DestSPID:                 migrateGVGUnit.DestSP.GetId(),
			LastMigratedObjectID:     migrateGVGUnit.LastMigratedObjectID,
			MigrateStatus:            int(migrateGVGUnit.MigrateStatus),
		}); err != nil {
			log.Errorw("failed to store to db", "error", err)
			return err
		}
	}
	return nil
}

// UpdateMigrateGVGLastMigratedObjectID persistent user updates and periodic progress reporting by Executor
func (plan *BucketMigrateExecutePlan) UpdateMigrateGVGLastMigratedObjectID(migrateKey string, lastMigratedObjectID uint64) error {
	err := plan.manager.baseApp.GfSpDB().UpdateMigrateGVGUnitLastMigrateObjectID(migrateKey, lastMigratedObjectID)
	if err != nil {
		log.Errorw("failed to update migrate gvg progress", "migrate_key", migrateKey, "error", err)
		return err
	}
	return nil
}

func (plan *BucketMigrateExecutePlan) UpdateMigrateGVGRetryCount(migrateKey string, retryTime int) error {
	err := plan.manager.baseApp.GfSpDB().UpdateMigrateGVGRetryCount(migrateKey, retryTime)
	if err != nil {
		log.Errorw("failed to update migrate gvg retry time", "migrate_key", migrateKey, "error", err)
		return err
	}
	return nil
}

// QueryMigrateGVG Query migrate GVG unit
func (plan *BucketMigrateExecutePlan) QueryMigrateGVG(migrateKey string) (*spdb.MigrateGVGUnitMeta, error) {
	gvgMeta, err := plan.manager.baseApp.GfSpDB().QueryMigrateGVGUnit(migrateKey)
	if err != nil {
		log.Errorw("failed to query migrate gvg", "migrate_key", migrateKey, "error", err)
		return nil, err
	}
	return gvgMeta, nil
}

// send CompleteMigrateBucket to chain 1) empty bucket: gvgUnitMap is empty; 2) normal bucket
func (plan *BucketMigrateExecutePlan) sendCompleteMigrateBucketTx() error {
	var (
		vgfID uint32
		err   error
	)
	// empty bucket, need to pick a vgf
	if len(plan.gvgUnitMap) == 0 {
		if vgfID, err = plan.manager.PickVirtualGroupFamily(plan.ctx, &task.NullTask{}); err != nil {
			log.Errorw("failed to pick vgf for migrate bucket", "error", err)
			return err
		}
	}

	bucket, err := plan.manager.baseApp.GfSpClient().GetBucketByBucketID(plan.ctx, int64(plan.bucketID), true)
	if err != nil {
		return err
	}
	if bucket == nil {
		log.Debugw("send complete migrate bucket has been deleted", "bucket_id", plan.bucketID)
		if err = UpdateBucketMigrationProgress(plan.manager.baseApp, plan.bucketID, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED); err != nil {
			return err
		}
		return nil
	}
	var gvgMappings []*storagetypes.GVGMapping
	for _, migrateGVGUnit := range plan.gvgUnitMap {
		aggBlsSig, getBlsError := plan.getBlsAggregateSigForBucketMigration(plan.ctx, migrateGVGUnit)
		if getBlsError != nil {
			log.Errorw("failed to get bls aggregate signature", "error", getBlsError)
			return getBlsError
		}
		vgfID = migrateGVGUnit.DestGVG.GetFamilyId()
		log.Infow("get bls aggregate signature", "bucket_id", bucket.BucketInfo.Id, "migrateGVGUnit", migrateGVGUnit)
		gvgMappings = append(gvgMappings, &storagetypes.GVGMapping{
			SrcGlobalVirtualGroupId: migrateGVGUnit.SrcGVG.GetId(),
			DstGlobalVirtualGroupId: migrateGVGUnit.DestGVG.GetId(), SecondarySpBlsSignature: aggBlsSig,
		})
	}

	migrateBucket := &storagetypes.MsgCompleteMigrateBucket{
		Operator:   plan.manager.baseApp.OperatorAddress(),
		BucketName: bucket.BucketInfo.GetBucketName(), GvgMappings: gvgMappings, GlobalVirtualGroupFamilyId: vgfID,
	}
	if err = plan.checkListed(); err != nil {
		return err
	}
	log.Infow("before sent complete migrate bucket msg to chain", "bucket_name", migrateBucket.GetBucketName(), "bucket_id", bucket.BucketInfo.Id, "vgf_id", vgfID)
	txHash, txErr := plan.manager.baseApp.GfSpClient().CompleteMigrateBucket(plan.ctx, migrateBucket)
	if txErr != nil {
		log.Errorw("failed to send complete migrate bucket msg to chain", "bucket_name", migrateBucket.GetBucketName(), "bucket_id", bucket.BucketInfo.Id, "vgf_id", vgfID, "tx_hash", txHash, "err", txErr)
		return txErr
	}
	if err = UpdateBucketMigrationProgress(plan.manager.baseApp, plan.bucketID, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE); err != nil {
		return err
	}
	log.Infow("sent complete migrate bucket msg to chain", "bucket_name", migrateBucket.GetBucketName(), "bucket_id", bucket.BucketInfo.Id, "vgf_id", vgfID, "tx_hash", txHash)
	return nil
}

// checkListed returns an error unless the index lists the migration of this plan as the open one of the bucket, up to the
// block that the chain has now.
func (plan *BucketMigrateExecutePlan) checkListed() error {
	height, err := plan.manager.baseApp.Consensus().CurrentHeight(plan.ctx)
	if err != nil {
		return err
	}
	var events []*types.ListMigrateBucketEvents
	for i := 0; ; i++ {
		if events, _, err = plan.manager.baseApp.GfSpClient().ListMigrateBucketEventsUntilLatest(plan.ctx, height, plan.scheduler.selfSP.GetId()); err == nil {
			break
		}
		if i == indexWaitNumber {
			return fmt.Errorf("failed to list the bucket migrations up to block %d: %w", height, err)
		}
		select {
		case <-plan.ctx.Done():
			return plan.ctx.Err()
		case <-time.After(indexWaitInterval):
		}
	}
	for _, event := range events {
		if event.Event != nil && event.Event.BucketId.Uint64() == plan.bucketID && event.CancelEvent == nil && event.RejectEvent == nil &&
			sameMigration(plan.startBlock, event.BlockId) {
			return nil
		}
	}
	return fmt.Errorf("the migration of bucket %d that started in block %d is not open any more", plan.bucketID, plan.startBlock)
}

func (plan *BucketMigrateExecutePlan) rejectBucketMigration() error {
	if err := plan.checkListed(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(plan.ctx, 3*time.Second)
	defer cancel()
	bucket, err := plan.manager.baseApp.GfSpClient().GetBucketByBucketID(ctx, int64(plan.bucketID), true)
	if err != nil {
		return err
	}
	if bucket == nil {
		log.Debugw("reject bucket migration has been deleted", "bucket_id", plan.bucketID)
		if err = UpdateBucketMigrationProgress(plan.manager.baseApp, plan.bucketID, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED); err != nil {
			return err
		}
		return nil
	}
	rejectMigrateBucket := &storagetypes.MsgRejectMigrateBucket{
		Operator:   plan.manager.baseApp.OperatorAddress(),
		BucketName: bucket.BucketInfo.GetBucketName(),
	}
	txHash, txErr := plan.manager.baseApp.GfSpClient().RejectMigrateBucket(ctx, rejectMigrateBucket)
	if txErr != nil {
		log.Errorw("failed to send reject migrate bucket msg to chain", "msg", rejectMigrateBucket, "tx_hash", txHash, "err", txErr)
		return txErr
	}

	if err = UpdateBucketMigrationProgress(plan.manager.baseApp, bucket.BucketInfo.Id.Uint64(), storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_REJECT_TX_DONE); err != nil {
		return err
	}

	log.Infow("sent reject migrate bucket msg to chain", "msg", rejectMigrateBucket, "tx_hash", txHash)
	return nil
}

func (plan *BucketMigrateExecutePlan) syncBucketQuotaFromSrcSP(bucketID uint64, srcSPInfo *sptypes.StorageProvider) error {
	var (
		signature []byte
		err       error
		quota     gfsptask.GfSpBucketQuotaInfo
	)
	log.Infow("start to query quota from src SP", "src_sp", srcSPInfo, "bucket_id", bucketID)

	// query src sp, bucket migrate quota
	queryMsg := &gfsptask.GfSpBucketMigrationInfo{BucketId: bucketID}
	queryMsg.ExpireTime = time.Now().Unix() + SigExpireTimeSecond
	if signature, err = plan.manager.baseApp.GfSpClient().SignBucketMigrationInfo(plan.ctx, queryMsg); err != nil {
		log.Errorw("failed to sign migrate bucket", "bucket_migration_info", queryMsg, "error", err)
		return err
	}
	queryMsg.SetSignature(signature)
	if quota, err = plan.manager.baseApp.GfSpClient().QueryLatestBucketQuota(plan.ctx, srcSPInfo.GetEndpoint(), queryMsg); err != nil {
		log.Debugw("failed to query bucket quota from src sp", "src_sp", srcSPInfo, "error", err)
		return err
	}

	if quota.GetBucketId() != bucketID {
		return fmt.Errorf("src sp %d returned the quota of bucket %d instead of bucket %d", srcSPInfo.GetId(), quota.GetBucketId(), bucketID)
	}

	bucketInfo, err := plan.manager.baseApp.Consensus().QueryBucketInfoById(plan.ctx, bucketID)
	if err != nil {
		log.Errorw("failed to query bucket from chain", "bucket_id", bucketID, "error", err)
		return err
	}
	srcSPFreeQuota, err := plan.manager.baseApp.Consensus().QuerySPFreeQuota(plan.ctx, srcSPInfo.GetOperatorAddress())
	if err != nil {
		log.Errorw("failed to query free quota of src sp from chain", "src_sp", srcSPInfo, "error", err)
		return err
	}

	// the month is the last one in which the src sp counted a read, it can be a past one
	update := &spdb.BucketTraffic{
		BucketID:              bucketID,
		YearMonth:             min(quota.GetMonth(), sqldb.GetCurrentYearMonth()),
		BucketName:            bucketInfo.GetBucketName(),
		ReadConsumedSize:      quota.GetReadConsumedSize(),
		FreeQuotaConsumedSize: quota.GetFreeQuotaConsumedSize(),
		FreeQuotaSize:         min(quota.GetFreeQuotaSize(), srcSPFreeQuota),
		ChargedQuotaSize:      bucketInfo.GetChargedReadQuota(),
	}

	// set dest sp bucket quota info
	if err = plan.manager.baseApp.GfSpDB().UpdateBucketTraffic(bucketID, update); err != nil {
		log.Errorw("failed to update bucket traffic for bucket migrate", "bucket_id", bucketID, "error", err)
		return err
	}

	if err = UpdateBucketMigrationProgress(plan.manager.baseApp, bucketID, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_QUOTA_INFO_DONE); err != nil {
		return err
	}

	log.Infow("succeed to query quota from src SP", "src_sp", srcSPInfo, "quota", quota)
	return nil
}

func (plan *BucketMigrateExecutePlan) updateMigrateGVGStatus(migrateKey string, task task.MigrateGVGTask, migrateExecuteUnit *BucketMigrateGVGExecuteUnit, migrateStatus MigrateStatus) error {
	var err error
	bucketID := migrateExecuteUnit.BucketID
	gvgUnitsTotal := uint32(len(plan.gvgUnitMap))
	// update migrate gvg status
	if err = plan.manager.baseApp.GfSpDB().UpdateMigrateGVGUnitStatus(migrateKey, int(migrateStatus)); err != nil {
		log.Errorw("update migrate gvg status", "migrate_key", migrateKey, "error", err)
		return err
	}

	migrateExecuteUnit.MigrateStatus = migrateStatus

	gvgUnitsFinished := uint32(plan.migratedUnits())
	if err = plan.manager.baseApp.GfSpDB().UpdateBucketMigrationMigratingProgress(bucketID, gvgUnitsTotal, gvgUnitsFinished); err != nil {
		log.Errorw("failed to update bucket migration migrating progress", "migrate_key", migrateKey, "total", gvgUnitsTotal, "finished", gvgUnitsFinished, "error", err)
		return err
	}

	if gvgUnitsFinished == gvgUnitsTotal {
		return plan.complete()
	}
	return nil
}

// complete sends the transaction that completes the migration, after the quota of the bucket is synced from the source
// sp. Once the transaction is saved as sent, it is sent again only while the chain still has the bucket in migration.
// The caller holds plan.mux, or has the plan for itself, and has seen that all units are migrated.
func (plan *BucketMigrateExecutePlan) complete() error {
	state, err := plan.manager.baseApp.GfSpDB().QueryMigrateBucketState(plan.bucketID)
	if err != nil {
		log.Errorw("failed to query bucket migration state", "bucket_id", plan.bucketID, "error", err)
		return err
	}
	sent := int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE)
	switch {
	case state > sent:
		return nil
	case state == sent:
		bucketInfo, queryErr := plan.manager.baseApp.Consensus().QueryBucketInfoById(plan.ctx, plan.bucketID)
		if queryErr != nil || bucketInfo.GetBucketStatus() != storagetypes.BUCKET_STATUS_MIGRATING {
			return queryErr
		}
		log.Infow("the chain has not completed the bucket migration, send the transaction again", "bucket_id", plan.bucketID)
		return plan.sendCompleteMigrateBucketTx()
	}
	return plan.syncQuotaAndComplete()
}

// syncQuotaAndComplete syncs the quota of the bucket from the source sp and sends the transaction that completes the
// migration.
func (plan *BucketMigrateExecutePlan) syncQuotaAndComplete() error {
	if err := plan.syncBucketQuotaFromSrcSP(plan.bucketID, plan.srcSP); err != nil {
		log.Errorw("failed to update bucket quota", "bucket_id", plan.bucketID, "error", err)
		return err
	}
	if err := UpdateBucketMigrationProgress(plan.manager.baseApp, plan.bucketID, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DONE); err != nil {
		return err
	}
	return plan.sendCompleteMigrateBucketTx()
}

// getBlsAggregateSigForBucketMigration get bls sign from secondary sp which is used for bucket migration
func (plan *BucketMigrateExecutePlan) getBlsAggregateSigForBucketMigration(ctx context.Context, migrateExecuteUnit *BucketMigrateGVGExecuteUnit) ([]byte, error) {
	signDoc := storagetypes.NewSecondarySpMigrationBucketSignDoc(plan.manager.baseApp.ChainID(),
		sdkmath.NewUint(plan.bucketID), migrateExecuteUnit.DestSP.GetId(), migrateExecuteUnit.SrcGVG.GetId(), migrateExecuteUnit.DestGVG.GetId())
	secondarySigs := make([][]byte, 0)
	log.Infow("get secondary sp migration bucket approval", "migrateExecuteUnit", migrateExecuteUnit)
	for _, spID := range migrateExecuteUnit.DestGVG.GetSecondarySpIds() {
		spInfo, err := plan.manager.virtualGroupManager.QuerySPByID(spID)
		if err != nil {
			log.CtxErrorw(ctx, "failed to query sp by id", "error", err, "sp_id", spID)
			return nil, err
		}
		sig, err := plan.manager.baseApp.GfSpClient().GetSecondarySPMigrationBucketApproval(ctx, spInfo.GetEndpoint(), signDoc)
		if err != nil {
			log.Errorw("failed to get secondary sp migration bucket approval", "error", err, "sp_info", spInfo)
			return nil, err
		}
		// verify bls sig from secondary SP
		msg := signDoc.GetBlsSignHash()
		err = verifySecondarySpBlsSignature(spInfo.BlsKey, sig, msg[:], spInfo.Id)
		if err != nil {
			log.Errorw("failed to verify secondary sp bls signature", "error", err, "sp_id", spInfo.Id)
			return nil, err
		}
		secondarySigs = append(secondarySigs, sig)
		log.Infow("get secondary sp migration bucket approval", "sp_id", spInfo.Id)
	}
	aggBlsSig, err := util.BlsAggregate(secondarySigs)
	if err != nil {
		log.Errorw("failed to aggregate secondary sp bls signatures", "error", err)
		return nil, err
	}
	return aggBlsSig, nil
}

// schedule pushes a task for each unit that waits for one, and completes the migration once all units are migrated.
func (plan *BucketMigrateExecutePlan) schedule() {
	plan.mux.Lock()
	defer plan.mux.Unlock()
	if plan.ctx.Err() != nil {
		return
	}
	log.Debugw("start to push migrate gvg task to queue", "plan", plan, "gvg_unit_map", plan.gvgUnitMap)
	if plan.taskCreateTime == 0 {
		plan.taskCreateTime = plan.scheduler.nextTaskCreateTime(plan.bucketID)
	}

	for _, migrateGVGUnit := range plan.gvgUnitMap {
		// Skipping units that have already been scheduled
		if migrateGVGUnit.MigrateStatus != WaitForMigrate {
			continue
		}

		migrateGVGTask := &gfsptask.GfSpMigrateGVGTask{}
		migrateGVGTask.InitMigrateGVGTask(plan.manager.baseApp.TaskPriority(migrateGVGTask),
			plan.bucketID, migrateGVGUnit.SrcGVG, piecestore.PrimarySPRedundancyIndex,
			migrateGVGUnit.SrcSP,
			plan.manager.baseApp.TaskTimeout(migrateGVGTask, 0),
			plan.manager.baseApp.TaskMaxRetry(migrateGVGTask))
		migrateGVGTask.SetDestGvg(migrateGVGUnit.DestGVG)
		migrateGVGTask.SetLastMigratedObjectID(migrateGVGUnit.LastMigratedObjectID)
		migrateGVGTask.SetMigratedBytesSize(migrateGVGUnit.MigratedBytesSize)
		migrateGVGTask.SetCreateTime(plan.taskCreateTime)
		log.Debugw("push migrate gvg task to queue", "migrateGVGUnit", migrateGVGUnit, "migrateGVGTask", migrateGVGTask)
		// a task that is left in the queue under the same key is not the task of this plan
		plan.manager.migrateGVGQueuePopByKey(migrateGVGTask.Key())
		if err := plan.manager.migrateGVGQueuePush(migrateGVGTask); err != nil {
			log.Errorw("failed to push migrate gvg task to queue", "error", err)
			continue
		}
		migrateGVGUnit.MigrateStatus = Migrating
		migrateGVGUnit.TaskCreateTime = plan.taskCreateTime

		// Update database: migrateStatus to migrating
		if err := plan.manager.baseApp.GfSpDB().UpdateMigrateGVGUnitStatus(migrateGVGUnit.Key(), int(Migrating)); err != nil {
			log.Errorw("failed to update migrate gvg status", "gvg_unit", migrateGVGUnit, "error", err)
		}
		_ = UpdateBucketMigrationProgress(plan.manager.baseApp, plan.bucketID, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DOING)
	}

	if len(plan.gvgUnitMap) > 0 && plan.migratedUnits() == len(plan.gvgUnitMap) {
		_ = plan.complete()
	}
}

func (plan *BucketMigrateExecutePlan) startMigrateSchedule() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		plan.schedule()
		select {
		case <-plan.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// stopSPSchedule stops the plan: what it is doing is given up, and it does nothing after stopSPSchedule has returned.
func (plan *BucketMigrateExecutePlan) stopSPSchedule() {
	plan.cancel()
	plan.mux.Lock()
	defer plan.mux.Unlock()
}

func (plan *BucketMigrateExecutePlan) Start() error {
	log.Debugw("succeed to start bucket migrate plan", "bucket_id", plan.bucketID)
	go plan.startMigrateSchedule()
	return nil
}

// postponedGC is the wait of the gc of a bucket after a failed run.
type postponedGC struct {
	until time.Time
	wait  time.Duration
}

// BucketMigrateScheduler subscribes bucket migrate events and produces a gvg migrate plan.
type BucketMigrateScheduler struct {
	manager                     *ManageModular
	selfSP                      *sptypes.StorageProvider
	lastSubscribedBlockHeight   uint64                               // load from db
	lastSubscribedBlockHeightGC uint64                               // src sp subscribe gc progress
	executePlanIDMap            map[uint64]*BucketMigrateExecutePlan // bucketID -> BucketMigrateExecutePlan
	bucketCache                 *BucketCache
	mutex                       sync.RWMutex           // Protects the executePlanIDMap, taskCreateTimes and gcPostponed fields
	startTime                   int64                  // the time in seconds at which this scheduler was made
	taskCreateTimes             map[uint64]int64       // bucketID -> create time of the tasks of its last plan
	settleRounds                map[uint64]int         // bucketID -> rounds of the subscribe loop in which settle has not told the source sp
	createdGVGs                 map[string]createdGVG  // the filters for which a gvg was created and has not been picked yet
	lastGCBucketID              uint64                 // the bucket whose gc task was pushed last
	gcPostponed                 map[uint64]postponedGC // bucketID -> how its gc waits after a failed run
}

// NewBucketMigrateScheduler returns a bucket migrate scheduler instance.
func NewBucketMigrateScheduler(manager *ManageModular) (*BucketMigrateScheduler, error) {
	var err error
	bucketMigrateScheduler := &BucketMigrateScheduler{}
	if err = bucketMigrateScheduler.Init(manager); err != nil {
		return nil, err
	}
	if err = bucketMigrateScheduler.Start(); err != nil {
		return nil, err
	}
	return bucketMigrateScheduler, nil
}

func (s *BucketMigrateScheduler) Init(m *ManageModular) error {
	s.manager = m
	s.startTime = time.Now().Unix()
	spInfo, err := s.manager.baseApp.Consensus().QuerySP(context.Background(), s.manager.baseApp.OperatorAddress())
	if err != nil {
		return err
	}
	s.selfSP = spInfo
	if s.lastSubscribedBlockHeight, err = s.manager.baseApp.GfSpDB().QueryBucketMigrateSubscribeProgress(); err != nil {
		log.Errorw("failed to init bucket migrate Scheduler due to init subscribe migrate bucket progress", "error", err)
		return err
	}
	if s.lastSubscribedBlockHeightGC, err = s.manager.baseApp.GfSpDB().QueryBucketMigrateGCSubscribeProgress(); err != nil {
		log.Errorw("failed to init bucket migrate scheduler due to the saved progress of the gc", "error", err)
		return err
	}
	s.executePlanIDMap = make(map[uint64]*BucketMigrateExecutePlan)
	s.settleRounds = make(map[uint64]int)
	s.createdGVGs = make(map[string]createdGVG)
	s.manager.virtualGroupManager.KeepEmptyGVGs(s.isDestGVG)

	s.bucketCache = NewBucketCache(bucketCacheSize, bucketCacheExpire)
	if err != nil {
		return err
	}

	log.Infow("succeed to init bucket migrate scheduler", "self_sp", s.selfSP,
		"last_subscribed_block_height", s.lastSubscribedBlockHeight,
		"last_subscribed_block_height_gc", s.lastSubscribedBlockHeightGC,
		"execute_plans", s.executePlanIDMap)

	return nil
}

func (s *BucketMigrateScheduler) Start() error {
	go s.subscribeEvents()
	return nil
}

func (s *BucketMigrateScheduler) checkBucketFromChain(bucketID uint64, expectedStatus storagetypes.BucketStatus) (expected bool, err error) {
	var bucketInfo *storagetypes.BucketInfo

	if s.manager.enableBucketMigrateCache {
		return s.checkBucketFromChainAndCache(bucketID, expectedStatus)
	}

	// check the chain's bucket is migrating
	if bucketInfo, err = s.manager.baseApp.Consensus().QueryBucketInfoById(context.Background(), bucketID); err != nil {
		return false, err
	}
	if bucketInfo.GetBucketStatus() != expectedStatus {
		log.Debugw("the bucket status is not same, the event will skip", "bucketInfo", bucketInfo, "expectedStatus", expectedStatus)
		return false, nil
	}
	return true, nil
}

// Before processing MigrateBucketEvents, first check if the status of the bucket on the chain meets the expectations. If it meets the expectations, proceed with the execution; otherwise, skip this MigrateBucketEvent event.
func (s *BucketMigrateScheduler) checkBucketFromChainAndCache(bucketID uint64, expectedStatus storagetypes.BucketStatus) (expected bool, err error) {
	// check the chain's bucket is migrating
	key := bucketCacheKey(bucketID)
	var bucketInfo *storagetypes.BucketInfo
	QueryBucketInfoFromChainFunc := func() error {
		bucketInfo, err = s.manager.baseApp.Consensus().QueryBucketInfoById(context.Background(), bucketID)
		if err != nil {
			return err
		}
		s.bucketCache.Set(key, bucketInfo)
		return nil
	}

	elem, has := s.bucketCache.Get(key)
	if has {
		value, ok := elem.(*storagetypes.BucketInfo)
		if !ok {
			log.Debugw("failed to get bucket info from bucket cache", "key", key)
			s.bucketCache.Delete(key)
			err = QueryBucketInfoFromChainFunc()
		} else {
			bucketInfo = value
		}
	} else {
		err = QueryBucketInfoFromChainFunc()
	}

	if err != nil || bucketInfo == nil {
		return false, err
	}

	if bucketInfo.BucketStatus != expectedStatus {
		log.Debugw("the bucket status is not same, the event will skip", "bucketInfo", bucketInfo, "expectedStatus", expectedStatus)
		return false, nil
	}
	return true, nil
}

func (s *BucketMigrateScheduler) getMigratedBytesSize(bucketID uint64) (uint64, error) {
	var (
		err                error
		migrateGVGUnitMeta []*spdb.MigrateGVGUnitMeta
		migratedBytes      uint64
	)
	if migrateGVGUnitMeta, err = s.manager.baseApp.GfSpDB().ListMigrateGVGUnitsByBucketID(bucketID); err != nil {
		return 0, err
	}

	for _, migrateUnit := range migrateGVGUnitMeta {
		migratedBytes += migrateUnit.MigratedBytesSize
	}

	return migratedBytes, nil
}

// runningMigrationStates are the states of a bucket migration to this sp that has started and has not ended.
var runningMigrationStates = []int{
	int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_PRE_DEDUCT_QUOTA_DONE),
	int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DOING),
	int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DONE),
	int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_QUOTA_INFO_DONE),
	int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE),
	int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_REJECT_TX_DONE),
}

// migrationRunning reports whether state is one of a bucket migration to this sp that has started and has not ended.
func migrationRunning(state int) bool {
	return slices.Contains(runningMigrationStates, state)
}

// errSourceSPNotTold is returned while the source sp of a cancelled or rejected migration is still to be told.
var errSourceSPNotTold = errors.New("the source sp is not told yet how the bucket migration ended")

// settle tells the source sp how the migration of a bucket ended: that it is complete, or how much was copied before
// it was cancelled or rejected, for which the source sp gives back the quota of the rest. A complete migration is
// told once. A cancelled or rejected one is told again in later rounds of the subscribe loop while the source sp
// cannot be reached, up to settleMaxRounds; until then settle returns errSourceSPNotTold. A source sp that refuses the
// notice, because the bucket migrates to another sp since, has answered. Without units, the source sp is the one that
// has the bucket.
func (s *BucketMigrateScheduler) settle(bucketID uint64, ended storetypes.BucketMigrationState, units []*spdb.MigrateGVGUnitMeta) error {
	completed := ended == storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_COMPLETE_TX_EVENT_DONE
	postMsg := &gfsptask.GfSpBucketMigrationInfo{BucketId: bucketID, Finished: completed}
	round := 1
	if !completed {
		for _, unit := range units {
			postMsg.MigratedBytesSize += unit.MigratedBytesSize
		}
		round = s.settleRounds[bucketID] + 1
		delete(s.settleRounds, bucketID)
	}
	told := false
	if round&(round-1) == 0 {
		var srcSP *sptypes.StorageProvider
		var err error
		if len(units) > 0 {
			srcSP, err = s.manager.virtualGroupManager.QuerySPByID(units[0].SrcSPID)
		} else {
			srcSP, err = s.getSPInfoByBucketID(bucketID)
		}
		if err == nil {
			err = s.PostMigrateBucket(postMsg, srcSP)
		}
		if told = err == nil || errors.Is(err, gfspclient.ErrNoPermission); err != nil {
			log.Errorw("failed to post migrate bucket", "msg", postMsg, "round", round, "error", err)
		}
	}
	if told || completed || round >= settleMaxRounds {
		return nil
	}
	s.settleRounds[bucketID] = round
	return errSourceSPNotTold
}

// endAttempt ends the migration of a bucket to this sp from what is saved of it; a plan in memory is dropped.
// ended is the state that says how it ended:
//   - WAIT_COMPLETE_TX_EVENT_DONE: the chain completed it,
//   - WAIT_REJECT_TX_EVENT_DONE or WAIT_CANCEL_TX_EVENT_DONE: it was rejected or cancelled, and the copied pieces are
//     cleaned up,
//   - MIGRATION_FINISHED: the bucket was deleted.
//
// The source sp is told unless the bucket was deleted. See settle for when that returns an error.
// Only the subscribe loop calls endAttempt, so the ends of a bucket follow each other.
func (s *BucketMigrateScheduler) endAttempt(bucketID uint64, ended storetypes.BucketMigrationState) error {
	baseApp := s.manager.baseApp
	if executePlan := s.takeExecutePlan(bucketID); executePlan != nil {
		executePlan.stopSPSchedule()
	}
	units, err := baseApp.GfSpDB().ListMigrateGVGUnitsByBucketID(bucketID)
	if err != nil {
		return err
	}
	finished := storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED
	if ended != finished {
		if err = UpdateBucketMigrationProgress(baseApp, bucketID, ended); err != nil {
			return err
		}
	}
	for _, unit := range units {
		s.manager.migrateGVGQueuePopByKey(gfsptask.GfSpMigrateGVGTaskKey(unit.GlobalVirtualGroupID, bucketID, piecestore.PrimarySPRedundancyIndex))
	}

	completed := ended == storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_COMPLETE_TX_EVENT_DONE
	if ended != finished && (len(units) > 0 || !completed) {
		if err = s.settle(bucketID, ended, units); err != nil {
			return err
		}
	}
	if err = baseApp.GfSpDB().DeleteMigrateGVGUnitsByBucketID(bucketID); err != nil {
		return err
	}

	switch ended {
	case storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_REJECT_TX_EVENT_DONE,
		storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE:
		// this sp deletes what it copied
		if err = UpdateBucketMigrationProgress(baseApp, bucketID, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING); err != nil {
			return err
		}
	default:
		if err = UpdateBucketMigrationProgress(baseApp, bucketID, finished); err != nil {
			return err
		}
	}
	log.Infow("succeed to end the bucket migration", "bucket_id", bucketID, "ended", ended)
	return nil
}

// endStopped ends the migration of a bucket that the chain reports as cancelled or rejected, with ended as the state
// for that. It does nothing for a migration that this sp has not started or has ended already.
func (s *BucketMigrateScheduler) endStopped(bucketID uint64, ended storetypes.BucketMigrationState) {
	state, err := s.manager.baseApp.GfSpDB().QueryMigrateBucketState(bucketID)
	// an end that was begun and not done goes on
	begun := state == int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_REJECT_TX_EVENT_DONE) ||
		state == int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE)
	if err == nil && (migrationRunning(state) || begun) {
		log.Infow("begin to end a cancelled or rejected bucket migration", "bucket_id", bucketID, "ended", ended)
		err = s.endAttempt(bucketID, ended)
	}
	if err != nil && !errors.Is(err, errSourceSPNotTold) {
		log.Errorw("failed to end a cancelled or rejected bucket migration", "bucket_id", bucketID, "ended", ended, "error", err)
	}
}

func (s *BucketMigrateScheduler) processEvents(migrateBucketEvents *types.ListMigrateBucketEvents) error {
	var (
		err         error
		executePlan *BucketMigrateExecutePlan
	)
	// 1. process EventCancelMigrationBucket
	if migrateBucketEvents.CancelEvent != nil {
		s.endStopped(migrateBucketEvents.CancelEvent.BucketId.Uint64(), storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE)
		return nil
	}

	// 2. process RejectEvents
	if migrateBucketEvents.RejectEvent != nil {
		s.endStopped(migrateBucketEvents.RejectEvent.BucketId.Uint64(), storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_REJECT_TX_EVENT_DONE)
		return nil
	}

	// 3. process EventMigrationBucket
	if migrateBucketEvents.Event != nil {
		if executePlan, err = s.produceBucketMigrateExecutePlan(migrateBucketEvents.Event, migrateBucketEvents.BlockId); err != nil {
			log.Errorw("failed to produce bucket migrate execute plan", "Events", migrateBucketEvents.Event, "error", err)
			return err
		}
		if executePlan == nil {
			return nil
		}
		s.mutex.Lock()
		s.executePlanIDMap[executePlan.bucketID] = executePlan
		s.mutex.Unlock()
		if err = executePlan.Start(); err != nil {
			log.Errorw("failed to start bucket migrate execute plan", "Events", migrateBucketEvents.Event, "executePlan", executePlan, "error", err)
			return err
		}
	}
	return nil
}

// confirmCompleted ends the migrations to this sp that the chain has completed. listed is what the index reports for
// the block that the subscribe loop is at: a bucket stays in it while it migrates to this sp, and after a cancel or a
// reject, with that event; it leaves it with the block that completes the migration. So a running migration is complete
// once its bucket is not listed, also when the completing transaction is not saved as sent. An end that has begun goes on.
func (s *BucketMigrateScheduler) confirmCompleted(listed []*types.ListMigrateBucketEvents) error {
	records, err := s.manager.baseApp.GfSpDB().ListBucketMigrationToConfirm(append(slices.Clone(runningMigrationStates),
		int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_COMPLETE_TX_EVENT_DONE)))
	if err != nil {
		return err
	}
	migrating := make(map[uint64]bool, len(listed))
	for _, events := range listed {
		if events.Event != nil {
			migrating[events.Event.BucketId.Uint64()] = true
		}
	}
	for _, record := range records {
		if migrationRunning(record.MigrateState) && migrating[record.BucketID] {
			continue
		}
		ended := storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_COMPLETE_TX_EVENT_DONE
		bucket, queryErr := s.manager.baseApp.GfSpClient().GetBucketByBucketID(context.Background(), int64(record.BucketID), true)
		if queryErr != nil {
			log.Errorw("failed to get bucket by bucket id", "bucket_id", record.BucketID, "error", queryErr)
			continue
		}
		if bucket == nil {
			ended = storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED
		}
		if err = s.endAttempt(record.BucketID, ended); err != nil {
			log.Errorw("failed to done migrate bucket", "EventMigrationBucket", record, "error", err)
		}
	}
	return nil
}

func (s *BucketMigrateScheduler) subscribeEvents() {
	follow := func(name string, handle func(context.Context) error, block *uint64) {
		logNumber := uint64(0)
		subscribeBucketMigrateEventsTicker := time.NewTicker(time.Duration(s.manager.subscribeBucketMigrateEventInterval) * time.Millisecond)
		defer subscribeBucketMigrateEventsTicker.Stop()

		for range subscribeBucketMigrateEventsTicker.C {
			err := handle(context.Background())
			if err != nil {
				logNumber++
			}
			if (logNumber % printLogPerN) != 0 {
				continue
			}
			if err != nil {
				log.Errorw("failed to handle bucket migrate events", "subscriber", name, "last_subscribed_block_height", *block, "error", err)
			} else {
				log.Infow("bucket migrate subscribe progress", "subscriber", name, "last_subscribed_block_height", *block)
			}
		}
	}
	go follow("dest sp", s.followMigrations, &s.lastSubscribedBlockHeight)
	go follow("src sp gc", s.gcCompletedMigrations, &s.lastSubscribedBlockHeightGC)
	go func() {
		ticker := time.NewTicker(bucketMigrationGCInterval)
		defer ticker.Stop()
		for range ticker.C {
			if err := s.pushGCTasks(context.Background()); err != nil {
				log.Errorw("failed to push the gc tasks of migrated buckets", "error", err)
			}
		}
	}()
}

// postponeGC makes the gc of a bucket wait after a failed run: for the duration after the first one, and twice as long
// after each further one, up to maxGCWait.
func (s *BucketMigrateScheduler) postponeGC(bucketID uint64, wait time.Duration) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.gcPostponed == nil {
		s.gcPostponed = make(map[uint64]postponedGC)
	}
	wait = min(max(wait, 2*s.gcPostponed[bucketID].wait), maxGCWait)
	s.gcPostponed[bucketID] = postponedGC{until: time.Now().Add(wait), wait: wait}
}

// endGC forgets the failed runs of the gc of a bucket.
func (s *BucketMigrateScheduler) endGC(bucketID uint64) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	delete(s.gcPostponed, bucketID)
}

// gcWaits reports whether the gc of a bucket is postponed.
func (s *BucketMigrateScheduler) gcWaits(bucketID uint64) bool {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	return time.Now().Before(s.gcPostponed[bucketID].until)
}

// pushGCTasks pushes the gc task of each bucket whose gc has started and is not finished, as far as the queue has room.
// The buckets take turns. The gc of a bucket that is migrating waits until that migration has ended; a bucket that the
// chain does not have needs none.
func (s *BucketMigrateScheduler) pushGCTasks(ctx context.Context) error {
	records, err := s.manager.baseApp.GfSpDB().ListBucketMigrationToConfirm([]int{
		int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_GC_DOING),
		int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING),
	})
	if err != nil {
		return err
	}
	slices.SortFunc(records, func(a, b *spdb.MigrateBucketProgressMeta) int { return cmp.Compare(a.BucketID, b.BucketID) })
	if next := slices.IndexFunc(records, func(r *spdb.MigrateBucketProgressMeta) bool { return r.BucketID > s.lastGCBucketID }); next > 0 {
		records = slices.Concat(records[next:], records[:next])
	}
	for _, record := range records {
		if s.manager.gcBucketMigrationQueue.Has(gfsptask.GfSpGCBucketMigrationTaskKey(record.BucketID)) || s.gcWaits(record.BucketID) {
			continue
		}
		bucketInfo, bucketErr := s.manager.baseApp.Consensus().QueryBucketInfoById(ctx, record.BucketID)
		switch {
		case bucketErr != nil && strings.Contains(bucketErr.Error(), "No such bucket"):
			s.endGC(record.BucketID)
			err = errors.Join(err, s.manager.baseApp.GfSpDB().UpdateBucketMigrationGCProgress(spdb.MigrateBucketProgressMeta{
				BucketID: record.BucketID, MigrateState: int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED),
			}))
		case bucketErr != nil:
			err = errors.Join(err, bucketErr)
		case bucketInfo.GetBucketStatus() == storagetypes.BUCKET_STATUS_MIGRATING:
		default:
			pushErr := s.manager.pushGCBucketMigrationTask(ctx, record.BucketID)
			if errors.Is(pushErr, gfsptqueue.ErrTaskQueueExceed) {
				return err
			}
			if pushErr == nil {
				s.lastGCBucketID = record.BucketID
			}
			err = errors.Join(err, pushErr)
		}
	}
	return err
}

// followMigrations handles the events of the migrations to this SP, up to the latest block in the index.
func (s *BucketMigrateScheduler) followMigrations(ctx context.Context) error {
	events, lastBlock, err := s.manager.baseApp.GfSpClient().ListMigrateBucketEventsUntilLatest(ctx, s.lastSubscribedBlockHeight+1, s.selfSP.GetId())
	if err != nil {
		return err
	}
	// the migrations of this SP that a cancel or a reject can end; the others with such an event are done
	records, err := s.manager.baseApp.GfSpDB().ListBucketMigrationToConfirm(append(slices.Clone(runningMigrationStates),
		int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_REJECT_TX_EVENT_DONE),
		int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE)))
	if err != nil {
		return err
	}
	open := make(map[uint64]bool, len(records))
	for _, record := range records {
		open[record.BucketID] = true
	}
	// make plan, start plan
	for _, event := range events {
		stopped := event.CancelEvent != nil || event.RejectEvent != nil
		if stopped && event.Event != nil && !open[event.Event.BucketId.Uint64()] {
			continue
		}
		log.CtxInfow(ctx, "loop subscribe bucket migrate event", "migration_bucket_event", event, "last_block", lastBlock, "sp_address", s.manager.baseApp.OperatorAddress())
		if err = s.processEvents(event); err != nil {
			log.CtxErrorw(ctx, "bucket migrate process error", "migration_bucket_event", event, "error", err)
		}
	}
	// end what the chain has completed
	confirmErr := s.confirmCompleted(events)
	s.lastSubscribedBlockHeight = lastBlock
	return errors.Join(confirmErr, s.manager.baseApp.GfSpDB().UpdateBucketMigrateSubscribeProgress(lastBlock))
}

// gcCompletedMigrations starts the gc of the buckets that have moved away from this SP since the last call. After an
// error the next call starts at the same block.
func (s *BucketMigrateScheduler) gcCompletedMigrations(ctx context.Context) error {
	events, lastBlock, err := s.manager.baseApp.GfSpClient().ListCompleteMigrationBucketEvents(ctx, s.lastSubscribedBlockHeightGC+1, s.selfSP.GetId())
	if err != nil {
		return err
	}
	for _, event := range events {
		bucketID := event.BucketId.Uint64()
		started, startErr := s.manager.baseApp.GfSpDB().StartBucketMigrationGC(bucketID)
		if startErr != nil {
			return startErr
		}
		if started {
			log.CtxInfow(ctx, "gc the bucket that has moved away", "bucket_id", bucketID, "last_block", lastBlock)
			continue
		}
		// the bucket has a migration back to this SP; its end decides about the pieces that are here
		migrating, checkErr := s.checkBucketFromChain(bucketID, storagetypes.BUCKET_STATUS_MIGRATING)
		if checkErr != nil {
			return checkErr
		}
		if !migrating {
			return fmt.Errorf("the migration of bucket %d to this sp has not ended here yet", bucketID)
		}
		log.CtxInfow(ctx, "no gc for a bucket that migrates back", "complete_migration_bucket_event", event)
	}
	if err = s.manager.baseApp.GfSpDB().UpdateBucketMigrateGCSubscribeProgress(lastBlock); err != nil {
		return err
	}
	s.lastSubscribedBlockHeightGC = lastBlock
	return nil
}

// createdGVG is a gvg that was created for a pick and has not been picked yet.
type createdGVG struct {
	freeSize  uint64 // the free size that the pick asked for
	createdAt time.Time
}

// covers reports whether a pick for the free size waits for this gvg. After createdGVGMaxWait it doesn't any more.
func (g createdGVG) covers(freeSize uint64) bool {
	return freeSize <= g.freeSize && time.Since(g.createdAt) < createdGVGMaxWait
}

// pickGlobalVirtualGroupForBucketMigrate is used to pick a suitable gvg for replicating object.
func (s *BucketMigrateScheduler) pickGlobalVirtualGroupForBucketMigrate(filter *PickDestGVGFilter) (*vgmgr.GlobalVirtualGroupMeta, error) {
	var (
		err error
		gvg *vgmgr.GlobalVirtualGroupMeta
	)

	// TODO: The logic of GVGPickFilter is modified to ignore the StakingStorageSize when checking for a valid GVG.
	// If a GVG is considered suitable but its StakingStorageSize is insufficient, it will directly send a request to the blockchain
	// to add additional staking funds.
	// a gvg is created once for the same secondary sps, until one is picked for them, needs more room, or waited too long
	key := fmt.Sprint(filter.expectedFamilyID, filter.expectedSecondarySPIDs)
	if gvg, err = s.manager.virtualGroupManager.PickGlobalVirtualGroupForBucketMigrate(filter); err != nil {
		if created, found := s.createdGVGs[key]; found && created.covers(filter.expectedMinFreeSize) {
			log.Errorw("failed to pick the gvg that was created for bucket migrate", "filter", key, "error", err)
			return gvg, err
		}
		// create a new gvg, and retry pick.
		if err = s.createGlobalVirtualGroupForBucketMigrate(filter.expectedFamilyID, filter.expectedSecondarySPIDs, 3*filter.expectedMinFreeSize); err != nil {
			log.Errorw("failed to create global virtual group for bucket migrate", "vgf_id", filter.expectedFamilyID, "error", err)
			return gvg, err
		}
		s.createdGVGs[key] = createdGVG{freeSize: filter.expectedMinFreeSize, createdAt: time.Now()}
		s.manager.virtualGroupManager.ForceRefreshMeta()
		if gvg, err = s.manager.virtualGroupManager.PickGlobalVirtualGroupForBucketMigrate(filter); err != nil {
			log.Errorw("failed to pick gvg", "vgf_id", filter.expectedFamilyID, "error", err)
			return gvg, err
		}
	}
	delete(s.createdGVGs, key)
	log.Debugw("succeed to pick gvg for bucket migrate", "gvg", gvg)
	return gvg, nil
}

// PostMigrateBucket is used to pick a suitable gvg for replicating object.
func (s *BucketMigrateScheduler) PostMigrateBucket(postMsg *gfsptask.GfSpBucketMigrationInfo, srcSPInfo *sptypes.StorageProvider) error {
	var (
		signature []byte
		err       error
	)

	postMsg.ExpireTime = time.Now().Unix() + SigExpireTimeSecond
	if signature, err = s.manager.baseApp.GfSpClient().SignBucketMigrationInfo(context.Background(), postMsg); err != nil {
		log.Errorw("failed to sign migrate bucket", "bucket_migration", postMsg, "error", err)
		return err
	}
	postMsg.SetSignature(signature)

	if _, err = s.manager.baseApp.GfSpClient().PostMigrateBucket(context.Background(), srcSPInfo.GetEndpoint(), postMsg); err != nil {
		log.Debugw("failed to query bucket quota from src sp", "src_sp", srcSPInfo, "error", err)
		return err
	}
	log.Debugw("succeed to post migrate bucket quota", "src_sp", srcSPInfo, "postMsg", postMsg, "error", err)

	return nil
}

// PreMigrateBucket is used to Dest SP notifies Src SP and pre-deducts quota.
func (s *BucketMigrateScheduler) PreMigrateBucket(bucketID uint64, srcSPInfo *sptypes.StorageProvider) error {
	var (
		signature []byte
		err       error
	)

	log.Debugw("start to pre migrate bucket", "bucket_id", bucketID)
	preMsg := &gfsptask.GfSpBucketMigrationInfo{BucketId: bucketID, Finished: false}
	preMsg.ExpireTime = time.Now().Unix() + SigExpireTimeSecond
	if signature, err = s.manager.baseApp.GfSpClient().SignBucketMigrationInfo(context.Background(), preMsg); err != nil {
		log.Errorw("failed to sign migrate bucket", "bucket_migration", preMsg, "error", err)
		return err
	}
	preMsg.SetSignature(signature)

	// query src sp, bucket migrate quota
	if _, err = s.manager.baseApp.GfSpClient().PreMigrateBucket(context.Background(), srcSPInfo.GetEndpoint(), preMsg); err != nil {
		log.Debugw("failed to query bucket quota from src sp", "src_sp", srcSPInfo, "error", err)
		return err
	}
	return nil
}

// Calculate the staking size strategy for the target GVG, for at least minSize bytes
func calculateStakingSizeStrategy(manager *ManageModular, minSize uint64) (denom string, amount sdkmath.Int, err error) {
	var (
		params             *storagetypes.Params
		stakingStorageSize uint64
	)

	if params, err = manager.baseApp.Consensus().QueryStorageParamsByTimestamp(context.Background(), time.Now().Unix()); err != nil {
		return "", sdkmath.ZeroInt(), err
	}

	gvgMeta, err := manager.virtualGroupManager.GenerateGlobalVirtualGroupMeta(NewGenerateGVGSecondarySPsPolicyByPrefer(params, manager.gvgPreferSPList), vgmgr.NewExcludeIDFilter(gfspvgmgr.NewIDSetFromList(manager.spBlackList)))
	if err != nil {
		return "", sdkmath.ZeroInt(), err
	}

	virtualGroupParams, err := manager.baseApp.Consensus().QueryVirtualGroupParams(context.Background())
	if err != nil {
		return "", sdkmath.ZeroInt(), err
	}
	// double check
	if gvgMeta.StakingStorageSize == 0 {
		stakingStorageSize = gfspvgmgr.DefaultInitialGVGStakingStorageSize
	} else {
		stakingStorageSize = gvgMeta.StakingStorageSize
	}
	stakingStorageSize = max(stakingStorageSize, minSize)
	amount = virtualGroupParams.GvgStakingPerBytes.Mul(math.NewIntFromUint64(stakingStorageSize))
	log.Infow("begin to create a gvg for bucket migrate", "gvg_meta", gvgMeta, "amount", amount)

	return virtualGroupParams.DepositDenom, amount, nil
}

func (s *BucketMigrateScheduler) createGlobalVirtualGroupForBucketMigrate(vgfID uint32, secondarySPIDs []uint32, stakingSize uint64) error {
	denom, amount, err := calculateStakingSizeStrategy(s.manager, stakingSize)
	if err != nil {
		return err
	}
	return s.manager.baseApp.GfSpClient().CreateGlobalVirtualGroup(context.Background(), &gfspserver.GfSpCreateGlobalVirtualGroup{
		VirtualGroupFamilyId: vgfID,
		PrimarySpAddress:     s.manager.baseApp.OperatorAddress(), // it is useless
		SecondarySpIds:       secondarySPIDs,
		Deposit: &sdk.Coin{
			Denom:  denom,
			Amount: amount,
		},
	})
}

func (s *BucketMigrateScheduler) getSPInfoByBucketID(bucketID uint64) (*sptypes.StorageProvider, error) {
	bucketInfo, err := s.manager.baseApp.Consensus().QueryBucketInfoById(context.Background(), bucketID)
	if err != nil {
		return nil, err
	}
	bucketSPID, err := util.GetBucketPrimarySPID(context.Background(), s.manager.baseApp.Consensus(), bucketInfo)
	if err != nil {
		return nil, err
	}
	return s.manager.virtualGroupManager.QuerySPByID(bucketSPID)
}

func (s *BucketMigrateScheduler) getSrcSPAndDestSPFromMigrateEvent(event *storagetypes.EventMigrationBucket) (srcSP, destSP *sptypes.StorageProvider, err error) {
	srcSP, err = s.getSPInfoByBucketID(event.BucketId.Uint64())
	if err != nil {
		log.Errorw("failed to query the source sp of a bucket migration", "error", err, "migration_bucket_events", event)
		return nil, nil, err
	}

	destSP, err = s.manager.virtualGroupManager.QuerySPByID(event.DstPrimarySpId)
	if err != nil {
		log.Errorw("failed to query sp", "error", err, "migration_bucket_events", event)
		return nil, nil, err
	}
	return srcSP, destSP, nil
}

// sameMigration reports whether two blocks in which a migration of a bucket started belong to the same migration. A
// block that is not known, 0, can be the one of any migration.
func sameMigration(startBlock, block uint64) bool {
	return startBlock == 0 || block == 0 || startBlock == block
}

// produceBucketMigrateExecutePlan returns the plan for a bucket that migrates to this sp since the block. A migration
// that this sp has started before continues from its saved units; a new one picks its dest gvgs and has the source sp
// deduct quota. If this sp still has another migration of the bucket, that one ends as cancelled first.
func (s *BucketMigrateScheduler) produceBucketMigrateExecutePlan(event *storagetypes.EventMigrationBucket, block uint64) (*BucketMigrateExecutePlan, error) {
	var (
		primarySPGVGList   []*virtualgrouptypes.GlobalVirtualGroup
		plan               *BucketMigrateExecutePlan
		err                error
		migrateBucketUnits []*BucketMigrateGVGExecuteUnit
		migrateGVGUnitMeta []*spdb.MigrateGVGUnitMeta
	)

	if running, planErr := s.getExecutePlanByBucketID(event.BucketId.Uint64()); planErr == nil {
		if sameMigration(running.startBlock, block) {
			return nil, nil // it goes on
		}
		log.Infow("another migration of the bucket has started since", "bucket_id", running.bucketID, "start_block", running.startBlock, "block", block)
		return nil, s.endAttempt(running.bucketID, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE)
	}

	// 1) check chain's bucket status
	expected, err := s.checkBucketFromChain(event.BucketId.Uint64(), storagetypes.BUCKET_STATUS_MIGRATING)
	if err != nil {
		return nil, err
	}
	if !expected {
		return nil, nil
	}

	// 2) new bucket migrate execute plan
	bucketID := event.BucketId.Uint64()

	log.Debugw("produce bucket migrate execute plan", "bucketID", bucketID, "migration_bucket_events", event)
	// query metadata service to get primary sp's gvg list.
	primarySPGVGList, err = s.manager.baseApp.GfSpClient().ListGlobalVirtualGroupsByBucket(context.Background(), bucketID)
	if err != nil {
		log.Errorw("failed to list gvg ", "error", err, "migration_bucket_events", event)
		return nil, errors.New("failed to list gvg")
	}

	srcSP, destSP, err := s.getSrcSPAndDestSPFromMigrateEvent(event)
	if err != nil {
		return nil, err
	}

	plan = newBucketMigrateExecutePlan(s.manager, event.BucketId.Uint64(), s, srcSP)
	plan.startBlock = block
	conflictChecker := NewSPConflictChecker(plan, srcSP, destSP, bucketID)

	state, err := s.manager.baseApp.GfSpDB().QueryMigrateBucketState(bucketID)
	if err != nil {
		return nil, err
	}
	started := migrationRunning(state)
	switch storetypes.BucketMigrationState(state) {
	case storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_REJECT_TX_EVENT_DONE,
		storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE:
		// the end of the migration before this one was cut short, or waits for its source sp: that is told a last time
		s.settleRounds[bucketID] = settleMaxRounds - 1
		return nil, s.endAttempt(bucketID, storetypes.BucketMigrationState(state))
	case storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_COMPLETE_TX_EVENT_DONE:
		log.Debugw("the bucket migration waits for the end of the migration before it", "bucket_id", bucketID, "state", state)
		return nil, nil
	case storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_GC_DOING,
		storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING:
		// the end of this migration decides about the pieces that are left here
		if !s.manager.dropGCBucketMigrationTask(bucketID) {
			log.Debugw("the bucket migration waits for the executor that cleans up the bucket", "bucket_id", bucketID)
			return nil, nil
		}
		s.endGC(bucketID)
	}
	if started {
		record, recordErr := s.manager.baseApp.GfSpDB().QueryMigrateBucketProgress(bucketID)
		if recordErr != nil {
			return nil, recordErr
		}
		if !sameMigration(record.SubscribedBlockHeight, block) {
			log.Infow("another migration of the bucket has started since", "bucket_id", bucketID, "start_block", record.SubscribedBlockHeight, "block", block)
			return nil, s.endAttempt(bucketID, storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE)
		}
		migrateGVGUnitMeta, err = s.manager.baseApp.GfSpDB().ListMigrateGVGUnitsByBucketID(bucketID)
		if err != nil {
			return nil, err
		}

		usable, checkErr := s.savedUnitsUsable(primarySPGVGList, migrateGVGUnitMeta)
		if checkErr != nil {
			return nil, checkErr
		}
		// 2) not match, generate migrate gvg again
		if !usable {
			// delete db & gerenate again
			err = s.manager.baseApp.GfSpDB().DeleteMigrateGVGUnitsByBucketID(bucketID)
			if err != nil {
				return nil, err
			}
			migrateBucketUnits, err = conflictChecker.GenerateMigrateBucketUnits(false)
		} else {
			migrateBucketUnits, err = conflictChecker.GenerateMigrateBucketUnits(true)
		}
	} else {
		if err = s.manager.baseApp.GfSpDB().DeleteMigrateGVGUnitsByBucketID(bucketID); err != nil {
			return nil, err
		}
		migrateBucketUnits, err = conflictChecker.GenerateMigrateBucketUnits(false)
	}

	if err != nil {
		log.Errorw("failed to produce bucket migrate plan", "error", err, "bucket_id", bucketID)
		return nil, err
	}

	for _, migrateBucketUnit := range migrateBucketUnits {
		plan.gvgUnitMap[migrateBucketUnit.SrcGVG.GetId()] = migrateBucketUnit
	}

	log.Debugw("produce bucket migrate execute plan list", "primarySPGVGList", primarySPGVGList, "bucket_gvg_list_len", len(primarySPGVGList), "EventMigrationBucket", event)
	if len(plan.gvgUnitMap) == 0 {
		// an empty bucket ends here, and it will not return a plan. The execution will not continue.
		if started {
			err = plan.complete()
		} else if err = s.manager.baseApp.GfSpDB().StartBucketMigration(bucketID, block, int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_INIT_UNSPECIFIED)); err == nil {
			err = plan.syncQuotaAndComplete()
		}
		if err != nil {
			log.Errorw("failed to complete the migration of an empty bucket", "error", err, "EventMigrationBucket", event)
			return nil, err
		}

		log.Infow("bucket is empty, send complete migrate bucket tx directly", "bucket_id", bucketID)
		return nil, nil
	}

	// lock quota
	if !started {
		if err = plan.manager.bucketMigrateScheduler.PreMigrateBucket(bucketID, plan.srcSP); err != nil {
			log.Errorw("failed to pre migrate bucket(lock src sp quota)", "bucket_id", bucketID, "error", err)
			return nil, err
		}
		// the record of the migration before this one stays until this one has started
		if err = s.manager.baseApp.GfSpDB().StartBucketMigration(bucketID, block, int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_PRE_DEDUCT_QUOTA_DONE)); err != nil {
			return nil, err
		}
	}

	if err = plan.storeToDB(); err != nil {
		log.Errorw("failed to generate migrate execute plan due to store db", "error", err)
	}

	log.Infow("succeed to produce bucket migrate execute plan list", "primary_sp_gvg_list", primarySPGVGList, "bucket_gvg_list_len", len(primarySPGVGList), "EventMigrationBucket", event)
	return plan, err
}

func (s *BucketMigrateScheduler) getExecutePlanByBucketID(bucketID uint64) (*BucketMigrateExecutePlan, error) {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	executePlan, ok := s.executePlanIDMap[bucketID]
	if ok {
		return executePlan, nil
	} else {
		return nil, errors.New("no such execute plan")
	}
}

// nextTaskCreateTime returns the create time for the migrate gvg tasks of a new plan of the bucket. It is later than the
// start of this scheduler and than the tasks of the plans before, so that a report is only taken for the plan whose task
// it is about.
func (s *BucketMigrateScheduler) nextTaskCreateTime(bucketID uint64) int64 {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if s.taskCreateTimes == nil {
		s.taskCreateTimes = make(map[uint64]int64)
	}
	s.taskCreateTimes[bucketID] = max(time.Now().Unix(), s.startTime+1, s.taskCreateTimes[bucketID]+1)
	return s.taskCreateTimes[bucketID]
}

// isDestGVG reports whether a running migration copies a bucket into the gvg.
func (s *BucketMigrateScheduler) isDestGVG(gvgID uint32) bool {
	s.mutex.RLock()
	defer s.mutex.RUnlock()
	for _, plan := range s.executePlanIDMap {
		for _, unit := range plan.gvgUnitMap {
			if unit.DestGVG.GetId() == gvgID {
				return true
			}
		}
	}
	return false
}

// takeExecutePlan removes the plan of a bucket and returns it, or nil if there is none.
func (s *BucketMigrateScheduler) takeExecutePlan(bucketID uint64) *BucketMigrateExecutePlan {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	executePlan := s.executePlanIDMap[bucketID]
	delete(s.executePlanIDMap, bucketID)
	return executePlan
}

// listExecutePlan lists the running migrations to this sp by the saved state of their units.
func (s *BucketMigrateScheduler) listExecutePlan() (*gfspserver.GfSpQueryBucketMigrateResponse, error) {
	s.mutex.RLock()
	bucketIDs := slices.Sorted(maps.Keys(s.executePlanIDMap))
	s.mutex.RUnlock()

	res := &gfspserver.GfSpQueryBucketMigrateResponse{SelfSpId: s.selfSP.GetId()}
	for _, bucketID := range bucketIDs {
		units, err := s.manager.baseApp.GfSpDB().ListMigrateGVGUnitsByBucketID(bucketID)
		if err != nil {
			log.Errorw("failed to list the units of a bucket migration", "bucket_id", bucketID, "error", err)
			return nil, err
		}
		plan := &gfspserver.GfSpBucketMigrate{BucketId: bucketID}
		for _, unit := range units {
			if MigrateStatus(unit.MigrateStatus) == Migrated {
				plan.Finished++
			}
			plan.MigratedBytesSize += unit.MigratedBytesSize
			plan.GvgTask = append(plan.GvgTask, &gfspserver.GfSpMigrateGVG{
				SrcGvgId:             unit.GlobalVirtualGroupID,
				DestGvgId:            unit.DestGlobalVirtualGroupID,
				LastMigratedObjectId: unit.LastMigratedObjectID,
				Status:               int32(unit.MigrateStatus),
			})
		}
		res.BucketMigrate = append(res.BucketMigrate, plan)
	}
	log.Debugw("succeed to query bucket migrate", "response", res)
	return res, nil
}

// UpdateMigrateProgress saves what a migrate gvg task reports and puts the task back into the queue. A report counts
// only for the task that the running plan of the bucket has pushed for the gvg and has not seen finished; for any other
// task it returns ErrCanceledTask.
func (s *BucketMigrateScheduler) UpdateMigrateProgress(task task.MigrateGVGTask) error {
	log.Infow("start to update migrate progress", "task", task)

	executePlan, err := s.getExecutePlanByBucketID(task.GetBucketID())
	if err != nil {
		s.manager.migrateGVGQueuePopReported(task)
		return ErrCanceledTask
	}
	executePlan.mux.Lock()
	defer executePlan.mux.Unlock()
	gvgID := task.GetSrcGvg().GetId()

	migrateExecuteUnit, ok := executePlan.gvgUnitMap[gvgID]
	if executePlan.ctx.Err() != nil || !ok || migrateExecuteUnit.MigrateStatus != Migrating ||
		migrateExecuteUnit.TaskCreateTime != task.GetCreateTime() {
		return ErrCanceledTask
	}
	if err = s.manager.migrateGVGQueuePopByLimitAndPushAgain(task, true); err != nil {
		log.Errorw("failed to push task to migrate gvg queue", "task", task, "error", err)
		return err
	}
	if task.GetFinished() {
		// its task has left the queue: a unit that can't be saved as migrated gets another one
		defer func() {
			if migrateExecuteUnit.MigrateStatus == Migrating {
				migrateExecuteUnit.MigrateStatus = WaitForMigrate
			}
		}()
	}
	migrateKey := MakeBucketMigrateKey(migrateExecuteUnit.BucketID, migrateExecuteUnit.SrcGVG.GetId())

	if err = executePlan.manager.baseApp.GfSpDB().UpdateMigrateGVGMigratedBytesSize(migrateKey, task.GetMigratedBytesSize()); err != nil {
		log.Errorw("update migrate gvg migrated bytes size", "migrate_key", migrateKey, "migrated_bytes", task.GetMigratedBytesSize(), "error", err)
		return err
	}

	if task.GetFinished() {
		if err = executePlan.updateMigrateGVGStatus(migrateKey, task, migrateExecuteUnit, Migrated); err != nil {
			log.Errorw("failed to update migrate gvg status", "migrate_key", migrateKey, "error", err)
			return err
		}
	} else {
		// The report task from executor keeps track of the err when acquiring data from the src SP, if a gvg's migration
		// continuously fails(The LastMigratedObjectID stays still); it will send a tx to reject the migration
		if task.Error() != nil {
			log.Errorw("report migrate progress task", "migrate_key", migrateKey, "error", task.Error())
			migrateGVGUnit, queryErr := executePlan.QueryMigrateGVG(migrateKey)
			if queryErr != nil {
				log.Errorw("failed to query migrate gvg unit", "error", queryErr)
				return queryErr
			}
			log.Debugw("migrateGVGUnit", "migrate_key", migrateKey, "migrateGVGUnit", migrateGVGUnit)
			if task.GetLastMigratedObjectID() == migrateGVGUnit.LastMigratedObjectID {
				if migrateGVGUnit.RetryTime+1 >= migrateGVGTaskMaxRetry {
					if err = executePlan.rejectBucketMigration(); err != nil {
						log.Errorw("failed to send reject bucket migration tx to chain", "error", err, "migrateExecuteUnit", migrateExecuteUnit)
						return err
					}
					return nil
				}
				if err = executePlan.UpdateMigrateGVGRetryCount(migrateKey, migrateGVGUnit.RetryTime+1); err != nil {
					log.Errorw("failed to update migrate gvg retry count", "migrate_key", migrateKey, "error", err)
					return err
				}
				return nil
			}
		}
		err = executePlan.UpdateMigrateGVGLastMigratedObjectID(migrateKey, task.GetLastMigratedObjectID())
		if err != nil {
			log.Errorw("failed to update migrate gvg last migrate object id", "migrate_key", migrateKey, "error", err)
			return err
		}
		migrateExecuteUnit.LastMigratedObjectID = task.GetLastMigratedObjectID()
		migrateExecuteUnit.MigratedBytesSize = task.GetMigratedBytesSize()
	}
	return nil
}

func (s *BucketMigrateScheduler) UpdateBucketMigrationGCProgress(ctx context.Context, gcBucketMigrationTask task.GCBucketMigrationTask) error {
	// the state of a gc that goes on is left as it is
	var state storetypes.BucketMigrationState
	if gcBucketMigrationTask.GetFinished() {
		state = storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED
	}

	meta := spdb.MigrateBucketProgressMeta{
		BucketID:         gcBucketMigrationTask.GetBucketID(),
		MigrateState:     int(state),
		LastGcObjectID:   gcBucketMigrationTask.GetLastGCObjectID(),
		LastGcGvgID:      gcBucketMigrationTask.GetLastGCGvgID(),
		TotalGvgNum:      uint32(gcBucketMigrationTask.GetTotalGvgNum()),
		GcFinishedGvgNum: uint32(gcBucketMigrationTask.GetGCFinishedGvgNum()),
	}
	if err := s.manager.baseApp.GfSpDB().UpdateBucketMigrationGCProgress(meta); err != nil {
		log.CtxErrorw(ctx, "failed to update bucket migration gc progress", "task", gcBucketMigrationTask, "error", err)
		return err
	}
	return nil
}

func bucketCacheKey(bucketId uint64) string {
	return fmt.Sprintf("bucketid:%d", bucketId)
}

// BucketCache is an LRU cache.
type BucketCache struct {
	sync.RWMutex
	// MaxEntries is the maximum number of cache entries before
	// an item is evicted. Zero means no limit.
	maxEntries int

	lruIndex   *list.List
	ttlIndex   []*list.Element
	cache      map[string]*list.Element
	expiration time.Duration
}

type bucketEntry struct {
	key       string
	value     interface{}
	timestamp time.Time
}

// NewBucketCache creates a new Cache.
// If maxEntries is zero, the cache has no limit and it's assumed
// that eviction is done by the caller.
func NewBucketCache(maxEntries int, expire time.Duration) *BucketCache {
	c := &BucketCache{
		maxEntries: maxEntries,
		expiration: expire,
		lruIndex:   list.New(),
		cache:      make(map[string]*list.Element),
	}
	if c.expiration > 0 {
		c.ttlIndex = make([]*list.Element, 0)
		go c.cleanExpired()
	}
	return c
}

// cleans expired entries performing minimal checks
func (c *BucketCache) cleanExpired() {
	for {
		c.RLock()
		if len(c.ttlIndex) == 0 {
			c.RUnlock()
			time.Sleep(c.expiration)
			continue
		}
		e := c.ttlIndex[0]

		en := e.Value.(*bucketEntry)
		exp := en.timestamp.Add(c.expiration)
		c.RUnlock()
		if time.Now().After(exp) {
			c.Lock()
			c.removeElement(e)
			c.Unlock()
		} else {
			time.Sleep(time.Since(exp))
		}
	}
}

// Set adds a value to the cache
func (c *BucketCache) Set(key string, value interface{}) {
	c.Lock()
	if c.cache == nil {
		c.cache = make(map[string]*list.Element)
		c.lruIndex = list.New()
		if c.expiration > 0 {
			c.ttlIndex = make([]*list.Element, 0)
		}
	}

	if e, ok := c.cache[key]; ok {
		c.lruIndex.MoveToFront(e)

		en := e.Value.(*bucketEntry)
		en.value = value
		en.timestamp = time.Now()

		c.Unlock()
		return
	}
	e := c.lruIndex.PushFront(&bucketEntry{key: key, value: value, timestamp: time.Now()})
	if c.expiration > 0 {
		c.ttlIndex = append(c.ttlIndex, e)
	}
	c.cache[key] = e

	if c.maxEntries != 0 && c.lruIndex.Len() > c.maxEntries {
		c.removeOldest()
	}
	c.Unlock()
}

// Get looks up a key's value from the cache.
func (c *BucketCache) Get(key string) (value interface{}, ok bool) {
	c.Lock()
	defer c.Unlock()
	if c.cache == nil {
		return
	}
	if e, hit := c.cache[key]; hit {
		c.lruIndex.MoveToFront(e)
		return e.Value.(*bucketEntry).value, true
	}
	return
}

// Delete removes the provided key from the cache.
func (c *BucketCache) Delete(key string) {
	c.Lock()
	defer c.Unlock()
	if c.cache == nil {
		return
	}
	if e, hit := c.cache[key]; hit {
		c.removeElement(e)
	}
}

// RemoveOldest removes the oldest item from the cache.
func (c *BucketCache) removeOldest() {
	if c.cache == nil {
		return
	}
	e := c.lruIndex.Back()
	if e != nil {
		c.removeElement(e)
	}
}

func (c *BucketCache) removeElement(e *list.Element) {
	c.lruIndex.Remove(e)
	if c.expiration > 0 {
		for i, se := range c.ttlIndex {
			if se == e {
				// delete
				copy(c.ttlIndex[i:], c.ttlIndex[i+1:])
				c.ttlIndex[len(c.ttlIndex)-1] = nil
				c.ttlIndex = c.ttlIndex[:len(c.ttlIndex)-1]
				break
			}
		}
	}
	if e.Value != nil {
		kv := e.Value.(*bucketEntry)
		delete(c.cache, kv.key)
	}
}

// Len returns the number of items in the cache.
func (c *BucketCache) Len() int {
	c.RLock()
	defer c.RUnlock()
	if c.cache == nil {
		return 0
	}
	return c.lruIndex.Len()
}

// Flush empties the whole cache
func (c *BucketCache) Flush() {
	c.Lock()
	defer c.Unlock()
	c.lruIndex = list.New()
	if c.expiration > 0 {
		c.ttlIndex = make([]*list.Element, 0)
	}
	c.cache = make(map[string]*list.Element)
}

type SPConflictChecker struct {
	plan     *BucketMigrateExecutePlan
	srcSP    *sptypes.StorageProvider
	selfSP   *sptypes.StorageProvider
	bucketID uint64
}

// NewSPConflictChecker returns a SP conflicted checker instance.
func NewSPConflictChecker(p *BucketMigrateExecutePlan, src, dest *sptypes.StorageProvider, bucketID uint64) *SPConflictChecker {
	return &SPConflictChecker{
		plan:     p,
		srcSP:    src,
		selfSP:   dest,
		bucketID: bucketID,
	}
}

// replace SecondarySp which is in STATUS_GRACEFUL_EXITING
func (checker *SPConflictChecker) replaceExitingSP(secondarySPIDs []uint32) ([]uint32, error) {
	replacedSPIDs := secondarySPIDs
	excludedSPIDs := secondarySPIDs

	for idx, spID := range secondarySPIDs {
		sp, err := checker.plan.manager.virtualGroupManager.QuerySPByID(spID)
		if err != nil {
			log.Errorw("failed to query sp", "error", err)
			return nil, err
		}
		if sp.Status == sptypes.STATUS_GRACEFUL_EXITING {
			replacedSP, pickErr := checker.plan.manager.virtualGroupManager.PickSPByFilter(NewPickDestSPFilterWithSlice(excludedSPIDs))
			if pickErr != nil {
				log.Errorw("failed to pick new sp to replace exiting secondary sp", "excludedSPIDs", excludedSPIDs, "error", pickErr)
				return nil, pickErr
			}
			replacedSPIDs[idx] = replacedSP.GetId()
			excludedSPIDs = append(excludedSPIDs, replacedSP.GetId())
		}
	}

	return replacedSPIDs, nil
}

func (checker *SPConflictChecker) generateMigrateBucketUnitsFromDB(primarySPGVGList []*virtualgrouptypes.GlobalVirtualGroup) ([]*BucketMigrateGVGExecuteUnit, error) {
	bucketID := checker.bucketID
	var bucketMigrateUnits []*BucketMigrateGVGExecuteUnit
	migrateGVGUnitMeta, err := checker.plan.manager.baseApp.GfSpDB().ListMigrateGVGUnitsByBucketID(bucketID)
	if err != nil {
		return nil, err
	}

	chainGVGMap := make(map[uint32]*virtualgrouptypes.GlobalVirtualGroup)
	for _, gvg := range primarySPGVGList {
		chainGVGMap[gvg.GetId()] = gvg
	}

	// Using migrateGVGUnitMeta to construct PrimaryGVGIDMapMigrateUnits and execute them one by one.
	for _, migrateGVG := range migrateGVGUnitMeta {
		srcSP, queryErr := checker.plan.manager.virtualGroupManager.QuerySPByID(migrateGVG.SrcSPID)
		if queryErr != nil {
			log.Errorw("failed to query sp", "error", queryErr, "sp_info", srcSP)
			return nil, queryErr
		}
		destSP, queryErr := checker.plan.manager.virtualGroupManager.QuerySPByID(migrateGVG.DestSPID)
		if queryErr != nil {
			log.Errorw("failed to query sp", "error", queryErr, "sp_info", destSP)
			return nil, queryErr
		}

		srcGvg, ok := chainGVGMap[migrateGVG.GlobalVirtualGroupID]
		if ok {
			destGvg, err := checker.plan.manager.baseApp.Consensus().QueryGlobalVirtualGroup(context.Background(), migrateGVG.DestGlobalVirtualGroupID)
			if err != nil {
				return nil, err
			}
			migrateStatus := MigrateStatus(migrateGVG.MigrateStatus)
			if migrateStatus == Migrating {
				// the task of the unit is not in the queue of this process
				migrateStatus = WaitForMigrate
			}
			bucketUnit := newBucketMigrateGVGExecuteUnit(bucketID, srcGvg, srcSP, destSP, migrateStatus, migrateGVG.LastMigratedObjectID, destGvg)
			bucketUnit.MigratedBytesSize = migrateGVG.MigratedBytesSize
			bucketMigrateUnits = append(bucketMigrateUnits, bucketUnit)
			log.Debugw("succeeded to generate a new bucket migrate uint", "migrate_execute_unit", bucketUnit, "bucket_id", bucketID)
		} else {
			// gvgChecker has verified and this scenario should not occur.
			log.Debugw("failed to get src gvg", "gvg_id", migrateGVG.GlobalVirtualGroupID)
		}
	}

	return bucketMigrateUnits, nil
}

func (checker *SPConflictChecker) generateMigrateBucketUnitsFromMemory(primarySPGVGList []*virtualgrouptypes.GlobalVirtualGroup) ([]*BucketMigrateGVGExecuteUnit, error) {
	var (
		destGVG            *vgmgr.GlobalVirtualGroupMeta
		destFamilyID       uint32
		bucketMigrateUnits []*BucketMigrateGVGExecuteUnit
	)
	for _, srcGVG := range primarySPGVGList {
		srcSecondarySPIDs := make([]uint32, len(srcGVG.GetSecondarySpIds()))
		copy(srcSecondarySPIDs, srcGVG.GetSecondarySpIds())
		// check sp exiting
		secondarySPIDs, err := checker.replaceExitingSP(srcSecondarySPIDs)
		if err != nil {
			log.Errorw("failed to pick sp to replace exiting sp", "srcSecondarySPIDs", srcSecondarySPIDs, "secondarySPIDs", secondarySPIDs, "bucket_id", checker.bucketID)
			return nil, err
		}

		// check conflicts.
		conflictedIndex, errNotInSecondarySPs := util.GetSecondarySPIndexFromGVG(srcGVG, checker.selfSP.GetId())
		log.Debugw("prepare to check conflicts", "srcGVG", srcGVG, "destSP", checker.selfSP, "conflictedIndex", conflictedIndex, "bucket_id", checker.bucketID)
		if errNotInSecondarySPs == nil {
			// gvg has conflicts.
			excludedSPIDs := srcGVG.GetSecondarySpIds()
			replacedSP, pickErr := checker.plan.manager.virtualGroupManager.PickSPByFilter(NewPickDestSPFilterWithSlice(excludedSPIDs))
			if pickErr != nil {
				log.Errorw("failed to pick new sp to replace conflict secondary sp", "srcGVG", srcGVG, "destSP", checker.selfSP, "excludedSPIDs", excludedSPIDs, "error", pickErr, "bucket_id", checker.bucketID)
				return nil, pickErr
			}
			secondarySPIDs[conflictedIndex] = replacedSP.GetId()
			log.Debugw("succeeded to resolve conflict", "excludedSPIDs", excludedSPIDs, "bucket_id", checker.bucketID)
		}
		log.Debugw("prepare to pick new gvg", "secondarySPIDs", secondarySPIDs, "bucket_id", checker.bucketID)
		destGVG, err = checker.plan.scheduler.pickGlobalVirtualGroupForBucketMigrate(NewPickDestGVGFilter(destFamilyID, secondarySPIDs, srcGVG.StoredSize))
		if err != nil {
			log.Errorw("failed to pick gvg for migrate bucket", "error", err, "bucket_id", checker.bucketID)
			return nil, err
		}
		destFamilyID = destGVG.FamilyID
		destGlobalVirtualGroup := &virtualgrouptypes.GlobalVirtualGroup{
			Id: destGVG.ID, FamilyId: destGVG.FamilyID, PrimarySpId: destGVG.PrimarySPID,
			SecondarySpIds: destGVG.SecondarySPIDs, StoredSize: destGVG.StakingStorageSize,
		}

		bucketUnit := newBucketMigrateGVGExecuteUnit(checker.bucketID, srcGVG, checker.srcSP, checker.selfSP, WaitForMigrate, 0, destGlobalVirtualGroup)
		bucketMigrateUnits = append(bucketMigrateUnits, bucketUnit)
		log.Infow("succeeded to generate a new bucket migrate unit", "migrate_execute_unit", bucketUnit, "bucket_id", checker.bucketID)
	}

	return bucketMigrateUnits, nil
}

// GenerateMigrateBucketUnits generate the migrate bucket units.
func (checker *SPConflictChecker) GenerateMigrateBucketUnits(buildMetaByDB bool) ([]*BucketMigrateGVGExecuteUnit, error) {
	var (
		err                error
		primarySPGVGList   []*virtualgrouptypes.GlobalVirtualGroup
		bucketMigrateUnits []*BucketMigrateGVGExecuteUnit
	)
	primarySPGVGList, err = checker.plan.manager.baseApp.GfSpClient().ListGlobalVirtualGroupsByBucket(context.Background(), checker.bucketID)
	if err != nil {
		log.Errorw("failed to list gvg", "error", err, "bucket_id", checker.bucketID)
		return nil, errors.New("failed to list gvg")
	}

	if buildMetaByDB {
		bucketMigrateUnits, err = checker.generateMigrateBucketUnitsFromDB(primarySPGVGList)
	} else {
		bucketMigrateUnits, err = checker.generateMigrateBucketUnitsFromMemory(primarySPGVGList)
	}

	log.Infow("succeeded to generate migrate bucket units", "bucket_id", checker.bucketID, "bucket_migrate_units", bucketMigrateUnits, "error", err)
	return bucketMigrateUnits, err
}

func SendAndConfirmCompleteMigrateBucketTx(baseApp *gfspapp.GfSpBaseApp, msg *storagetypes.MsgCompleteMigrateBucket) error {
	return SendAndConfirmTx(baseApp.Consensus(),
		func() (string, error) {
			var (
				txHash string
				txErr  error
			)
			if txHash, txErr = baseApp.GfSpClient().CompleteMigrateBucket(context.Background(), msg); txErr != nil && !isAlreadyExists(txErr) {
				log.Errorw("failed to send complete migrate bucket msg to chain", "complete_migrate_bucket_msg", msg, "error", txErr)
				return "", txErr
			}
			return txHash, nil
		})
}

func UpdateBucketMigrationProgress(baseApp *gfspapp.GfSpBaseApp, bucketID uint64, migrateState storetypes.BucketMigrationState) error {
	if err := baseApp.GfSpDB().UpdateBucketMigrationProgress(bucketID, int(migrateState)); err != nil {
		log.Errorw("failed to update bucket migration progress", "bucket_id", bucketID, "state", migrateState, "error", err)
		return err
	}
	return nil
}

func verifySecondarySpBlsSignature(secondarySpBlsKey []byte, signature, sigDoc []byte, spID uint32) error {
	publicKey, err := bls.UnmarshalPublicKey(secondarySpBlsKey)
	if err != nil {
		return err
	}
	sig, err := bls.UnmarshalSignature(signature)
	if err != nil {
		return err
	}
	if !sig.Verify(publicKey, sigDoc, votepool.DST) {
		return fmt.Errorf("failed to verify SP[%d] bls signature", spID)
	}
	return nil
}
