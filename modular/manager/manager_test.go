package manager

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	types0 "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	coremodule "github.com/mocachain/moca-storage-provider/core/module"
	corercmgr "github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	"github.com/mocachain/moca-storage-provider/modular/metadata/types"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"
)

var mockErr = errors.New("mock error")

func setup(t *testing.T) *ManageModular {
	t.Helper()
	manager := &ManageModular{
		movingUploads:                         make(map[task.TKey]movingUpload),
		baseApp:                               &gfspapp.GfSpBaseApp{},
		uploadQueue:                           &gfsptqueue.GfSpTQueue{},
		resumableUploadQueue:                  &gfsptqueue.GfSpTQueue{},
		replicateQueue:                        &gfsptqueue.GfSpTQueueWithLimit{},
		sealQueue:                             &gfsptqueue.GfSpTQueueWithLimit{},
		receiveQueue:                          &gfsptqueue.GfSpTQueueWithLimit{},
		gcObjectQueue:                         &gfsptqueue.GfSpTQueueWithLimit{},
		gcZombieQueue:                         &gfsptqueue.GfSpTQueueWithLimit{},
		gcMetaQueue:                           &gfsptqueue.GfSpTQueueWithLimit{},
		gcBucketMigrationQueue:                &gfsptqueue.GfSpTQueueWithLimit{},
		gcStaleVersionObjectQueue:             &gfsptqueue.GfSpTQueueWithLimit{},
		downloadQueue:                         &gfsptqueue.GfSpTQueue{},
		challengeQueue:                        &gfsptqueue.GfSpTQueue{},
		recoveryQueue:                         &gfsptqueue.GfSpTQueueWithLimit{},
		migrateGVGQueue:                       &gfsptqueue.GfSpTQueueWithLimit{},
		gcObjectTimeInterval:                  2,
		gcZombiePieceTimeInterval:             3,
		gcMetaTimeInterval:                    4,
		gcStaleVersionObjectTimeInterval:      2,
		syncConsensusInfoInterval:             5,
		syncAvailableVGFInterval:              5,
		statisticsOutputInterval:              6,
		discontinueBucketTimeInterval:         7,
		gcSafeBlockDistance:                   1,
		maxUploadObjectNumberPerAccount:       math.MaxInt,
		spID:                                  1,
		gcExpiredOffChainAuthKeysEnabled:      true,
		gcExpiredOffChainAuthKeysTimeInterval: 300,
	}

	return manager
}

func TestManagerModular_Name(t *testing.T) {
	e := setup(t)
	result := e.Name()
	assert.Equal(t, coremodule.ManageModularName, result)
}

func TestExecuteModular_StartSuccess(t *testing.T) {
	manage := setup(t)
	manage.statisticsOutputInterval = 1
	manage.gcObjectTimeInterval = 1
	manage.gcZombiePieceTimeInterval = 1
	manage.gcMetaTimeInterval = 1
	manage.syncConsensusInfoInterval = 1
	manage.discontinueBucketTimeInterval = 1
	manage.bucketMigrateScheduler = &BucketMigrateScheduler{}
	manage.spExitScheduler = &SPExitScheduler{}
	ctrl := gomock.NewController(t)
	m := corercmgr.NewMockResourceManager(ctrl)
	manage.baseApp.SetResourceManager(m)
	m1 := corercmgr.NewMockResourceScope(ctrl)
	m.EXPECT().OpenService(gomock.Any()).DoAndReturn(func(svc string) (corercmgr.ResourceScope, error) {
		return m1, nil
	}).Times(1)
	m2 := consensus.NewMockConsensus(ctrl)
	manage.baseApp.SetConsensus(m2)

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	m3.EXPECT().ListGlobalVirtualGroupsBySecondarySP(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func() ([]*virtualgrouptypes.GlobalVirtualGroup, error) {
		return []*virtualgrouptypes.GlobalVirtualGroup{}, nil
	}).AnyTimes()

	m2.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
		{Id: 1, Endpoint: "endpoint", Status: sptypes.STATUS_GRACEFUL_EXITING},
	}, nil).AnyTimes()
	m2.EXPECT().QuerySPByID(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{
		Id: 1, Endpoint: "endpoint", Status: sptypes.STATUS_IN_SERVICE,
	}, nil).AnyTimes()
	m2.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(100), nil).AnyTimes()

	m4 := spdb.NewMockSPDB(ctrl)
	manage.baseApp.SetGfSpDB(m4)
	m4.EXPECT().UpdateAllSp(gomock.Any()).Return(nil).AnyTimes()
	m4.EXPECT().SetOwnSpInfo(gomock.Any()).Return(nil).AnyTimes()
	m4.EXPECT().GetGCObjectBlockHeight().Return(uint64(0), nil)
	m4.EXPECT().GetGCMetasToGC(-1).Return(nil, nil)
	m4.EXPECT().ListRecoverGVGStats().Return(nil, nil)

	m5 := vgmgr.NewMockVirtualGroupManager(ctrl)
	manage.virtualGroupManager = m5
	m5.EXPECT().PickVirtualGroupFamily(gomock.Any()).Return(&vgmgr.VirtualGroupFamilyMeta{
		ID:          1,
		PrimarySPID: 1,
	}, nil).AnyTimes()

	err := manage.Start(t.Context())
	assert.Nil(t, err)
	ctrl.Finish()
}

func TestManageModular_StartFailure(t *testing.T) {
	manage := setup(t)
	manage.statisticsOutputInterval = 1
	ctrl := gomock.NewController(t)
	m := corercmgr.NewMockResourceManager(ctrl)
	manage.baseApp.SetResourceManager(m)
	m.EXPECT().OpenService(gomock.Any()).DoAndReturn(func(svc string) (corercmgr.ResourceScope, error) {
		return nil, mockErr
	}).AnyTimes()
	err := manage.Start(context.TODO())
	assert.Equal(t, mockErr, err)
	ctrl.Finish()
}

func TestManageModular_EventLoop(t *testing.T) {
	manage := setup(t)
	ctrl := gomock.NewController(t)

	m1 := consensus.NewMockConsensus(ctrl)
	manage.baseApp.SetConsensus(m1)
	m1.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
		{Id: 1, Endpoint: "endpoint", Status: sptypes.STATUS_IN_SERVICE},
	}, nil).AnyTimes()
	m1.EXPECT().QuerySPByID(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{
		Id: 1, Endpoint: "endpoint", Status: sptypes.STATUS_IN_SERVICE,
	}, nil).AnyTimes()
	m1.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(0), nil).AnyTimes()
	m2 := spdb.NewMockSPDB(ctrl)
	manage.baseApp.SetGfSpDB(m2)
	m2.EXPECT().UpdateAllSp(gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().SetOwnSpInfo(gomock.Any()).Return(nil).AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	m3.EXPECT().GetLatestObjectID(gomock.Any()).Return(uint64(0), nil).AnyTimes()
	m3.EXPECT().ListExpiredBucketsBySp(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return([]*types.Bucket{
			{
				BucketInfo: &types0.BucketInfo{},
			},
		}, nil).AnyTimes()
	m3.EXPECT().DiscontinueBucket(gomock.Any(), gomock.Any()).Return("", nil).AnyTimes()
	ctx, cancel := context.WithTimeout(context.TODO(), 10)
	manage.eventLoop(ctx)
	time.Sleep(10 * time.Second)
	cancel()
}

func TestManageModular_EventLoop1(t *testing.T) {
	manage := setup(t)
	manage.gcZombiePieceEnabled = true
	manage.gcMetaEnabled = true
	ctrl := gomock.NewController(t)

	m1 := consensus.NewMockConsensus(ctrl)
	manage.baseApp.SetConsensus(m1)
	m1.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
		{Id: 1, Endpoint: "endpoint"},
	}, nil).AnyTimes()
	m1.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(0), nil).AnyTimes()
	m2 := spdb.NewMockSPDB(ctrl)
	manage.baseApp.SetGfSpDB(m2)
	m2.EXPECT().UpdateAllSp(gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().SetOwnSpInfo(gomock.Any()).Return(nil).AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	m3.EXPECT().GetLatestObjectID(gomock.Any()).Return(uint64(0), nil).AnyTimes()
	m3.EXPECT().ListExpiredBucketsBySp(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return([]*types.Bucket{
			{
				BucketInfo: &types0.BucketInfo{},
			},
		}, nil).AnyTimes()
	m3.EXPECT().DiscontinueBucket(gomock.Any(), gomock.Any()).Return("", nil).AnyTimes()
	m1.EXPECT().QuerySPByID(gomock.Any(), gomock.Any()).Return(&sptypes.StorageProvider{
		Id: 1, Endpoint: "endpoint", Status: sptypes.STATUS_IN_SERVICE,
	}, nil).AnyTimes()
	ctx, cancel := context.WithTimeout(context.TODO(), 10)
	manage.eventLoop(ctx)
	time.Sleep(10 * time.Second)
	cancel()
}

func TestManageModular_EventLoopErr1(t *testing.T) {
	manage := setup(t)
	ctrl := gomock.NewController(t)
	manage.gcObjectTimeInterval = 1
	m1 := consensus.NewMockConsensus(ctrl)
	manage.baseApp.SetConsensus(m1)
	m1.EXPECT().ListSPs(gomock.Any()).Return([]*sptypes.StorageProvider{
		{Id: 1, Endpoint: "endpoint"},
	}, nil).AnyTimes()
	m1.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(0), mockErr).AnyTimes()
	m2 := spdb.NewMockSPDB(ctrl)
	manage.baseApp.SetGfSpDB(m2)
	m2.EXPECT().UpdateAllSp(gomock.Any()).Return(nil).AnyTimes()
	m2.EXPECT().SetOwnSpInfo(gomock.Any()).Return(nil).AnyTimes()

	ctx, cancel := context.WithTimeout(context.TODO(), 10)
	manage.eventLoop(ctx)
	time.Sleep(10 * time.Second)
	cancel()
}

func TestManageModular_LoadTaskFromDB(t *testing.T) {
	manage := setup(t)
	ctrl := gomock.NewController(t)
	manage.enableLoadTask = true

	m1 := spdb.NewMockSPDB(ctrl)
	manage.baseApp.SetGfSpDB(m1)
	m1.EXPECT().GetUploadMetasToReplicate(gomock.Any(), gomock.Any()).Return([]*spdb.UploadObjectMeta{
		{
			ObjectID:             1,
			GlobalVirtualGroupID: 1,
			SecondaryEndpoints:   []string{"endpoint"},
		},
		{
			ObjectID:           2,
			SecondaryEndpoints: []string{"endpoint"},
		},
		{
			ObjectID:        3, // the upload of an update that has ended
			ObjectUpdatedAt: 7,
		},
		{ObjectID: 4, IsAgentUpload: true},
		{ObjectID: 5, IsAgentUpload: true},
		{ObjectID: 6, CreateTimeStampSecond: 50},
		{ObjectID: 7, CreateTimeStampSecond: 49},
	}, nil).AnyTimes()

	m3 := gfspclient.NewMockGfSpClientAPI(ctrl)
	manage.baseApp.SetGfSpClient(m3)
	m3.EXPECT().GetBucketByBucketName(gomock.Any(), gomock.Any(), gomock.Any()).Return(
		&types.Bucket{BucketInfo: &types0.BucketInfo{
			GlobalVirtualGroupFamilyId: 1,
		}}, nil).AnyTimes()

	for _, objectID := range []uint64{1, 2, 4, 5, 6} {
		m1.EXPECT().UpdateUploadProgress(&spdb.UploadObjectMeta{
			ObjectID: objectID, TaskState: storetypes.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING,
		}).Return(nil)
	}

	vgm := vgmgr.NewMockVirtualGroupManager(ctrl)
	manage.virtualGroupManager = vgm
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{
		ID:                   1,
		SecondarySPEndpoints: []string{"endpoint"},
	}, nil).AnyTimes()

	m2 := consensus.NewMockConsensus(ctrl)
	manage.baseApp.SetConsensus(m2)
	m2.EXPECT().QueryObjectInfoByID(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id string) (*types0.ObjectInfo, error) {
		object := &types0.ObjectInfo{Id: sdkmath.NewUintFromString(id), ObjectStatus: types0.OBJECT_STATUS_CREATED}
		switch id {
		case "5":
			object.Checksums = [][]byte{[]byte("c0")}
		case "6", "7":
			object.ObjectStatus, object.IsUpdating = types0.OBJECT_STATUS_SEALED, true
		}
		return object, nil
	}).AnyTimes()
	m2.EXPECT().QueryShadowObjectInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(&types0.ShadowObjectInfo{Version: 1, UpdatedAt: 50}, nil).AnyTimes()
	m2.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&types0.Params{}, nil).AnyTimes()

	m1.EXPECT().GetUploadMetasToSeal(gomock.Any(), gomock.Any()).Return([]*spdb.UploadObjectMeta{
		{
			ObjectID:             1,
			GlobalVirtualGroupID: 1,
			SecondaryEndpoints:   []string{"endpoint"},
		},
		{
			ObjectID:        3,
			ObjectUpdatedAt: 7,
		},
		{ObjectID: 4, IsAgentUpload: true},
		{ObjectID: 5, IsAgentUpload: true},
		{ObjectID: 6, CreateTimeStampSecond: 50},
		{ObjectID: 7, CreateTimeStampSecond: 49},
	}, nil).AnyTimes()
	replicated, sealed := map[uint64]bool{}, map[uint64]bool{} // the objects with a task, and whether it is a delegated one
	queue := func(tasks map[uint64]bool) *taskqueue.MockTQueueOnStrategyWithLimit {
		queue := taskqueue.NewMockTQueueOnStrategyWithLimit(ctrl)
		queue.EXPECT().Push(gomock.Any()).DoAndReturn(func(pushed task.Task) error {
			object := pushed.(interface {
				GetObjectInfo() *types0.ObjectInfo
				GetIsAgentUpload() bool
			})
			tasks[object.GetObjectInfo().Id.Uint64()] = object.GetIsAgentUpload()
			return nil
		}).AnyTimes()
		return queue
	}
	manage.replicateQueue, manage.sealQueue = queue(replicated), queue(sealed)

	m1.EXPECT().GetGCObjectBlockHeight().Return(uint64(0), nil)
	m1.EXPECT().GetGCMetasToGC(-1).Return(nil, nil)
	err := manage.LoadTaskFromDB()
	assert.Equal(t, nil, err)
	assert.Equal(t, map[uint64]bool{1: false, 2: false, 4: true, 5: false, 6: false}, replicated)
	assert.Equal(t, map[uint64]bool{1: false, 4: true, 5: false, 6: false}, sealed)
}

// After a start the gc of deleted objects continues from the first block of the oldest block range that was handed
// out and is not done, or else from the saved block. It does so whether the other tasks are loaded from the db or not.
func TestManageModular_LoadTaskFromDBContinuesGCObject(t *testing.T) {
	cases := []struct {
		name    string
		saved   uint64
		notDone []*spdb.GCObjectMeta
		want    uint64
	}{
		{name: "nothing saved, as at the first start with this version", want: 0},
		{
			name:    "nothing saved, block ranges that are not done",
			notDone: []*spdb.GCObjectMeta{{TaskKey: "a", StartBlockHeight: 2002, EndBlockHeight: 3002}},
			want:    0,
		},
		{name: "every block range that was handed out is done", saved: 5005, want: 5005},
		{
			name:  "two block ranges are not done",
			saved: 5005,
			notDone: []*spdb.GCObjectMeta{
				{TaskKey: "b", StartBlockHeight: 4004, EndBlockHeight: 5004},
				{TaskKey: "a", StartBlockHeight: 3003, EndBlockHeight: 4003, CurrentBlockHeight: 3500},
			},
			want: 3003,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			manage := setup(t)
			db := spdb.NewMockSPDB(gomock.NewController(t))
			manage.baseApp.SetGfSpDB(db)
			db.EXPECT().GetGCObjectBlockHeight().Return(c.saved, nil)
			db.EXPECT().GetGCMetasToGC(-1).Return(c.notDone, nil)
			if len(c.notDone) > 0 {
				saved := db.EXPECT().SetGCObjectBlockHeight(c.want).Return(nil)
				for _, meta := range c.notDone {
					db.EXPECT().DeleteGCObjectProgress(meta.TaskKey).Return(nil).After(saved)
				}
			}
			manage.gcBlockHeight = 77

			assert.NoError(t, manage.LoadTaskFromDB())
			assert.Equal(t, c.want, manage.gcBlockHeight)
		})
	}
}

// The rows of the block ranges that are not done are the only record of them until their first block is saved. If
// it cannot be saved, the rows stay and the start fails.
func TestManageModular_LoadTaskFromDBKeepsGCObjectRowsIfTheBlockIsNotSaved(t *testing.T) {
	manage := setup(t)
	db := spdb.NewMockSPDB(gomock.NewController(t))
	manage.baseApp.SetGfSpDB(db)
	db.EXPECT().GetGCObjectBlockHeight().Return(uint64(5005), nil)
	db.EXPECT().GetGCMetasToGC(-1).Return([]*spdb.GCObjectMeta{{TaskKey: "a", StartBlockHeight: 3003, EndBlockHeight: 4003}}, nil)
	db.EXPECT().SetGCObjectBlockHeight(uint64(3003)).Return(mockErr)
	manage.gcBlockHeight = 77

	assert.Equal(t, mockErr, manage.LoadTaskFromDB())
	assert.Equal(t, uint64(77), manage.gcBlockHeight)
}

// A block range is handed out together with its row of ranges that are not done, and then the block after it is saved.
func TestManageModular_pushGCObjectTask(t *testing.T) {
	cases := []struct {
		name          string
		currentHeight uint64
		insertErr     error
		queued        int // tasks in the queue, which has room for four
		wantHeight    uint64
		wantTasks     int
	}{
		{name: "hands out the next block range", currentHeight: 10000, wantHeight: 4004, wantTasks: 1},
		{name: "waits for the safe distance to the current block", currentHeight: 5002, wantHeight: 3003},
		{name: "keeps the block range if it cannot be saved as not done", currentHeight: 10000, insertErr: mockErr, wantHeight: 3003},
		{name: "keeps the block range if the queue is full", currentHeight: 10000, queued: 4, wantHeight: 3003, wantTasks: 4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			manage := setup(t)
			manage.gcObjectQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 4)
			manage.gcBlockHeight, manage.gcObjectBlockInterval, manage.gcSafeBlockDistance = 3003, 1000, 1000
			ctrl := gomock.NewController(t)
			chain := consensus.NewMockConsensus(ctrl)
			chain.EXPECT().CurrentHeight(gomock.Any()).Return(c.currentHeight, nil)
			manage.baseApp.SetConsensus(chain)
			db := spdb.NewMockSPDB(ctrl)
			manage.baseApp.SetGfSpDB(db)
			for i := range c.queued {
				queued := &gfsptask.GfSpGCObjectTask{}
				queued.InitGCObjectTask(0, uint64(i), uint64(i), 60)
				require.NoError(t, manage.gcObjectQueue.Push(queued))
			}
			var inserted string
			if c.wantTasks > 0 || c.insertErr != nil {
				db.EXPECT().InsertGCObjectProgress(gomock.Any()).DoAndReturn(func(meta *spdb.GCObjectMeta) error {
					assert.Equal(t, [2]uint64{3003, 4003}, [2]uint64{meta.StartBlockHeight, meta.EndBlockHeight})
					assert.Equal(t, c.queued, manage.gcObjectQueue.Len())
					inserted = meta.TaskKey
					return c.insertErr
				})
			}
			if c.wantHeight == 4004 {
				db.EXPECT().SetGCObjectBlockHeight(uint64(4004)).Return(nil)
			}
			if c.queued == 4 {
				db.EXPECT().DeleteGCObjectProgress(gomock.Any()).DoAndReturn(func(key string) error {
					assert.Equal(t, inserted, key)
					return nil
				})
			}

			manage.pushGCObjectTask(context.Background())

			assert.Equal(t, c.wantHeight, manage.gcBlockHeight)
			assert.Equal(t, c.wantTasks, manage.gcObjectQueue.Len())
		})
	}
}

func TestManageModular_QueryRecoverProcessVGF(t *testing.T) {
	manage := setup(t)
	ctrl := gomock.NewController(t)

	m1 := consensus.NewMockConsensus(ctrl)
	manage.baseApp.SetConsensus(m1)
	m1.EXPECT().QueryVirtualGroupFamily(gomock.Any(), gomock.Any()).Return(&virtualgrouptypes.GlobalVirtualGroupFamily{
		GlobalVirtualGroupIds: []uint32{1, 2, 3},
	}, nil).AnyTimes()

	m2 := spdb.NewMockSPDB(ctrl)
	manage.baseApp.SetGfSpDB(m2)
	m2.EXPECT().BatchGetRecoverGVGStats(gomock.Any()).Return([]*spdb.RecoverGVGStats{
		{
			VirtualGroupID:       1,
			VirtualGroupFamilyID: 1,
			RedundancyIndex:      0,
			StartAfter:           0,
			NextStartAfter:       10,
			Limit:                10,
			Status:               spdb.Processing,
		},
		{
			VirtualGroupID:       2,
			VirtualGroupFamilyID: 1,
			RedundancyIndex:      1,
			StartAfter:           0,
			NextStartAfter:       10,
			Limit:                10,
			Status:               spdb.Processing,
		},
		{
			VirtualGroupID:       3,
			VirtualGroupFamilyID: 1,
			RedundancyIndex:      2,
			StartAfter:           0,
			NextStartAfter:       10,
			Limit:                10,
			Status:               spdb.Processing,
		},
	}, nil).AnyTimes()
	m2.EXPECT().GetRecoverFailedObjectsByRetryTime(gomock.Any()).Return([]*spdb.RecoverFailedObject{}, nil).AnyTimes()

	_, _, err := manage.QueryRecoverProcess(context.TODO(), 1, 0)
	assert.Equal(t, nil, err)
}

func TestManageModular_QueryRecoverProcessGVG(t *testing.T) {
	manage := setup(t)
	ctrl := gomock.NewController(t)

	m2 := spdb.NewMockSPDB(ctrl)
	manage.baseApp.SetGfSpDB(m2)
	m2.EXPECT().BatchGetRecoverGVGStats(gomock.Any()).Return([]*spdb.RecoverGVGStats{
		{
			VirtualGroupID:       1,
			VirtualGroupFamilyID: 1,
			RedundancyIndex:      0,
			StartAfter:           0,
			NextStartAfter:       10,
			Limit:                10,
			Status:               spdb.Processing,
		},
	}, nil).AnyTimes()
	m2.EXPECT().GetRecoverFailedObjectsByRetryTime(gomock.Any()).Return([]*spdb.RecoverFailedObject{}, nil).AnyTimes()

	_, _, err := manage.QueryRecoverProcess(context.TODO(), 0, 1)
	assert.Equal(t, nil, err)
}

func TestManageModular_DelayStartMigrateScheduler(t *testing.T) {
	manage := setup(t)
	manage.bucketMigrateScheduler = nil
	manage.spExitScheduler = nil

	origDelay := migrateSchedulerStartDelay
	origNewBucket := newBucketMigrateSchedulerFn
	origNewSPExit := newSPExitSchedulerFn
	t.Cleanup(func() {
		migrateSchedulerStartDelay = origDelay
		newBucketMigrateSchedulerFn = origNewBucket
		newSPExitSchedulerFn = origNewSPExit
	})

	migrateSchedulerStartDelay = 0
	bucketCalled := 0
	spExitCalled := 0
	newBucketMigrateSchedulerFn = func(manager *ManageModular) (*BucketMigrateScheduler, error) {
		bucketCalled++
		return &BucketMigrateScheduler{manager: manager}, nil
	}
	newSPExitSchedulerFn = func(manager *ManageModular) (*SPExitScheduler, error) {
		spExitCalled++
		return &SPExitScheduler{manager: manager}, nil
	}

	manage.delayStartMigrateScheduler()

	assert.NotNil(t, manage.bucketMigrateScheduler)
	assert.NotNil(t, manage.spExitScheduler)
	assert.Equal(t, 1, bucketCalled)
	assert.Equal(t, 1, spExitCalled)
}

func TestManageModular_QuerySpExitAfterDelayedSchedulerStartup(t *testing.T) {
	manage := setup(t)
	manage.bucketMigrateScheduler = nil
	manage.spExitScheduler = nil

	_, err := manage.QuerySpExit(context.TODO())
	assert.EqualError(t, err, "spExitScheduler not exit")

	origDelay := migrateSchedulerStartDelay
	origNewBucket := newBucketMigrateSchedulerFn
	origNewSPExit := newSPExitSchedulerFn
	t.Cleanup(func() {
		migrateSchedulerStartDelay = origDelay
		newBucketMigrateSchedulerFn = origNewBucket
		newSPExitSchedulerFn = origNewSPExit
	})

	migrateSchedulerStartDelay = 0
	newBucketMigrateSchedulerFn = func(manager *ManageModular) (*BucketMigrateScheduler, error) {
		return &BucketMigrateScheduler{manager: manager}, nil
	}
	newSPExitSchedulerFn = func(manager *ManageModular) (*SPExitScheduler, error) {
		return &SPExitScheduler{
			manager: manager,
			selfSP:  &sptypes.StorageProvider{Id: 1},
			taskRunner: &DestSPTaskRunner{
				manager:        manager,
				keyIndexMap:    make(map[string]int),
				gvgUnits:       make([]*SPExitGVGExecuteUnit, 0),
				swapOutUnitMap: make(map[string]*SwapOutUnit),
			},
		}, nil
	}

	manage.delayStartMigrateScheduler()

	res, err := manage.QuerySpExit(context.TODO())
	assert.NoError(t, err)
	assert.NotNil(t, res)
	assert.Equal(t, uint32(1), res.GetSelfSpId())
	assert.Empty(t, res.GetSwapOutSrc())
	assert.Empty(t, res.GetSwapOutDest())
}

func TestManageModular_QueryBucketMigrationProgress(t *testing.T) {
	manage := setup(t)
	ctrl := gomock.NewController(t)
	manage.bucketMigrateScheduler = &BucketMigrateScheduler{
		manager: manage,
	}

	m1 := spdb.NewMockSPDB(ctrl)
	manage.baseApp.SetGfSpDB(m1)
	m1.EXPECT().QueryMigrateBucketProgress(gomock.Any()).Return(&spdb.MigrateBucketProgressMeta{
		BucketID: 1,
	}, nil).AnyTimes()
	m1.EXPECT().ListMigrateGVGUnitsByBucketID(gomock.Any()).Return([]*spdb.MigrateGVGUnitMeta{
		{
			MigratedBytesSize: 100,
		},
	}, nil).AnyTimes()

	_, err := manage.QueryBucketMigrationProgress(context.TODO(), 1)
	assert.Equal(t, nil, err)
}

func TestManageModular_QueryTasksStats(t *testing.T) {
	manage := setup(t)
	// ctrl := gomock.NewController(t)

	uploadTasks, replicateCount, sealCount, resumableUploadCount, maxUploadCount, migrateGVGCount, recoveryProcessCount, _ := manage.QueryTasksStats(context.TODO())
	assert.Equal(t, 0, uploadTasks)
	assert.Equal(t, 0, replicateCount)
	assert.Equal(t, 0, sealCount)
	assert.Equal(t, 0, resumableUploadCount)
	assert.Equal(t, 0, maxUploadCount)
	assert.Equal(t, 0, migrateGVGCount)
	assert.Equal(t, 0, recoveryProcessCount)
}

func TestManageModular_RejectUnSealObject(t *testing.T) {
	manage := setup(t)
	ctrl := gomock.NewController(t)

	m1 := gfspclient.NewMockGfSpClientAPI(ctrl)
	manage.baseApp.SetGfSpClient(m1)
	m1.EXPECT().RejectUnSealObject(gomock.Any(), gomock.Any()).Return("", nil).AnyTimes()

	m2 := consensus.NewMockConsensus(ctrl)
	manage.baseApp.SetConsensus(m2)
	m2.EXPECT().ListenRejectUnSealObject(gomock.Any(), gomock.Any(), gomock.Any()).Return(true, nil).AnyTimes()

	err := manage.RejectUnSealObject(context.TODO(), &types0.ObjectInfo{
		BucketName: "test",
		ObjectName: "test",
		Id:         sdkmath.NewUint(1),
	})

	assert.Equal(t, nil, err)
}

// The gc of stale versions lists a few shadow integrity metas at a time. Those that stay in the table do not keep it
// from the ones after them: each call goes on after the last one of the call before, and starts again after the end.
func TestManageModular_gcObjectStaleVersionPieceGoesThroughAll(t *testing.T) {
	manage := setup(t)
	manage.gcStaleVersionObjectQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 100)
	db := spdb.NewMockSPDB(gomock.NewController(t))
	manage.baseApp.SetGfSpDB(db)
	metas := func(objectIDs ...uint64) []*spdb.ShadowIntegrityMeta {
		var list []*spdb.ShadowIntegrityMeta
		for _, objectID := range objectIDs {
			list = append(list, &spdb.ShadowIntegrityMeta{ObjectID: objectID, RedundancyIndex: 2, Version: 1})
		}
		return list
	}
	gomock.InOrder(
		db.EXPECT().ListShadowIntegrityMeta(uint64(0), int32(0)).Return(metas(1, 2, 3, 4, 5), nil),
		db.EXPECT().ListShadowIntegrityMeta(uint64(5), int32(2)).Return(metas(9), nil),
		db.EXPECT().ListShadowIntegrityMeta(uint64(9), int32(2)).Return(nil, nil),
		db.EXPECT().ListShadowIntegrityMeta(uint64(0), int32(0)).Return(nil, nil),
	)

	var pushed []uint64
	for i := 0; i < 4; i++ {
		manage.gcObjectStaleVersionPiece(context.Background())
		pushed = append(pushed, uint64(manage.gcStaleVersionObjectQueue.Len()))
	}

	assert.Equal(t, []uint64{5, 6, 6, 6}, pushed)
}

// The manager pushes the gc stale version object tasks of the old versions whose keep time is over, as many as the
// queue has room for. Each call goes on after the last old version of the call before, and starts again after the
// end.
func TestManageModular_gcOldVersionPiece(t *testing.T) {
	manage := setup(t)
	manage.gcStaleVersionObjectQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 3)
	manage.gcStaleVersionKeepTime = 3600
	db := spdb.NewMockSPDB(gomock.NewController(t))
	manage.baseApp.SetGfSpDB(db)
	keepTimeAgo := gomock.Cond(func(replacedAt int64) bool {
		ago := time.Now().Unix() - replacedAt
		return ago >= 3600 && ago <= 3610
	})
	gomock.InOrder(
		db.EXPECT().ListOldVersion(uint64(0), keepTimeAgo, 3).Return([]*spdb.OldVersion{
			{ID: 4, ObjectID: 1, RedundancyIndex: -1, Version: 0, PieceCount: 2},
			{ID: 6, ObjectID: 1, RedundancyIndex: 2, Version: 1, PieceCount: 3},
		}, nil),
		db.EXPECT().ListOldVersion(uint64(6), keepTimeAgo, 1).Return(nil, nil),
		db.EXPECT().ListOldVersion(uint64(0), keepTimeAgo, 1).Return([]*spdb.OldVersion{
			{ID: 9, ObjectID: 5, RedundancyIndex: -1, Version: 7, PieceCount: 1},
		}, nil),
	)

	// the last call finds the queue full and lists nothing
	for i := 0; i < 4; i++ {
		manage.gcOldVersionPiece(context.Background())
	}

	var pushed []string
	manage.gcStaleVersionObjectQueue.ScanTask(func(queued task.Task) {
		gcTask := queued.(task.GCStaleVersionObjectTask)
		pushed = append(pushed, fmt.Sprintf("object %d index %d version %d pieces %d", gcTask.GetObjectId(),
			gcTask.GetRedundancyIndex(), gcTask.GetVersion(), len(gcTask.GetPieceChecksumList())))
	})
	assert.ElementsMatch(t, []string{
		"object 1 index -1 version 0 pieces 2",
		"object 1 index 2 version 1 pieces 3",
		"object 5 index -1 version 7 pieces 1",
	}, pushed)
}

// The old versions are deleted whether the gc of stale versions is enabled or not. Only the list of the shadow
// integrity metas depends on it.
func TestManageModular_EventLoopListsOldVersionsWithGCStaleVersionDisabled(t *testing.T) {
	manage := setup(t)
	manage.gcStaleVersionObjectEnabled = false
	manage.gcStaleVersionObjectTimeInterval = 1
	manage.gcStaleVersionObjectQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 3)
	ctrl := gomock.NewController(t)
	chain := consensus.NewMockConsensus(ctrl)
	manage.baseApp.SetConsensus(chain)
	chain.EXPECT().ListSPs(gomock.Any()).Return(nil, mockErr).AnyTimes()
	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(0), nil).AnyTimes()
	db := spdb.NewMockSPDB(ctrl)
	manage.baseApp.SetGfSpDB(db)
	db.EXPECT().ListOldVersion(uint64(0), gomock.Any(), 3).Return(nil, nil).MinTimes(1)

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	manage.eventLoop(ctx)
}
