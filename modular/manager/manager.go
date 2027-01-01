package manager

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/module"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	"github.com/mocachain/moca-storage-provider/pkg/log"
	"github.com/mocachain/moca-storage-provider/pkg/metrics"
	"github.com/mocachain/moca-storage-provider/store/types"
	"github.com/mocachain/moca-storage-provider/util"
)

const (
	// DiscontinueBucketReason defines the reason for stop serving
	DiscontinueBucketReason = "testnet cleanup"

	// DiscontinueBucketLimit define the max buckets to fetch in a single request
	DiscontinueBucketLimit = int64(500)

	// RejectUnSealObjectRetry defines the retry number of sending reject unseal object tx.
	RejectUnSealObjectRetry = 3

	// RejectUnSealObjectTimeout defines the timeout of sending reject unseal object tx.
	RejectUnSealObjectTimeout = 3

	// ShadowIntegrity
	DefaultGCStaleVersionLimit = 10
)

var _ module.Manager = &ManageModular{}

var (
	newBucketMigrateSchedulerFn = NewBucketMigrateScheduler
	newSPExitSchedulerFn        = NewSPExitScheduler
	migrateSchedulerStartDelay  = 5 * time.Second
)

type ManageModular struct {
	baseApp *gfspapp.GfSpBaseApp
	scope   rcmgr.ResourceScope

	dispatchMux sync.Mutex
	taskAdded   chan struct{} // tells one waiting DispatchTask that there is a new task

	// loading task at startup.
	enableLoadTask           bool
	loadTaskLimitToReplicate int
	loadTaskLimitToSeal      int

	uploadMux                 sync.Mutex                 // makes one step of each change of the upload queues
	movingUploads             map[task.TKey]movingUpload // the unfinished uploads between two queues, guarded by uploadMux
	uploadQueue               taskqueue.TQueueOnStrategy
	resumableUploadQueue      taskqueue.TQueueOnStrategy
	replicateQueue            taskqueue.TQueueOnStrategyWithLimit
	sealQueue                 taskqueue.TQueueOnStrategyWithLimit
	receiveQueue              taskqueue.TQueueOnStrategyWithLimit
	gcObjectQueue             taskqueue.TQueueOnStrategyWithLimit
	gcObjectQueueMux          sync.Mutex // makes one step of each report of a gc object task and each push of a new one
	gcZombieQueue             taskqueue.TQueueOnStrategyWithLimit
	gcMetaQueue               taskqueue.TQueueOnStrategyWithLimit
	gcBucketMigrationQueue    taskqueue.TQueueOnStrategyWithLimit
	gcStaleVersionObjectQueue taskqueue.TQueueOnStrategyWithLimit

	downloadQueue      taskqueue.TQueueOnStrategy
	challengeQueue     taskqueue.TQueueOnStrategy
	recoveryQueue      taskqueue.TQueueOnStrategyWithLimit
	migrateGVGQueue    taskqueue.TQueueOnStrategyWithLimit
	migrateGVGQueueMux sync.Mutex

	maxUploadObjectNumber           int
	maxUploadObjectNumberPerAccount int

	gcObjectTimeInterval  int
	gcBlockHeight         uint64
	gcObjectBlockInterval uint64
	gcSafeBlockDistance   uint64

	gcZombiePieceEnabled              bool
	gcZombiePieceTimeInterval         int
	gcZombiePieceObjectID             uint64
	gcZombiePieceObjectIDInterval     uint64
	gcZombiePieceSafeObjectIDDistance uint64

	gcMetaEnabled      bool
	gcMetaTimeInterval int

	gcStaleVersionObjectEnabled      bool
	gcStaleVersionObjectTimeInterval int
	// the last shadow integrity meta that gcObjectStaleVersionPiece listed
	gcStaleVersionObjectID        uint64
	gcStaleVersionRedundancyIndex int32
	// the seconds for which the pieces of an old version are kept
	gcStaleVersionKeepTime int
	// the last old version that gcOldVersionPiece listed
	gcOldVersionID uint64

	gcExpiredOffChainAuthKeysEnabled      bool
	gcExpiredOffChainAuthKeysTimeInterval int

	syncConsensusInfoInterval uint64
	statisticsOutputInterval  int
	syncAvailableVGFInterval  int

	discontinueBucketEnabled       bool
	discontinueBucketTimeInterval  int
	discontinueBucketKeepAliveDays int

	spID                     uint32
	virtualGroupManager      vgmgr.VirtualGroupManager
	bucketMigrateScheduler   *BucketMigrateScheduler
	spExitScheduler          *SPExitScheduler
	enableBucketMigrateCache bool
	preMigrateMux            sync.Mutex // held while the quota for a bucket migration is deducted

	subscribeSPExitEventInterval        uint
	subscribeBucketMigrateEventInterval uint
	subscribeSwapOutEventInterval       uint

	loadReplicateTimeout int64
	loadSealTimeout      int64

	gvgPreferSPList []uint32

	recoveryFailedList []string

	recoverStartMux   sync.Mutex // held while the recoveries of the slots are started
	recoveriesResumed bool       // guarded by recoverStartMux
	recoverRecordMux  sync.Mutex // held while the progress record or the failed objects of a recovered GVG are written or deleted

	recoverMtx      sync.RWMutex
	recoveryTaskMap map[string]string

	recoverObjectStats      *ObjectsSegmentsStats // objectId -> ObjectSegmentsStats
	recoverProcessCount     atomic.Int64
	verifyTerminationSignal atomic.Int64

	spBlackList          []uint32
	gvgBlackList         vgmgr.IDSet
	enableHealthyChecker bool

	enableTaskRetryScheduler    bool
	rejectUnsealThresholdSecond uint64
	taskRetryScheduler          *TaskRetryScheduler

	spMonthlyFreeQuota uint64
}

func (m *ManageModular) Name() string {
	return module.ManageModularName
}

func (m *ManageModular) Start(ctx context.Context) error {
	m.uploadQueue.SetRetireTaskStrategy(m.GCUploadObjectQueue)
	m.resumableUploadQueue.SetRetireTaskStrategy(m.GCResumableUploadObjectQueue)
	m.replicateQueue.SetRetireTaskStrategy(m.GCReplicatePieceQueue)
	m.replicateQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
	m.replicateQueue.SetAccountStrategy(uploadAccount)
	m.sealQueue.SetRetireTaskStrategy(m.GCSealObjectQueue)
	m.sealQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
	m.sealQueue.SetAccountStrategy(uploadAccount)
	m.receiveQueue.SetRetireTaskStrategy(m.GCReceiveQueue)
	m.receiveQueue.SetFilterTaskStrategy(m.FilterReceiveTask)
	m.gcObjectQueue.SetRetireTaskStrategy(m.ResetGCObjectTask)
	m.gcObjectQueue.SetFilterTaskStrategy(m.FilterGCTask)
	m.gcZombieQueue.SetRetireTaskStrategy(m.ResetGCZombieTask)
	m.gcZombieQueue.SetFilterTaskStrategy(m.FilterGCTask)
	m.gcMetaQueue.SetRetireTaskStrategy(m.ResetGCMetaTask)
	m.gcMetaQueue.SetFilterTaskStrategy(m.FilterGCTask)
	m.downloadQueue.SetRetireTaskStrategy(m.GCCacheQueue)
	m.challengeQueue.SetRetireTaskStrategy(m.GCCacheQueue)
	m.recoveryQueue.SetRetireTaskStrategy(m.GCRecoverQueue)
	m.recoveryQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
	m.migrateGVGQueue.SetRetireTaskStrategy(m.GCMigrateGVGQueue)
	m.migrateGVGQueue.SetFilterTaskStrategy(m.FilterGVGTask)
	m.gcBucketMigrationQueue.SetRetireTaskStrategy(m.GCBucketMigrationQueue)
	m.gcBucketMigrationQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
	m.gcStaleVersionObjectQueue.SetRetireTaskStrategy(m.ResetGCStaleVersionObjectQueue)
	m.gcStaleVersionObjectQueue.SetFilterTaskStrategy(m.FilterGCTask)

	scope, err := m.baseApp.ResourceManager().OpenService(m.Name())
	if err != nil {
		return err
	}
	m.scope = scope
	if err = m.LoadTaskFromDB(); err != nil {
		return err
	}
	if err = m.resumeRecoveries(); err != nil {
		return err
	}
	m.gvgBlackList = make(map[uint32]struct{}, 0)

	if len(m.spBlackList) > 0 {
		for _, sspID := range m.spBlackList {
			sspJoinGVGs, err := m.baseApp.GfSpClient().ListGlobalVirtualGroupsBySecondarySP(ctx, sspID)
			if err != nil {
				log.Errorw("failed to list GVGs by secondary sp", "spID", sspID, "error", err)
				return err
			}
			for _, gvg := range sspJoinGVGs {
				m.gvgBlackList[gvg.Id] = struct{}{}
			}
		}
	}
	m.startTaskRetryScheduler()
	go m.delayStartMigrateScheduler()
	go m.eventLoop(ctx)
	return nil
}

func (m *ManageModular) startTaskRetryScheduler() {
	if !m.enableTaskRetryScheduler {
		log.Info("Skip to start task retry scheduler")
		return
	}
	m.taskRetryScheduler = NewTaskRetryScheduler(m)
	m.taskRetryScheduler.Start()
}

func (m *ManageModular) delayStartMigrateScheduler() {
	// delay start to wait metadata service ready.
	// migrate scheduler init depend metadata.
	for {
		time.Sleep(migrateSchedulerStartDelay)
		var err error
		if m.bucketMigrateScheduler == nil {
			if m.bucketMigrateScheduler, err = newBucketMigrateSchedulerFn(m); err != nil {
				log.Errorw("failed to new bucket migrate scheduler", "error", err)
				continue
			}
			log.Info("succeed to start bucket migrate scheduler")
		}
		if m.spExitScheduler == nil {
			if m.spExitScheduler, err = newSPExitSchedulerFn(m); err != nil {
				log.Errorw("failed to new sp exit scheduler", "error", err)
				continue
			}
			log.Info("succeed to start sp exit scheduler")
		}
		log.Info("succeed to start migrate scheduler")
		return
	}
}

func (m *ManageModular) eventLoop(ctx context.Context) {
	m.syncConsensusInfo(ctx)
	gcObjectTicker := time.NewTicker(time.Duration(m.gcObjectTimeInterval) * time.Second)
	gcZombiePieceTicker := time.NewTicker(time.Duration(m.gcZombiePieceTimeInterval) * time.Second)
	gcMetaTicker := time.NewTicker(time.Duration(m.gcMetaTimeInterval) * time.Second)
	syncConsensusInfoTicker := time.NewTicker(time.Duration(m.syncConsensusInfoInterval) * time.Second)
	statisticsTicker := time.NewTicker(time.Duration(m.statisticsOutputInterval) * time.Second)
	discontinueBucketTicker := time.NewTicker(time.Duration(m.discontinueBucketTimeInterval) * time.Second)
	gcObjectStaleVersionPieceTicker := time.NewTicker(time.Duration(m.gcStaleVersionObjectTimeInterval) * time.Second)
	gcExpiredOffChainAuthKeysTicker := time.NewTicker(time.Duration(m.gcExpiredOffChainAuthKeysTimeInterval) * time.Second)
	syncAvailableVGFTicker := time.NewTicker(time.Duration(m.syncAvailableVGFInterval) * time.Second)

	for {
		select {
		case <-ctx.Done():
			return
		case <-statisticsTicker.C:
			log.CtxDebug(ctx, m.Statistics())
		case <-syncConsensusInfoTicker.C:
			m.syncConsensusInfo(ctx)
		case <-gcObjectTicker.C:
			m.pushGCObjectTask(ctx)
		case <-gcZombiePieceTicker.C:
			if !m.gcZombiePieceEnabled {
				continue
			}
			start := m.gcZombiePieceObjectID
			end := m.gcZombiePieceObjectID + m.gcZombiePieceObjectIDInterval
			currentMaxObjectID, err := m.baseApp.GfSpClient().GetLatestObjectID(ctx)
			if err != nil {
				log.CtxErrorw(ctx, "failed to get current max object id for gc zombie piece and try again later", "error", err)
				continue
			}
			if end+m.gcZombiePieceSafeObjectIDDistance > currentMaxObjectID {
				log.CtxErrorw(ctx, "current object id number less safe distance and try again later",
					"start_gc_object_id", start, "end_gc_object_id", end,
					"safe_object_id_distance", m.gcZombiePieceSafeObjectIDDistance, "current_max_object_id", currentMaxObjectID)
				// from 0 again later
				m.gcZombiePieceObjectID = 0
				continue
			}
			task := &gfsptask.GfSpGCZombiePieceTask{}
			task.InitGCZombiePieceTask(m.baseApp.TaskPriority(task), start, end, m.baseApp.TaskTimeout(task, 0))
			err = m.gcZombieQueue.Push(task)
			if err != nil {
				log.CtxErrorw(ctx, "failed to push gc zombie piece task", "error", err)
				continue
			}
			m.gcZombiePieceObjectID = end + 1
			log.CtxDebugw(ctx, "succeed to push gc zombie task to queue", "task_info", task.Info())
		case <-gcMetaTicker.C:
			if !m.gcMetaEnabled {
				continue
			}
			var err error
			task := &gfsptask.GfSpGCMetaTask{}
			task.InitGCMetaTask(m.baseApp.TaskPriority(task), m.baseApp.TaskTimeout(task, 0))
			err = m.gcMetaQueue.Push(task)
			if err != nil {
				log.CtxErrorw(ctx, "failed to push gc meta task", "error", err)
				continue
			}
			log.CtxDebugw(ctx, "succeed to push gc meta task to queue", "task_info", task.Info())
		case <-discontinueBucketTicker.C:
			if !m.discontinueBucketEnabled {
				continue
			}
			go m.discontinueBuckets(ctx)
			log.Infow("finished to discontinue buckets", "time", time.Now())
		case <-gcObjectStaleVersionPieceTicker.C:
			if m.gcStaleVersionObjectEnabled {
				m.gcObjectStaleVersionPiece(ctx)
			}
			m.gcOldVersionPiece(ctx)
		case <-gcExpiredOffChainAuthKeysTicker.C:
			if !m.gcExpiredOffChainAuthKeysEnabled {
				continue
			}
			go m.gcExpiredOffChainAuthKeys(ctx)
		case <-syncAvailableVGFTicker.C:
			go m.syncAvailableVGF(ctx)
		}
	}
}

// gcObjectStaleVersionPiece pushes the gc stale version object tasks of the shadow integrity metas that follow those
// of the call before. After the last shadow integrity meta it starts with the first one again.
func (m *ManageModular) gcObjectStaleVersionPiece(ctx context.Context) {
	shadowIntegrityMetas, err := m.baseApp.GfSpDB().ListShadowIntegrityMeta(m.gcStaleVersionObjectID, m.gcStaleVersionRedundancyIndex)
	if err != nil {
		log.CtxErrorw(ctx, "failed to query shadow integrity meta list", "error", err)
		return
	}
	if len(shadowIntegrityMetas) == 0 {
		m.gcStaleVersionObjectID, m.gcStaleVersionRedundancyIndex = 0, 0
		return
	}
	last := shadowIntegrityMetas[len(shadowIntegrityMetas)-1]
	m.gcStaleVersionObjectID, m.gcStaleVersionRedundancyIndex = last.ObjectID, last.RedundancyIndex
	for _, meta := range shadowIntegrityMetas {
		if err = m.pushGCStaleVersionObjectTask(meta); err != nil {
			log.CtxErrorw(ctx, "failed to push gc stale version object task task", "error", err)
			continue
		}
		log.CtxDebugw(ctx, "succeed to push gc stale version object task to queue", "object_id", meta.ObjectID)
	}
}

// gcOldVersionPiece pushes the gc stale version object tasks of the old versions that were replaced at least
// gcStaleVersionKeepTime ago and follow those of the call before, as many as the queue has room for. After the last
// old version it starts with the first one again.
func (m *ManageModular) gcOldVersionPiece(ctx context.Context) {
	room := m.gcStaleVersionObjectQueue.Cap() - m.gcStaleVersionObjectQueue.Len()
	if room <= 0 {
		return
	}
	replacedAt := time.Now().Unix() - int64(m.gcStaleVersionKeepTime)
	oldVersions, err := m.baseApp.GfSpDB().ListOldVersion(m.gcOldVersionID, replacedAt, room)
	if err != nil {
		log.CtxErrorw(ctx, "failed to query old version list", "error", err)
		return
	}
	if len(oldVersions) == 0 {
		m.gcOldVersionID = 0
		return
	}
	m.gcOldVersionID = oldVersions[len(oldVersions)-1].ID
	for _, oldVersion := range oldVersions {
		// the task takes the number of the pieces from the length of its piece checksum list
		err = m.pushGCStaleVersionObjectTask(&spdb.ShadowIntegrityMeta{
			ObjectID:          oldVersion.ObjectID,
			RedundancyIndex:   oldVersion.RedundancyIndex,
			PieceChecksumList: make([][]byte, oldVersion.PieceCount),
			Version:           oldVersion.Version,
		})
		log.CtxDebugw(ctx, "push gc stale version object task of old version to queue", "object_id", oldVersion.ObjectID,
			"version", oldVersion.Version, "error", err)
	}
}

func (m *ManageModular) gcExpiredOffChainAuthKeys(ctx context.Context) {
	log.CtxInfow(ctx, "gcExpiredOffChainAuthKeys starts to execute")
	err := m.baseApp.GfSpDB().ClearExpiredOffChainAuthKeys()
	if err != nil {
		log.CtxErrorw(ctx, "failed to gc ExpiredOffChainAuthKeys", "error", err)
		return
	}

	log.CtxInfow(ctx, "gcExpiredOffChainAuthKeys ends")
}

func (m *ManageModular) discontinueBuckets(ctx context.Context) {
	createAt := time.Now().AddDate(0, 0, -m.discontinueBucketKeepAliveDays)
	spID, err := m.getSPID()
	if err != nil {
		log.Errorw("failed to query sp id", "error", err)
		return
	}
	buckets, err := m.baseApp.GfSpClient().ListExpiredBucketsBySp(context.Background(),
		createAt.Unix(), spID, DiscontinueBucketLimit)
	if err != nil {
		log.Errorw("failed to query expired buckets", "error", err)
		return
	}

	for _, bucket := range buckets {
		time.Sleep(1 * time.Second)
		log.Infow("start to discontinue bucket", "bucket_name", bucket.BucketInfo.BucketName)
		discontinueBucket := &storagetypes.MsgDiscontinueBucket{
			BucketName: bucket.BucketInfo.BucketName,
			Reason:     DiscontinueBucketReason,
		}
		_, err = m.baseApp.GfSpClient().DiscontinueBucket(ctx, discontinueBucket)
		if err != nil {
			log.Errorw("failed to discontinue bucket on chain", "bucket_name",
				discontinueBucket.BucketName, "error", err)
			continue
		} else {
			log.Infow("succeed to discontinue bucket", "bucket_name",
				discontinueBucket.BucketName)
		}
	}
}

func (m *ManageModular) Stop(ctx context.Context) error {
	m.scope.Release()
	return nil
}

func (m *ManageModular) ReserveResource(ctx context.Context, state *rcmgr.ScopeStat) (rcmgr.ResourceScopeSpan, error) {
	span, err := m.scope.BeginSpan()
	if err != nil {
		log.CtxErrorw(ctx, "failed to begin span", "error", err)
		return nil, err
	}
	err = span.ReserveResources(state)
	if err != nil {
		log.CtxErrorw(ctx, "failed to reserve resource", "error", err)
		return nil, err
	}
	return span, nil
}

func (m *ManageModular) ReleaseResource(ctx context.Context, span rcmgr.ResourceScopeSpan) {
	span.Done()
}

// pushGCObjectTask hands out the gc of the deleted objects of the next block range. It saves the block that the range
// after it starts with, and the range as one that is not done.
func (m *ManageModular) pushGCObjectTask(ctx context.Context) {
	start := m.gcBlockHeight
	end := m.gcBlockHeight + m.gcObjectBlockInterval
	currentBlockHeight, err := m.baseApp.Consensus().CurrentHeight(ctx)
	if err != nil {
		log.CtxErrorw(ctx, "failed to get current block height for gc object and try again later", "error", err)
		return
	}
	if end+m.gcSafeBlockDistance > currentBlockHeight {
		log.CtxErrorw(ctx, "current block number less safe distance and try again later",
			"start_gc_block_height", start,
			"end_gc_block_height", end,
			"safe_distance", m.gcSafeBlockDistance,
			"current_block_height", currentBlockHeight)
		return
	}
	task := &gfsptask.GfSpGCObjectTask{}
	task.InitGCObjectTask(m.baseApp.TaskPriority(task), start, end, m.baseApp.TaskTimeout(task, 0))
	// the row comes first: once the task is in the queue, a run may end and remove it
	if err = m.baseApp.GfSpDB().InsertGCObjectProgress(&spdb.GCObjectMeta{
		TaskKey:          task.Key().String(),
		StartBlockHeight: start,
		EndBlockHeight:   end,
	}); err != nil {
		log.CtxErrorw(ctx, "failed to init the gc object task", "error", err)
		return
	}
	m.gcObjectQueueMux.Lock()
	err = m.gcObjectQueue.Push(task)
	m.gcObjectQueueMux.Unlock()
	if err != nil {
		deleteErr := m.baseApp.GfSpDB().DeleteGCObjectProgress(task.Key().String())
		log.CtxErrorw(ctx, "failed to push gc object task", "task_info", task.Info(), "error", err, "delete_error", deleteErr)
		return
	}
	metrics.GCBlockNumberGauge.WithLabelValues(ManagerGCBlockNumber).Set(float64(m.gcBlockHeight))
	m.gcBlockHeight = end + 1
	if err = m.baseApp.GfSpDB().SetGCObjectBlockHeight(m.gcBlockHeight); err != nil {
		log.CtxErrorw(ctx, "failed to save the gc object block height", "error", err)
	}
	log.CtxInfow(ctx, "generate a gc object task", "task_info", task.Info())
}

// loadGCObjectBlockHeight sets the block that the gc of deleted objects continues from after a start: the first block
// of the oldest block range that was handed out and is not done, or else the saved block after the last range that was
// handed out. The ranges that are not done are handed out again from there: their first block is saved, and then
// their rows are removed.
func (m *ManageModular) loadGCObjectBlockHeight() error {
	height, err := m.baseApp.GfSpDB().GetGCObjectBlockHeight()
	if err != nil {
		return err
	}
	notDone, err := m.baseApp.GfSpDB().GetGCMetasToGC(-1)
	if err != nil {
		return err
	}
	for _, meta := range notDone {
		height = min(height, meta.StartBlockHeight)
	}
	if len(notDone) > 0 {
		if err = m.baseApp.GfSpDB().SetGCObjectBlockHeight(height); err != nil {
			return err
		}
	}
	for _, meta := range notDone {
		if err = m.baseApp.GfSpDB().DeleteGCObjectProgress(meta.TaskKey); err != nil {
			return err
		}
	}
	m.gcBlockHeight = height
	log.Infow("continue the gc of deleted objects", "block_height", height, "not_done_ranges", len(notDone))
	return nil
}

func (m *ManageModular) LoadTaskFromDB() error {
	if err := m.loadGCObjectBlockHeight(); err != nil {
		log.Errorw("failed to load the gc object block height from sp db", "error", err)
		return err
	}
	if !m.enableLoadTask {
		log.Info("skip load tasks from db")
		return nil
	}

	var (
		err                          error
		replicateMetas               []*spdb.UploadObjectMeta
		generateReplicateTaskCounter int
		sealMetas                    []*spdb.UploadObjectMeta
		generateSealTaskCounter      int
	)

	assignShadowObjectInfo := func(objectInfo *storagetypes.ObjectInfo) error {
		shadowObject, err := m.baseApp.Consensus().QueryShadowObjectInfo(context.Background(), objectInfo.BucketName, objectInfo.ObjectName)
		if err != nil {
			return err
		}
		// the shadowObjectInfo will be injected into the objectInfo and passed to related Tasks.
		// e.g. UploadObjectTask, ReceivePieceTask, SealObjetTask
		objectInfo.PayloadSize = shadowObject.PayloadSize
		objectInfo.Version = shadowObject.Version
		objectInfo.Checksums = shadowObject.Checksums
		objectInfo.UpdatedAt = shadowObject.UpdatedAt
		return nil
	}

	log.Info("start to load task from sp db")

	replicateMetas, err = m.baseApp.GfSpDB().GetUploadMetasToReplicate(m.loadTaskLimitToReplicate, m.loadReplicateTimeout)
	if err != nil {
		log.Errorw("failed to load replicate task from sp db", "error", err)
		return err
	}
	for _, meta := range replicateMetas {
		objectInfo, queryErr := m.baseApp.Consensus().QueryObjectInfoByID(context.Background(), util.Uint64ToString(meta.ObjectID))
		if queryErr != nil {
			log.Errorw("failed to query object info and continue", "object_id", meta.ObjectID, "error", queryErr)
			continue
		}
		if objectInfo.GetIsUpdating() {
			err = assignShadowObjectInfo(objectInfo)
			if err != nil {
				return err
			}
		} else if objectInfo.GetObjectStatus() != storagetypes.OBJECT_STATUS_CREATED {
			log.Infow("object is not in create status and continue", "object_info", objectInfo)
			continue
		}
		if !isUploadOf(meta, objectInfo) {
			log.Infow("the upload is not of the latest update and continue", "object_info", objectInfo)
			continue
		}
		storageParams, queryErr := m.baseApp.Consensus().QueryStorageParamsByTimestamp(context.Background(), objectInfo.GetLatestUpdatedTime())
		if queryErr != nil {
			log.Errorw("failed to query storage param and continue", "object_id", meta.ObjectID, "error", queryErr)
			continue
		}
		replicateTask := &gfsptask.GfSpReplicatePieceTask{}
		replicateTask.InitReplicatePieceTask(objectInfo, storageParams, m.baseApp.TaskPriority(replicateTask),
			m.baseApp.TaskTimeout(replicateTask, objectInfo.GetPayloadSize()), m.baseApp.TaskMaxRetry(replicateTask), isDelegated(meta, objectInfo))

		// retrieve objects from the database that have not completed the replicate piece, reselect gvg, and then add them to the replicate queue
		bucketInfo, err := m.baseApp.GfSpClient().GetBucketByBucketName(context.Background(), objectInfo.BucketName, true)
		if err != nil || bucketInfo == nil {
			log.Errorw("failed to get bucket by bucket name", "bucket", bucketInfo, "error", err)
			return err
		}
		gvgMeta, err := m.pickGlobalVirtualGroup(context.Background(), bucketInfo.BucketInfo.GlobalVirtualGroupFamilyId, storageParams)
		log.Infow("pick global virtual group", "gvg_meta", gvgMeta, "error", err)
		if err != nil {
			return err
		}
		replicateTask.GlobalVirtualGroupId = gvgMeta.ID
		replicateTask.SecondaryEndpoints = gvgMeta.SecondarySPEndpoints
		if err = m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
			ObjectID:  meta.ObjectID,
			TaskState: types.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING,
		}); err != nil {
			log.Errorw("failed to update object task state", "task_info", replicateTask.Info(), "error", err)
		}

		pushErr := m.replicateQueue.Push(replicateTask)
		if pushErr != nil {
			log.Errorw("failed to push replicate piece task to queue", "object_info", objectInfo, "error", pushErr)
			continue
		}
		generateReplicateTaskCounter++
	}

	sealMetas, err = m.baseApp.GfSpDB().GetUploadMetasToSeal(m.loadTaskLimitToSeal, m.loadSealTimeout)
	if err != nil {
		log.Errorw("failed to load seal task from sp db", "error", err)
		return err
	}
	for _, meta := range sealMetas {
		objectInfo, queryErr := m.baseApp.Consensus().QueryObjectInfoByID(context.Background(), util.Uint64ToString(meta.ObjectID))
		if queryErr != nil {
			log.Errorw("failed to query object info and continue", "object_id", meta.ObjectID, "error", queryErr)
			continue
		}
		if objectInfo.GetIsUpdating() {
			err = assignShadowObjectInfo(objectInfo)
			if err != nil {
				return err
			}
		} else if objectInfo.GetObjectStatus() != storagetypes.OBJECT_STATUS_CREATED {
			log.Infow("object is not in create status and continue", "object_info", objectInfo)
			continue
		}
		if !isUploadOf(meta, objectInfo) {
			log.Infow("the upload is not of the latest update and continue", "object_info", objectInfo)
			continue
		}
		storageParams, queryErr := m.baseApp.Consensus().QueryStorageParamsByTimestamp(context.Background(), objectInfo.GetLatestUpdatedTime())
		if queryErr != nil {
			log.Errorw("failed to query storage param and continue", "object_id", meta.ObjectID, "error", queryErr)
			continue
		}
		sealTask := &gfsptask.GfSpSealObjectTask{}
		sealTask.InitSealObjectTask(meta.GlobalVirtualGroupID, objectInfo, storageParams, m.baseApp.TaskPriority(sealTask),
			meta.SecondaryEndpoints, meta.SecondarySignatures, m.baseApp.TaskTimeout(sealTask, 0), m.baseApp.TaskMaxRetry(sealTask), isDelegated(meta, objectInfo))
		pushErr := m.sealQueue.Push(sealTask)
		if pushErr != nil {
			log.Errorw("failed to push seal object task to queue", "object_info", objectInfo, "error", pushErr)
			continue
		}
		generateSealTaskCounter++
	}

	log.Infow("end to load task from sp db", "replicate_task_number", generateReplicateTaskCounter,
		"seal_task_number", generateSealTaskCounter)
	return nil
}

func (m *ManageModular) TaskUploading(ctx context.Context, task task.Task) bool {
	if m.uploadQueue.Has(task.Key()) {
		log.CtxDebugw(ctx, "uploading object repeated")
		return true
	}
	if m.replicateQueue.Has(task.Key()) {
		log.CtxDebugw(ctx, "replicating object repeated")
		return true
	}
	if m.sealQueue.Has(task.Key()) {
		log.CtxDebugw(ctx, "sealing object repeated")
		return true
	}
	if m.resumableUploadQueue.Has(task.Key()) {
		log.CtxDebugw(ctx, "resumable uploading object repeated")
		return true
	}
	return false
}

func (m *ManageModular) TaskRecovering(ctx context.Context, task task.Task) bool {
	if m.recoveryQueue.Has(task.Key()) {
		log.CtxDebugw(ctx, "recovery object repeated")
		return true
	}

	return false
}

// hasUploadRoom reports whether the accounts that count have fewer unfinished uploads than the limit. At the limit it
// first ends their uploads whose timeout is over. Below it such an upload goes on when its data does.
func (m *ManageModular) hasUploadRoom(limit int, counts func(account string) bool) bool {
	if m.unfinishedUploads(counts) < limit {
		return true
	}
	for _, uploads := range []taskqueue.TQueueOnStrategy{m.uploadQueue, m.resumableUploadQueue} {
		var expired []task.TKey
		uploads.ScanTask(func(t task.Task) {
			if t.Expired() && counts(uploadAccount(t)) {
				expired = append(expired, t.Key())
			}
		})
		for _, key := range expired {
			uploads.Has(key) // the queue retires the task
		}
	}
	return m.unfinishedUploads(counts) < limit
}

// unfinishedUploads returns the number of unfinished uploads of the accounts that count. An upload that moves counts once,
// also when a queue has its task.
func (m *ManageModular) unfinishedUploads(counts func(account string) bool) (number int) {
	for _, moving := range m.movingUploads {
		if counts(moving.account) {
			number++
		}
	}
	countQueued := func(t task.Task) {
		if _, moving := m.movingUploads[t.Key()]; !moving && counts(uploadAccount(t)) {
			number++
		}
	}
	for _, uploads := range []taskqueue.TQueueOnStrategy{m.uploadQueue, m.resumableUploadQueue} {
		uploads.ScanTask(countQueued)
	}
	for _, queue := range []taskqueue.TQueueOnStrategyWithLimit{m.replicateQueue, m.sealQueue} {
		queue.ScanTask(func(t task.Task) {
			if !t.Expired() {
				countQueued(t)
			}
		})
	}
	return number
}

// uploadAccount returns the account that the upload of an object counts for, the owner of the bucket.
func uploadAccount(t task.Task) string {
	return t.(task.ObjectTask).GetObjectInfo().GetOwner()
}

// movingUpload is an upload of the account while reports about its object take its task from one queue to the next.
type movingUpload struct {
	account string
	reports int
}

// moveUpload keeps the object of the task, and counts its upload as unfinished, until the returned func is called. The
// upload is between two queues in the meantime.
func (m *ManageModular) moveUpload(t task.Task) (moved func()) {
	m.uploadMux.Lock()
	defer m.uploadMux.Unlock()
	return m.keepObject(t)
}

// keepObject does what moveUpload does. The caller holds uploadMux.
func (m *ManageModular) keepObject(t task.Task) (moved func()) {
	key, account := t.Key(), uploadAccount(t)
	m.movingUploads[key] = movingUpload{account: account, reports: m.movingUploads[key].reports + 1}
	return func() {
		m.uploadMux.Lock()
		defer m.uploadMux.Unlock()
		if reports := m.movingUploads[key].reports; reports > 1 {
			m.movingUploads[key] = movingUpload{account: account, reports: reports - 1}
		} else {
			delete(m.movingUploads, key)
		}
	}
}

func (m *ManageModular) GCUploadObjectQueue(qTask task.Task) bool {
	task := qTask.(task.UploadObjectTask)
	if task.Expired() {
		go func() {
			if err := m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
				ObjectID:         task.GetObjectInfo().Id.Uint64(),
				TaskState:        types.TaskState_TASK_STATE_UPLOAD_OBJECT_ERROR,
				ErrorDescription: "expired",
			}); err != nil {
				log.Errorw("failed to update task state", "task_key", task.Key().String(), "error", err)
			}
		}()
		return true
	}
	return false
}

func (m *ManageModular) GCResumableUploadObjectQueue(qTask task.Task) bool {
	task := qTask.(task.ResumableUploadObjectTask)
	if task.Expired() {
		go func() {
			if err := m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
				ObjectID:         task.GetObjectInfo().Id.Uint64(),
				TaskState:        types.TaskState_TASK_STATE_UPLOAD_OBJECT_ERROR,
				ErrorDescription: "expired",
			}); err != nil {
				log.Errorw("failed to update task state", "task_key", task.Key().String(), "error", err)
			}
		}()
		return true
	}
	return false
}

func (m *ManageModular) GCReplicatePieceQueue(qTask task.Task) bool {
	task := qTask.(task.ReplicatePieceTask)
	if task.Expired() {
		go func() {
			if err := m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
				ObjectID:         task.GetObjectInfo().Id.Uint64(),
				TaskState:        types.TaskState_TASK_STATE_REPLICATE_OBJECT_ERROR,
				ErrorDescription: "expired",
			}); err != nil {
				log.Errorw("failed to update task state", "task_key", task.Key().String(), "error", err)
			}
		}()
		return true
	}
	return false
}

func (m *ManageModular) GCSealObjectQueue(qTask task.Task) bool {
	task := qTask.(task.SealObjectTask)
	if task.Expired() {
		go func() {
			if err := m.baseApp.GfSpDB().UpdateUploadProgress(&spdb.UploadObjectMeta{
				ObjectID:         task.GetObjectInfo().Id.Uint64(),
				TaskState:        types.TaskState_TASK_STATE_SEAL_OBJECT_ERROR,
				ErrorDescription: "expired",
			}); err != nil {
				log.Errorw("failed to update task state", "task_key", task.Key().String(), "error", err)
			}
		}()
		return true
	}
	return false
}

func (m *ManageModular) GCReceiveQueue(qTask task.Task) bool {
	return qTask.ExceedRetry()
}

// GCRecoverQueue retires a recovery task whose last run got no answer in time.
func (m *ManageModular) GCRecoverQueue(qTask task.Task) bool {
	task := qTask.(task.RecoveryPieceTask)

	GcConditionMet := task.Expired()
	if GcConditionMet {
		m.endFailedRecovery(task)
	}
	return GcConditionMet
}

// endFailedRecovery takes a recovery task that has no other run off the running ones and notes its object as failed.
func (m *ManageModular) endFailedRecovery(task task.RecoveryPieceTask) {
	m.recoverMtx.Lock()
	defer m.recoverMtx.Unlock()
	if !slices.Contains(m.recoveryFailedList, task.GetObjectInfo().ObjectName) {
		m.recoveryFailedList = append(m.recoveryFailedList, task.GetObjectInfo().ObjectName)
	}
	delete(m.recoveryTaskMap, task.Key().String())
}

func (m *ManageModular) GCMigrateGVGQueue(qTask task.Task) bool {
	task := qTask.(task.MigrateGVGTask)
	return task.GetFinished()
}

func (m *ManageModular) ResetGCObjectTask(qTask task.Task) bool {
	task := qTask.(task.GCObjectTask)
	if task.Expired() {
		log.Errorw("reset gc object task", "old_task_key", task.Key().String())
		task.SetRetry(0)
		log.Errorw("reset gc object task", "new_task_key", task.Key().String())
	}
	return false
}

func (m *ManageModular) FilterGCTask(qTask task.Task) bool {
	return qTask.GetRetry() == 0
}

func (m *ManageModular) ResetGCZombieTask(qTask task.Task) bool {
	task := qTask.(task.GCZombiePieceTask)
	if task.Expired() {
		log.Errorw("reset gc zombie task", "old_task_key", task.Key().String())
		task.SetRetry(0)
		log.Errorw("reset gc zombie task", "new_task_key", task.Key().String())
	}
	return false
}

func (m *ManageModular) ResetGCMetaTask(qTask task.Task) bool {
	task := qTask.(task.GCMetaTask)
	if task.Expired() {
		log.Errorw("reset gc meta task", "old_task_key", task.Key().String())
		task.SetRetry(0)
		log.Errorw("reset gc meta task", "new_task_key", task.Key().String())
	}
	return false
}

// GCBucketMigrationQueue retires a task that used up its retries, the scheduler pushes a new one when it is its turn.
func (m *ManageModular) GCBucketMigrationQueue(qTask task.Task) bool {
	if qTask.Expired() {
		log.Errorw("retire gc bucket migration task", "task_key", qTask.Key().String())
		return true
	}
	return false
}

func (m *ManageModular) ResetGCStaleVersionObjectQueue(qTask task.Task) bool {
	task := qTask.(task.GCStaleVersionObjectTask)
	if task.Expired() {
		log.Errorw("reset gc stale version object task", "old_task_key", task.Key().String())
		task.SetRetry(0)
		log.Errorw("reset gc stale version object task", "new_task_key", task.Key().String())
	}
	return false
}

func (m *ManageModular) GCCacheQueue(qTask task.Task) bool {
	return true
}

func (m *ManageModular) FilterUploadingTask(qTask task.Task) bool {
	if qTask.ExceedRetry() {
		return false
	}
	if qTask.ExceedTimeout() {
		return true
	}
	if qTask.GetRetry() == 0 {
		return true
	}
	return false
}

func (m *ManageModular) FilterGVGTask(qTask task.Task) bool {
	if qTask.GetRetry() == 0 {
		return true
	}
	if qTask.ExceedTimeout() {
		return true
	}
	return false
}

func (m *ManageModular) FilterReceiveTask(qTask task.Task) bool {
	if qTask.ExceedRetry() {
		return false
	}
	if qTask.ExceedTimeout() {
		return true
	}
	return false
}

func (m *ManageModular) syncConsensusInfo(ctx context.Context) {
	spList, err := m.baseApp.Consensus().ListSPs(ctx)
	if err != nil {
		log.CtxErrorw(ctx, "failed to list sps", "error", err)
		return
	}
	if err = m.baseApp.GfSpDB().UpdateAllSp(spList); err != nil {
		log.CtxErrorw(ctx, "failed to update all sp list", "error", err)
		return
	}
	for _, sp := range spList {
		if strings.EqualFold(m.baseApp.OperatorAddress(), sp.OperatorAddress) {
			if err = m.baseApp.GfSpDB().SetOwnSpInfo(sp); err != nil {
				log.Errorw("failed to set own sp info", "error", err)
				return
			}
		}
	}
}

func (m *ManageModular) RejectUnSealObject(ctx context.Context, object *storagetypes.ObjectInfo) error {
	rejectUnSealObjectMsg := &storagetypes.MsgRejectSealObject{
		BucketName: object.GetBucketName(),
		ObjectName: object.GetObjectName(),
	}

	var err error
	for i := 0; i < RejectUnSealObjectRetry; i++ {
		_, err = m.baseApp.GfSpClient().RejectUnSealObject(ctx, rejectUnSealObjectMsg)
		if err != nil {
			time.Sleep(RejectUnSealObjectTimeout * time.Second)
		} else {
			log.CtxDebugw(ctx, "succeed to reject unseal object")
			reject, err := m.baseApp.Consensus().ListenRejectUnSealObject(ctx, object.Id.Uint64(), DefaultListenRejectUnSealTimeoutHeight)
			if err != nil {
				log.CtxErrorw(ctx, "failed to reject unseal object", "error", err)
				continue
			}
			if !reject {
				log.CtxErrorw(ctx, "failed to reject unseal object")
				continue
			}
			return nil
		}
	}
	log.CtxErrorw(ctx, "failed to reject unseal object", "error", err)
	return err
}

func (m *ManageModular) Statistics() string {
	return fmt.Sprintf(
		"current inner status, upload[%d], resumableUpload[%d], replicate[%d], seal[%d], receive[%d], recovery[%d] gcObject[%d], gcZombie[%d], gcMeta[%d], gcStaleVersionObject[%d], download[%d], challenge[%d], migrateGVG[%d], gcBlockHeight[%d], gcSafeDistance[%d]",
		m.uploadQueue.Len(), m.resumableUploadQueue.Len(), m.replicateQueue.Len(), m.sealQueue.Len(),
		m.receiveQueue.Len(), m.recoveryQueue.Len(), m.gcObjectQueue.Len(), m.gcZombieQueue.Len(),
		m.gcMetaQueue.Len(), m.gcStaleVersionObjectQueue.Len(), m.downloadQueue.Len(), m.challengeQueue.Len(), m.migrateGVGQueue.Len(),
		m.gcBlockHeight, m.gcSafeBlockDistance)
}

// recoveryQueueRetry returns the task after a failed run, or nil if the recovery queue does not have it. The task leaves
// the queue after its last run and waits there for the next one otherwise.
func (m *ManageModular) recoveryQueueRetry(key task.TKey) task.Task {
	failed := m.recoveryQueue.MarkByKey(key, func(t task.Task) { t.SetUpdateTime(time.Now().Unix()) })
	if failed != nil && failed.ExceedRetry() {
		m.recoveryQueue.PopByKey(key)
	}
	return failed
}

// dropRecoveryTasks takes the tasks that recover pieces of the GVG for this SP as its successor out of the recovery queue.
// The report of a run that has not ended yet finds no task and is refused.
func (m *ManageModular) dropRecoveryTasks(gvgID uint32) {
	var dropped []task.TKey
	m.recoveryQueue.ScanTask(func(qTask task.Task) {
		if recovery := qTask.(task.RecoveryPieceTask); recovery.BySuccessorSP() && recovery.GetGVGID() == gvgID {
			dropped = append(dropped, recovery.Key())
		}
	})
	for _, key := range dropped {
		m.recoveryQueue.PopByKey(key)
	}
	m.recoverMtx.Lock()
	defer m.recoverMtx.Unlock()
	for _, key := range dropped {
		delete(m.recoveryTaskMap, key.String())
	}
}

func (m *ManageModular) migrateGVGQueuePush(task task.Task) error {
	m.migrateGVGQueueMux.Lock()
	defer m.migrateGVGQueueMux.Unlock()

	return m.migrateGVGQueue.Push(task)
}

func (m *ManageModular) migrateGVGQueuePopByKey(key task.TKey) {
	m.migrateGVGQueueMux.Lock()
	defer m.migrateGVGQueueMux.Unlock()
	m.migrateGVGQueue.PopByKey(key)
}

// migrateGVGQueuePopReported takes the task of a report out of the queue. Another task for the same gvg stays.
func (m *ManageModular) migrateGVGQueuePopReported(report task.MigrateGVGTask) {
	m.migrateGVGQueueMux.Lock()
	defer m.migrateGVGQueueMux.Unlock()
	reported := false
	m.migrateGVGQueue.ScanTask(func(queued task.Task) {
		reported = reported || queued.Key() == report.Key() && queued.GetCreateTime() == report.GetCreateTime()
	})
	if reported {
		m.migrateGVGQueue.PopByKey(report.Key())
	}
}

func (m *ManageModular) migrateGVGQueuePopByLimitAndPushAgain(task task.MigrateGVGTask, push bool) error {
	m.migrateGVGQueueMux.Lock()
	defer m.migrateGVGQueueMux.Unlock()

	var pushErr error

	m.migrateGVGQueue.PopByKey(task.Key())
	task.SetUpdateTime(time.Now().Unix())
	// When both conditions are met, the task should be pushed into the queue
	if !task.GetFinished() && push {
		if pushErr = m.migrateGVGQueue.Push(task); pushErr != nil {
			log.Errorw("failed to push gvg task queue", "task", task, "error", pushErr)
		}
		log.Debugw("succeed to push gvg task queue", "task", task, "queue", m.migrateGVGQueue, "push", push, "error", pushErr)
	}
	log.Debugw("succeed to pop gvg task queue", "task", task, "queue", m.migrateGVGQueue, "push", push, "error", pushErr)

	return pushErr
}

func (m *ManageModular) QueryTasksStats(_ context.Context) (uploadTasks int,
	replicateCount int,
	sealCount int,
	resumableUploadCount int,
	maxUploadCount int,
	migrateGVGCount int,
	recoveryProcessCount int,
	recoveryFailedList []string,
) {
	uploadTasks = m.uploadQueue.Len()
	replicateCount = m.replicateQueue.Len()
	sealCount = m.sealQueue.Len()
	resumableUploadCount = m.resumableUploadQueue.Len()
	maxUploadCount = m.maxUploadObjectNumber
	migrateGVGCount = m.migrateGVGQueue.Len()
	m.recoverMtx.RLock()
	defer m.recoverMtx.RUnlock()
	recoveryProcessCount = len(m.recoveryTaskMap)
	recoveryFailedList = slices.Clone(m.recoveryFailedList)
	return
}

func (m *ManageModular) QueryBucketMigrationProgress(_ context.Context, bucketID uint64) (*gfspserver.MigrateBucketProgressMeta, error) {
	var (
		progress      *spdb.MigrateBucketProgressMeta
		err           error
		migratedBytes uint64
	)

	if progress, err = m.baseApp.GfSpDB().QueryMigrateBucketProgress(bucketID); err != nil {
		return nil, err
	}

	if migratedBytes, err = m.bucketMigrateScheduler.getMigratedBytesSize(bucketID); err != nil {
		return nil, err
	}

	progressMeta := &gfspserver.MigrateBucketProgressMeta{
		BucketId:               progress.BucketID,
		SubscribedBlockHeight:  progress.SubscribedBlockHeight,
		MigrateState:           uint32(progress.MigrateState),
		TotalGvgNum:            progress.TotalGvgNum,
		MigratedFinishedGvgNum: progress.MigratedFinishedGvgNum,
		GcFinishedGvgNum:       progress.GcFinishedGvgNum,
		PreDeductedQuota:       progress.PreDeductedQuota,
		RecoupQuota:            progress.RecoupQuota,
		LastGcObjectId:         progress.LastGcObjectID,
		LastGcGvgId:            progress.LastGcGvgID,
		MigratedBytes:          migratedBytes,
	}
	return progressMeta, err
}

func (m *ManageModular) ResetRecoveryFailedList(_ context.Context) []string {
	m.recoverMtx.Lock()
	defer m.recoverMtx.Unlock()
	m.recoveryFailedList = nil
	return nil
}

// TriggerRecoverForSuccessorSP starts the recovery of the slot that this SP has reserved. One recovery runs at a time.
func (m *ManageModular) TriggerRecoverForSuccessorSP(ctx context.Context, vgfID, gvgID uint32, redundancyIndex int32) error {
	if vgfID != virtualgrouptypes.NoSpecifiedFamilyID && gvgID != virtualgrouptypes.NoSpecifiedGVGId {
		return errors.New("a recovery is for a family or for a gvg, not for both")
	}
	if !m.recoverStartMux.TryLock() {
		return errors.New("another recovery is being started, try again later")
	}
	defer m.recoverStartMux.Unlock()
	if !m.recoveriesResumed {
		return errors.New("the manager is starting, try again later")
	}
	if m.recovering() {
		return errors.New("a recovery is running, wait until it has ended")
	}
	if err := m.checkReservation(ctx, recoverySlot{vgfID: vgfID, gvgID: gvgID}, redundancyIndex); err != nil {
		return err
	}
	gvgStats, err := m.newRecoverGVGStats(vgfID, gvgID, redundancyIndex)
	if err != nil {
		return err
	}
	if len(gvgStats) == 0 {
		_, err = m.baseApp.GfSpClient().CompleteSwapIn(context.Background(), &virtualgrouptypes.MsgCompleteSwapIn{
			GlobalVirtualGroupFamilyId: vgfID,
			StorageProvider:            m.baseApp.OperatorAddress(),
		})
		return err
	}
	for _, g := range gvgStats {
		if err = m.releaseGVGRecovery(g.VirtualGroupID); err != nil {
			log.Errorw("failed to delete the previous recover gvg stats", "gvg_id", g.VirtualGroupID, "error", err)
			return err
		}
	}
	if err = m.baseApp.GfSpDB().SetRecoverGVGStats(gvgStats); err != nil {
		log.Errorw("failed to set recover gvg stats", "vgf_id", vgfID, "gvg_id", gvgID, "error", err)
		return err
	}
	m.startRecoverSchedulers(vgfID, gvgID, gvgStats)
	return nil
}

// recovering reports whether a scheduler of a recovery runs.
func (m *ManageModular) recovering() bool {
	return m.recoverProcessCount.Load() > 0 || m.verifyTerminationSignal.Load() > 0
}

// resumeRecoveries starts the schedulers of every slot that has recovery progress records in the DB. The objects of a
// GVG that was completed are verified again before the swap-in is completed.
func (m *ManageModular) resumeRecoveries() error {
	m.recoverStartMux.Lock()
	defer m.recoverStartMux.Unlock()
	all, err := m.baseApp.GfSpDB().ListRecoverGVGStats()
	if err != nil {
		return err
	}
	slots := make(map[recoverySlot][]*spdb.RecoverGVGStats)
	for _, g := range all {
		if g.Status == spdb.Completed {
			log.Infow("the objects of the gvg are verified again before the swap in is completed", "gvg_id", g.VirtualGroupID)
			g.Status = spdb.Processed
			if err = m.baseApp.GfSpDB().UpdateRecoverGVGStats(g); err != nil {
				return err
			}
		}
		slots[slotOf(g)] = append(slots[slotOf(g)], g)
	}
	for slot, gvgStats := range slots {
		log.Infow("resume the swap in recovery", "vgf_id", slot.vgfID, "gvg_id", slot.gvgID)
		m.startRecoverSchedulers(slot.vgfID, slot.gvgID, gvgStats)
	}
	m.recoveriesResumed = true
	return nil
}

// startRecoverSchedulers starts the recovery of a family or a GVG from its progress records: a recover and
// a verify scheduler for each GVG, and one failed object scheduler.
func (m *ManageModular) startRecoverSchedulers(vgfID, gvgID uint32, gvgStats []*spdb.RecoverGVGStats) {
	m.recoverProcessCount.Add(int64(len(gvgStats)) + 1)
	m.verifyTerminationSignal.Add(int64(len(gvgStats)))
	verified := new(atomic.Uint64)
	for _, g := range gvgStats {
		log.Infow("started recover and verify gvg schedulers", "gvg_id", g.VirtualGroupID)
		go NewRecoverGVGScheduler(m, g.VirtualGroupID, g.RedundancyIndex).Start()
		go NewVerifyGVGScheduler(m, g.VirtualGroupID, g.RedundancyIndex, verified).Start()
	}
	go NewRecoverFailedObjectScheduler(m, vgfID, gvgID, gvgStats[0].RedundancyIndex, verified).Start()
}

func (m *ManageModular) QueryRecoverProcess(ctx context.Context, vgfID, gvgID uint32) ([]*gfspserver.RecoverProcess, bool, error) {
	gvgIds := make([]uint32, 0)
	if vgfID != 0 {
		vgfInfo, err := m.baseApp.Consensus().QueryVirtualGroupFamily(ctx, vgfID)
		if err != nil {
			log.Errorw("failed to GetVirtualGroupFamily", "error", err)
			return nil, false, err
		}
		gvgIds = vgfInfo.GetGlobalVirtualGroupIds()
	} else {
		gvgIds = append(gvgIds, gvgID)
	}
	gvgStatsList, err := m.baseApp.GfSpDB().BatchGetRecoverGVGStats(gvgIds)
	if err != nil {
		log.Errorw("failed to BatchGetRecoverGVGStats", "error", err)
		return nil, false, err
	}
	// get record retry time > 5
	failedRecords, err := m.baseApp.GfSpDB().GetRecoverFailedObjectsByRetryTime(5)
	if err != nil {
		log.Errorw("failed to CountRecoverFailedObject", "error", err)
		return nil, false, err
	}
	failedObjects := make([]*gfspserver.FailedRecoverObject, 0, len(failedRecords))
	for _, r := range failedRecords {
		meta, _ := m.baseApp.GfSpDB().GetObjectIntegrity(r.ObjectID, r.RedundancyIndex)
		if meta == nil {
			failedObjects = append(failedObjects, &gfspserver.FailedRecoverObject{
				ObjectId:        r.ObjectID,
				VirtualGroupId:  r.VirtualGroupID,
				RedundancyIndex: r.RedundancyIndex,
				RetryTime:       int32(r.RetryTime),
			})
		}
	}

	res := make([]*gfspserver.RecoverProcess, 0, len(gvgStatsList))
	for _, gvgStats := range gvgStatsList {
		res = append(res, &gfspserver.RecoverProcess{
			VirtualGroupId:         gvgStats.VirtualGroupID,
			VirtualGroupFamilyId:   gvgStats.VirtualGroupFamilyID,
			RedundancyIndex:        gvgStats.RedundancyIndex,
			StartAfter:             gvgStats.StartAfter,
			Limit:                  gvgStats.Limit,
			Status:                 int32(gvgStats.Status),
			ObjectCount:            gvgStats.ObjectCount,
			FailedObjectTotalCount: uint64(len(failedObjects)),
			RecoverFailedObject:    failedObjects,
		})
	}
	return res, m.recovering(), nil
}

func (m *ManageModular) syncAvailableVGF(ctx context.Context) {
	var (
		err  error
		sp   *sptypes.StorageProvider
		spID uint32
	)

	// query meta
	if spID, err = m.getSPID(); err != nil {
		log.CtxErrorw(ctx, "failed to get self sp id", "error", err)
		return
	}
	if sp, err = m.baseApp.Consensus().QuerySPByID(context.Background(), spID); err != nil {
		log.CtxErrorw(ctx, "failed to list sps", "error", err)
		return
	}

	// only pick vgf when sp is STATUS_IN_SERVICE
	if sp.Status == sptypes.STATUS_IN_SERVICE {
		if _, err = m.PickVirtualGroupFamily(context.Background(), &task.NullTask{}); err != nil {
			log.CtxErrorw(ctx, "failed to pick vgf for migrate bucket", "error", err)
			return
		}
	}
}
