package manager

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	types2 "github.com/mocachain/moca/v2/x/sp/types"
	types0 "github.com/mocachain/moca/v2/x/storage/types"
	types1 "github.com/mocachain/moca/v2/x/virtualgroup/types"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
)

func TestManageModular_HandleDownloadObjectTask_ReturnsPushError(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	m.downloadQueue = queue
	pushErr := errors.New("queue unavailable")
	queue.EXPECT().Push(gomock.Any()).Return(pushErr).Times(1)

	err := m.HandleDownloadObjectTask(context.TODO(), &gfsptask.GfSpDownloadObjectTask{})

	assert.ErrorIs(t, err, pushErr)
}

func TestManageModular_HandleChallengePieceTask_ReturnsPushError(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	queue := taskqueue.NewMockTQueueOnStrategy(ctrl)
	m.challengeQueue = queue
	pushErr := errors.New("queue unavailable")
	queue.EXPECT().Push(gomock.Any()).Return(pushErr).Times(1)

	err := m.HandleChallengePieceTask(context.TODO(), &gfsptask.GfSpChallengePieceTask{})

	assert.ErrorIs(t, err, pushErr)
}

func TestManageModular_HandleCreateUploadObjectTask(t *testing.T) {
	m := setup(t)
	m.maxUploadObjectNumber = 1
	m.uploadQueue = gfsptqueue.NewGfSpTQueue("test_upload", 2)
	ctrl := gomock.NewController(t)

	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().InsertUploadProgress(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	uot := &gfsptask.GfSpUploadObjectTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
		},
	}
	err := m.HandleCreateUploadObjectTask(context.TODO(), uot)
	assert.Equal(t, nil, err)
}

func TestManageModular_HandleCreateUploadObjectTask1(t *testing.T) {
	m := setup(t)
	err := m.HandleCreateUploadObjectTask(context.TODO(), nil)
	assert.Equal(t, ErrDanglingTask, err)
}

func TestManageModular_HandleCreateUploadObjectTask2(t *testing.T) {
	m := setup(t)
	uot := &gfsptask.GfSpUploadObjectTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
		},
	}
	err := m.HandleCreateUploadObjectTask(context.TODO(), uot)
	assert.Equal(t, ErrExceedTask, err)
}

func TestManageModular_HandleCreateUploadObjectTask3(t *testing.T) {
	m := setup(t)
	m.maxUploadObjectNumber = 1
	m.uploadQueue = gfsptqueue.NewGfSpTQueue("test_upload", 2)
	ctrl := gomock.NewController(t)

	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().InsertUploadProgress(gomock.Any(), gomock.Any()).Return(errors.New("db Duplicate entry")).AnyTimes()

	uot := &gfsptask.GfSpUploadObjectTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
		},
	}
	err := m.HandleCreateUploadObjectTask(context.TODO(), uot)
	assert.Equal(t, nil, err)
}

func TestManageModular_PickGVGAndReplicate(t *testing.T) {
	m := setup(t)
	m.replicateQueue = gfsptqueue.NewGfSpTQueueWithLimit("test_upload", 2)
	ctrl := gomock.NewController(t)
	vgm := vgmgr.NewMockVirtualGroupManager(ctrl)
	m.virtualGroupManager = vgm
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
	con := consensus.NewMockConsensus(ctrl)
	m.baseApp.SetConsensus(con)
	con.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&types0.Params{}, nil).AnyTimes()
	vgm.EXPECT().GenerateGlobalVirtualGroupMeta(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
	con.EXPECT().QueryVirtualGroupParams(gomock.Any()).Return(&types1.Params{
		GvgStakingPerBytes: sdkmath.NewInt(100),
		DepositDenom:       "test",
	}, nil).AnyTimes()
	vgm.EXPECT().ForceRefreshMeta().Return(nil).AnyTimes()
	spClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	m.baseApp.SetGfSpClient(spClient)
	spClient.EXPECT().CreateGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	vgm.EXPECT().PickVirtualGroupFamily(gomock.Any()).Return(&vgmgr.VirtualGroupFamilyMeta{
		ID: uint32(1),
	}, nil).AnyTimes()
	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()
	uot := &gfsptask.GfSpUploadObjectTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
		},
		StorageParams: &types0.Params{},
	}
	err := m.pickGVGAndReplicate(context.TODO(), 1, uot, false)
	assert.Equal(t, nil, err)
}

func TestManageModular_HandleCreateResumableUploadObjectTask(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	m.maxUploadObjectNumber = 2
	m.resumableUploadQueue = gfsptqueue.NewGfSpTQueue("test", 2)

	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().InsertUploadProgress(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()

	uploadTask := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
		},
		StorageParams: &types0.Params{},
	}
	err := m.HandleCreateResumableUploadObjectTask(context.TODO(), uploadTask)
	assert.Equal(t, nil, err)
}

// TestManageModular_HandleCreateResumableUploadObjectTaskCallerGaveUp: a registration that
// completes after the uploader's call was cut short is not kept, since the uploader drops it.
func TestManageModular_HandleCreateResumableUploadObjectTaskCallerGaveUp(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	m.maxUploadObjectNumber = 2
	m.resumableUploadQueue = gfsptqueue.NewGfSpTQueue("test", 2)
	m.baseApp.SetGfSpDB(spdb.NewMockSPDB(ctrl)) // no upload progress may be written

	uploadTask := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo:    &types0.ObjectInfo{Id: sdkmath.NewUint(1), BucketName: "test", ObjectName: "test"},
		Task:          &gfsptask.GfSpTask{TaskPriority: 1},
		StorageParams: &types0.Params{},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, m.HandleCreateResumableUploadObjectTask(ctx, uploadTask), context.Canceled)
	assert.False(t, m.resumableUploadQueue.Has(uploadTask.Key()))
}

// pushPausingQueue holds the first Push after it lands in the queue until resume is closed.
type pushPausingQueue struct {
	taskqueue.TQueueOnStrategy
	pushed, resume chan struct{}
	paused         atomic.Bool
}

func (q *pushPausingQueue) Push(t coretask.Task) error {
	err := q.TQueueOnStrategy.Push(t)
	if q.paused.CompareAndSwap(false, true) {
		close(q.pushed)
		<-q.resume
	}
	return err
}

// TestManageModular_HandleCreateResumableUploadObjectTaskCallerGaveUpAfterRetry: the uploader
// gives up on a registration still in flight, drops it and retries the same offset. When the
// abandoned registration resumes and cleans up, the retry's registration must survive.
func TestManageModular_HandleCreateResumableUploadObjectTaskCallerGaveUpAfterRetry(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	m.maxUploadObjectNumber = 4
	queue := &pushPausingQueue{
		TQueueOnStrategy: gfsptqueue.NewGfSpTQueue("test", 4),
		pushed:           make(chan struct{}),
		resume:           make(chan struct{}),
	}
	m.resumableUploadQueue = queue
	db := spdb.NewMockSPDB(ctrl)
	db.EXPECT().InsertUploadProgress(gomock.Any(), gomock.Any()).Return(nil).Times(1) // the retry only
	m.baseApp.SetGfSpDB(db)

	objectInfo := &types0.ObjectInfo{Id: sdkmath.NewUint(1), BucketName: "test", ObjectName: "test"}
	newTask := func() *gfsptask.GfSpResumableUploadObjectTask {
		return &gfsptask.GfSpResumableUploadObjectTask{ObjectInfo: objectInfo, Task: &gfsptask.GfSpTask{TaskPriority: 1}, StorageParams: &types0.Params{}}
	}
	abandoned, retry := newTask(), newTask()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.HandleCreateResumableUploadObjectTask(ctx, abandoned) }()
	<-queue.pushed
	cancel()
	assert.NoError(t, m.HandleDoneResumableUploadObjectTask(context.Background(), abandoned)) // the uploader's drop
	assert.NoError(t, m.HandleCreateResumableUploadObjectTask(context.Background(), retry))
	assert.True(t, m.resumableUploadQueue.Has(retry.Key()))

	close(queue.resume)
	assert.ErrorIs(t, <-done, context.Canceled)
	assert.True(t, m.resumableUploadQueue.Has(retry.Key()), "the retry's registration must survive")
}

func TestManageModular_HandleDoneResumableUploadObjectTask(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	m.replicateQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)

	vgm := vgmgr.NewMockVirtualGroupManager(ctrl)
	m.virtualGroupManager = vgm
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()

	uploadTask := &gfsptask.GfSpResumableUploadObjectTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
		},
		StorageParams: &types0.Params{},
		Completed:     true,
	}
	err := m.HandleDoneResumableUploadObjectTask(context.TODO(), uploadTask)
	assert.Equal(t, nil, err)
}

// TestManageModular_HandleDoneResumableUploadObjectTaskDrop: the uploader drops a registered
// task it will not run by reporting it unfinished and without an error. Arriving after another
// request for the object has registered or completed, the drop only removes its own task: the
// replacement's registration, its replication and the object's upload state are left alone.
func TestManageModular_HandleDoneResumableUploadObjectTaskDrop(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	m.replicateQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
	m.resumableUploadQueue = gfsptqueue.NewGfSpTQueue("test", 4)
	m.virtualGroupManager = vgmgr.NewMockVirtualGroupManager(ctrl) // no GVG may be picked
	m.baseApp.SetGfSpDB(spdb.NewMockSPDB(ctrl))                    // no upload progress may be written

	objectInfo := &types0.ObjectInfo{Id: sdkmath.NewUint(1), BucketName: "test", ObjectName: "test"}
	dropped := &gfsptask.GfSpResumableUploadObjectTask{ObjectInfo: objectInfo, Task: &gfsptask.GfSpTask{TaskPriority: 1}, StorageParams: &types0.Params{}}
	replacement := &gfsptask.GfSpResumableUploadObjectTask{ObjectInfo: objectInfo, Task: &gfsptask.GfSpTask{TaskPriority: 1}, StorageParams: &types0.Params{}, Offset: 8}
	replicate := &gfsptask.GfSpReplicatePieceTask{ObjectInfo: objectInfo, Task: &gfsptask.GfSpTask{TaskPriority: 1}, StorageParams: &types0.Params{}}
	assert.NoError(t, m.resumableUploadQueue.Push(dropped))
	assert.NoError(t, m.resumableUploadQueue.Push(replacement))
	assert.NoError(t, m.replicateQueue.Push(replicate)) // a completed replacement is replicating

	assert.NoError(t, m.HandleDoneResumableUploadObjectTask(context.TODO(), dropped))
	assert.False(t, m.resumableUploadQueue.Has(dropped.Key()))
	assert.True(t, m.resumableUploadQueue.Has(replacement.Key()))
	assert.True(t, m.replicateQueue.Has(replicate.Key()))
	assert.Equal(t, 1, m.replicateQueue.Len())
}

func TestManageModular_HandleReplicatePieceTask(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	m.replicateQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
	m.sealQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().InsertPutEvent(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().DeleteUploadProgress(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()

	replicatePieceTask := &gfsptask.GfSpReplicatePieceTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
		},
		StorageParams: &types0.Params{},
		Sealed:        true,
	}
	err := m.HandleReplicatePieceTask(context.TODO(), replicatePieceTask)
	assert.Equal(t, nil, err)
}

func TestManageModular_HandleFailedReplicatePieceTask(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	replicatePieceTask := &gfsptask.GfSpReplicatePieceTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
			Retry:        2,
			MaxRetry:     3,
		},
		StorageParams:        &types0.Params{},
		NotAvailableSpIdx:    0,
		GlobalVirtualGroupId: 1,
	}
	replicateQueue := gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
	m.replicateQueue = replicateQueue
	_ = m.replicateQueue.Push(replicatePieceTask)

	con := consensus.NewMockConsensus(ctrl)
	m.baseApp.SetConsensus(con)
	con.EXPECT().QueryObjectInfoByID(gomock.Any(), gomock.Any()).Return(&types0.ObjectInfo{
		ObjectStatus: types0.OBJECT_STATUS_CREATED,
	}, nil).AnyTimes()
	con.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&types1.GlobalVirtualGroup{
		SecondarySpIds: []uint32{1},
	}, nil).AnyTimes()

	spClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	m.baseApp.SetGfSpClient(spClient)
	spClient.EXPECT().ListGlobalVirtualGroupsBySecondarySP(gomock.Any(), gomock.Any()).Return([]*types1.GlobalVirtualGroup{
		{
			PrimarySpId: 1,
		},
	}, nil).AnyTimes()
	con.EXPECT().QuerySP(gomock.Any(), gomock.Any()).Return(&types2.StorageProvider{
		Id: 1,
	}, nil).AnyTimes()
	vgm := vgmgr.NewMockVirtualGroupManager(ctrl)
	m.virtualGroupManager = vgm
	vgm.EXPECT().FreezeSPAndGVGs(gomock.Any(), gomock.Any()).AnyTimes()
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
	vgm.EXPECT().ForceRefreshMeta().Return(nil).AnyTimes()

	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()

	err := m.handleFailedReplicatePieceTask(context.TODO(), replicatePieceTask)
	assert.Equal(t, nil, err)
}

// TestManageModular_HandleFailedReplicatePieceTask_NotAvailableSpIdxOutOfRange covers
// a gvg that has drifted since NotAvailableSpIdx was recorded (e.g. a secondary SP
// swap-out shrank its membership), so the index is no longer valid against the
// freshly re-queried gvg. This must fall back to a plain retry instead of indexing
// out of range.
func TestManageModular_HandleFailedReplicatePieceTask_NotAvailableSpIdxOutOfRange(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	replicatePieceTask := &gfsptask.GfSpReplicatePieceTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
			Retry:        2,
			MaxRetry:     3,
		},
		StorageParams:        &types0.Params{},
		NotAvailableSpIdx:    5,
		GlobalVirtualGroupId: 1,
	}
	replicateQueue := gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
	m.replicateQueue = replicateQueue
	_ = m.replicateQueue.Push(replicatePieceTask)

	con := consensus.NewMockConsensus(ctrl)
	m.baseApp.SetConsensus(con)
	con.EXPECT().QueryObjectInfoByID(gomock.Any(), gomock.Any()).Return(&types0.ObjectInfo{
		ObjectStatus: types0.OBJECT_STATUS_CREATED,
	}, nil).AnyTimes()
	// only one secondary SP, but NotAvailableSpIdx (5) points well past it.
	con.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&types1.GlobalVirtualGroup{
		SecondarySpIds: []uint32{1},
	}, nil).AnyTimes()

	err := m.handleFailedReplicatePieceTask(context.TODO(), replicatePieceTask)
	assert.Equal(t, nil, err)
}

func TestManageModular_HandleSealObjectTask(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	m.sealQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)

	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().InsertPutEvent(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().DeleteUploadProgress(gomock.Any()).Return(nil).AnyTimes()

	sealTask := &gfsptask.GfSpSealObjectTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
			Retry:        2,
			MaxRetry:     3,
		},
		StorageParams:        &types0.Params{},
		GlobalVirtualGroupId: 1,
	}

	err := m.HandleSealObjectTask(context.TODO(), sealTask)
	assert.Equal(t, nil, err)
}

func TestManageModular_ChecksumsOfAnUpdateFollowTheSeal(t *testing.T) {
	object := &types0.ObjectInfo{Id: sdkmath.NewUint(1), IsUpdating: true}
	cases := []struct {
		name            string
		redundancyIndex int32
		report          func(ctx context.Context, m *ManageModular) error
	}{
		{"primary, seal object task", piecestore.PrimarySPRedundancyIndex, func(ctx context.Context, m *ManageModular) error {
			return m.HandleSealObjectTask(ctx, &gfsptask.GfSpSealObjectTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: object, StorageParams: &types0.Params{}})
		}},
		{"secondary, receive piece task", 3, func(ctx context.Context, m *ManageModular) error {
			return m.HandleReceivePieceTask(ctx, &gfsptask.GfSpReceivePieceTask{Task: &gfsptask.GfSpTask{}, ObjectInfo: object, StorageParams: &types0.Params{}, RedundancyIdx: 3, Sealed: true})
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := setup(t)
			m.sealQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
			m.receiveQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
			m.gcStaleVersionObjectQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
			db := spdb.NewMockSPDB(gomock.NewController(t))
			m.baseApp.SetGfSpDB(db)
			db.EXPECT().InsertPutEvent(gomock.Any()).Return(nil).AnyTimes()
			db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()
			db.EXPECT().DeleteUploadProgress(gomock.Any()).Return(nil).AnyTimes()
			db.EXPECT().GetShadowObjectIntegrity(uint64(1), tc.redundancyIndex).
				Return(&spdb.ShadowIntegrityMeta{ObjectID: 1, RedundancyIndex: tc.redundancyIndex, Version: 2}, nil)
			chain := consensus.NewMockConsensus(gomock.NewController(t))
			m.baseApp.SetConsensus(chain)
			chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").DoAndReturn(func(ctx context.Context, _ string) (*types0.ObjectInfo, error) {
				return &types0.ObjectInfo{Version: 2}, ctx.Err()
			})
			promoted := make(chan struct{})
			db.EXPECT().PromoteShadowObjectIntegrity(uint64(1), tc.redundancyIndex, int64(2)).
				DoAndReturn(func(uint64, int32, int64) error { close(promoted); return nil })

			// the request ends before the query
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			assert.NoError(t, tc.report(ctx, m))
			select {
			case <-promoted:
			case <-time.After(5 * time.Second):
				t.Fatal("the shadow integrity meta did not become the one of the object")
			}
			assert.Equal(t, 0, m.gcStaleVersionObjectQueue.Len())
		})
	}
}

func TestManageModular_ShadowIntegrityMetaAfterSeal(t *testing.T) {
	const redundancyIndex = int32(3)
	shadow := &spdb.ShadowIntegrityMeta{ObjectID: 1, RedundancyIndex: redundancyIndex, Version: 2}
	cases := []struct {
		name            string
		chain           *types0.ObjectInfo
		err             error
		promotes, tasks int
	}{
		{"version of the chain", &types0.ObjectInfo{Version: 2}, nil, 1, 0},
		{"version of the chain, next update runs", &types0.ObjectInfo{Version: 2, IsUpdating: true}, nil, 1, 0},
		{"earlier version", &types0.ObjectInfo{Version: 3}, nil, 0, 1},
		{"later version, no update runs", &types0.ObjectInfo{Version: 1}, nil, 0, 0},
		{"later version, update runs", &types0.ObjectInfo{Version: 1, IsUpdating: true}, nil, 0, 0},
		{"no answer of the chain", nil, errors.New("timeout"), 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := setup(t)
			m.gcStaleVersionObjectQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
			ctrl := gomock.NewController(t)
			db, chain := spdb.NewMockSPDB(ctrl), consensus.NewMockConsensus(ctrl)
			m.baseApp.SetGfSpDB(db)
			m.baseApp.SetConsensus(chain)
			db.EXPECT().GetShadowObjectIntegrity(uint64(1), redundancyIndex).Return(shadow, nil)
			chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(tc.chain, tc.err)
			db.EXPECT().PromoteShadowObjectIntegrity(uint64(1), redundancyIndex, int64(2)).Return(nil).Times(tc.promotes)

			m.gcStaleVersionAfterSeal(context.Background(), &types0.ObjectInfo{Id: sdkmath.NewUint(1), IsUpdating: true}, redundancyIndex)

			assert.Equal(t, tc.tasks, m.gcStaleVersionObjectQueue.Len())
		})
	}
}

func TestManageModular_HandleFailedSealObjectTask(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	sealTask := &gfsptask.GfSpSealObjectTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
			Retry:        2,
			MaxRetry:     3,
			Err:          ErrRepeatedTask,
		},
		StorageParams:        &types0.Params{},
		GlobalVirtualGroupId: 1,
	}
	m.sealQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
	_ = m.sealQueue.Push(sealTask)

	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().InsertPutEvent(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()

	err := m.handleFailedSealObjectTask(context.TODO(), sealTask)
	assert.Equal(t, nil, err)
}

func TestManageModular_HandleReceivePieceTask(t *testing.T) {
	m := setup(t)

	receiveTask := &gfsptask.GfSpReceivePieceTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
			Retry:        2,
			MaxRetry:     3,
		},
		StorageParams:        &types0.Params{},
		GlobalVirtualGroupId: 1,
	}

	m.receiveQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)

	err := m.HandleReceivePieceTask(context.TODO(), receiveTask)
	assert.Equal(t, nil, err)
}

func TestManageModular_HandleReceivePieceTask1(t *testing.T) {
	m := setup(t)

	receiveTask := &gfsptask.GfSpReceivePieceTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
			Retry:        2,
			MaxRetry:     3,
		},
		StorageParams:        &types0.Params{},
		GlobalVirtualGroupId: 1,
		Sealed:               true,
	}

	m.receiveQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)

	err := m.HandleReceivePieceTask(context.TODO(), receiveTask)
	assert.Equal(t, nil, err)
}

func TestManageModular_HandleReceivePieceTask2(t *testing.T) {
	m := setup(t)

	receiveTask := &gfsptask.GfSpReceivePieceTask{
		ObjectInfo: &types0.ObjectInfo{
			Id:         sdkmath.NewUint(1),
			BucketName: "test",
			ObjectName: "test",
		},
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
			Retry:        2,
			MaxRetry:     3,
			Err:          ErrRepeatedTask,
		},
		StorageParams:        &types0.Params{},
		GlobalVirtualGroupId: 1,
	}

	m.receiveQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
	m.receiveQueue.Push(receiveTask)
	err := m.HandleReceivePieceTask(context.TODO(), receiveTask)
	assert.Equal(t, nil, err)
}

func TestManageModular_HandleGCObjectTask(t *testing.T) {
	m := setup(t)
	m.gcObjectQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
	ctrl := gomock.NewController(t)
	gcTask := &gfsptask.GfSpGCObjectTask{
		Task: &gfsptask.GfSpTask{
			TaskPriority: 1,
			Retry:        2,
			MaxRetry:     3,
			Err:          ErrRepeatedTask,
		},
		CurrentBlockNumber: 1,
		EndBlockNumber:     10,
	}
	m.gcObjectQueue.Push(gcTask)
	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().UpdateGCObjectProgress(gomock.Any()).Return(nil).AnyTimes()

	err := m.HandleGCObjectTask(context.TODO(), gcTask)
	assert.Equal(t, nil, err)
}

func TestManageModular_PickVirtualGroupFamily(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	vgm := vgmgr.NewMockVirtualGroupManager(ctrl)
	m.virtualGroupManager = vgm
	vgm.EXPECT().PickVirtualGroupFamily(gomock.Any()).Return(nil, mockErr).Times(1)
	con := consensus.NewMockConsensus(ctrl)
	m.baseApp.SetConsensus(con)
	con.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&types0.Params{}, nil).AnyTimes()
	vgm.EXPECT().GenerateGlobalVirtualGroupMeta(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
	con.EXPECT().QueryVirtualGroupParams(gomock.Any()).Return(&types1.Params{
		GvgStakingPerBytes: sdkmath.NewInt(100),
		DepositDenom:       "test",
	}, nil).AnyTimes()
	spClient := gfspclient.NewMockGfSpClientAPI(ctrl)
	m.baseApp.SetGfSpClient(spClient)
	spClient.EXPECT().CreateGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	vgm.EXPECT().ForceRefreshMeta().Return(nil).AnyTimes()
	vgm.EXPECT().PickVirtualGroupFamily(gomock.Any()).Return(&vgmgr.VirtualGroupFamilyMeta{
		ID: uint32(1),
	}, nil).AnyTimes()

	id, err := m.PickVirtualGroupFamily(context.TODO(), &gfsptask.GfSpCreateBucketApprovalTask{
		Task: &gfsptask.GfSpTask{},
	})
	assert.Equal(t, nil, err)
	assert.Equal(t, uint32(1), id)
}
