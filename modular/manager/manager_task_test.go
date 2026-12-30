package manager

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	types2 "github.com/mocachain/moca/v2/x/sp/types"
	types0 "github.com/mocachain/moca/v2/x/storage/types"
	types1 "github.com/mocachain/moca/v2/x/virtualgroup/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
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

	con := consensus.NewMockConsensus(ctrl)
	m.baseApp.SetConsensus(con)
	con.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(&types0.ObjectInfo{}, nil)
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

	con := consensus.NewMockConsensus(ctrl)
	m.baseApp.SetConsensus(con)
	con.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(&types0.ObjectInfo{}, nil)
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
	con.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(&types0.BucketInfo{}, nil).AnyTimes()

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
	con.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(&types0.BucketInfo{}, nil).AnyTimes()

	err := m.handleFailedReplicatePieceTask(context.TODO(), replicatePieceTask)
	assert.Equal(t, nil, err)
}

// TestManageModular_FailedReplicateKeepsTheSPOfAnotherObjectVersion covers a secondary SP that refuses the pieces of a
// version that the object does not wait for, or the pieces of an object whose bucket has moved to another SP. No call of
// the virtual group manager is expected: the SP stays available.
func TestManageModular_FailedReplicateKeepsTheSPOfAnotherObjectVersion(t *testing.T) {
	cases := map[string]struct {
		object types0.ObjectInfo
		shadow *types0.ShadowObjectInfo
		err    error

		family    uint32 // of the bucket, the gvg of the task has family 5
		bucketErr error
	}{
		"moved bucket":          {object: types0.ObjectInfo{ObjectStatus: types0.OBJECT_STATUS_CREATED, Version: 2}, family: 6},
		"unknown bucket":        {object: types0.ObjectInfo{ObjectStatus: types0.OBJECT_STATUS_CREATED, Version: 2}, bucketErr: mockErr},
		"another version waits": {object: types0.ObjectInfo{ObjectStatus: types0.OBJECT_STATUS_CREATED, Version: 3}},
		"discontinued":          {object: types0.ObjectInfo{ObjectStatus: types0.OBJECT_STATUS_DISCONTINUED, Version: 2}},
		"another update waits": {
			object: types0.ObjectInfo{ObjectStatus: types0.OBJECT_STATUS_SEALED, IsUpdating: true, Version: 2},
			shadow: &types0.ShadowObjectInfo{Version: 3},
		},
		"unknown update": {
			object: types0.ObjectInfo{ObjectStatus: types0.OBJECT_STATUS_SEALED, IsUpdating: true, Version: 1}, err: errors.New("no shadow object"),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := setup(t)
			ctrl := gomock.NewController(t)
			failed := &gfsptask.GfSpReplicatePieceTask{
				ObjectInfo:    &types0.ObjectInfo{Id: sdkmath.NewUint(1), BucketName: "test", ObjectName: "test", Version: 2},
				Task:          &gfsptask.GfSpTask{TaskPriority: 1, Retry: 2, MaxRetry: 3},
				StorageParams: &types0.Params{}, GlobalVirtualGroupId: 1,
			}
			m.replicateQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
			require.NoError(t, m.replicateQueue.Push(failed))
			m.virtualGroupManager = vgmgr.NewMockVirtualGroupManager(ctrl)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			m.baseApp.SetGfSpClient(client)
			client.EXPECT().ListGlobalVirtualGroupsBySecondarySP(gomock.Any(), gomock.Any()).Return(nil, nil).AnyTimes()
			con := consensus.NewMockConsensus(ctrl)
			m.baseApp.SetConsensus(con)
			con.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(&tc.object, nil)
			con.EXPECT().QueryShadowObjectInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(tc.shadow, tc.err).AnyTimes()
			con.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), uint32(1)).Return(&types1.GlobalVirtualGroup{Id: 1, FamilyId: 5, SecondarySpIds: []uint32{2}}, nil).AnyTimes()
			con.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(&types0.BucketInfo{GlobalVirtualGroupFamilyId: tc.family}, tc.bucketErr).AnyTimes()

			assert.NoError(t, m.handleFailedReplicatePieceTask(t.Context(), failed))
			assert.True(t, m.replicateQueue.Has(failed.Key()))
		})
	}
}

// askingQueue is a queue whose task another executor asks for as soon as the queue has been scanned.
type askingQueue struct {
	taskqueue.TQueueOnStrategyWithLimit
	ask func()
}

func (q askingQueue) ScanTask(scan func(coretask.Task)) {
	q.TQueueOnStrategyWithLimit.ScanTask(scan)
	q.ask()
}

// A run fails while its task is due again: the task is not handed out before it is back in the queue.
func TestManageModular_HandsOutNoTaskOfAFailedRunMeanwhile(t *testing.T) {
	m := setup(t)
	next := make(chan coretask.Task, 1)
	queue := gfsptqueue.NewGfSpTQueueWithLimit("test", 1)
	m.replicateQueue = askingQueue{TQueueOnStrategyWithLimit: queue, ask: func() {
		asked := make(chan struct{})
		go func() {
			next <- m.nextTask(&rcmgr.Unlimited{}, "executor")
			close(asked)
		}()
		select {
		case <-asked:
		case <-time.After(50 * time.Millisecond): // it waits for the end of the report
		}
	}}
	m.replicateQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
	failed := &gfsptask.GfSpReplicatePieceTask{
		ObjectInfo:    &types0.ObjectInfo{Id: sdkmath.NewUint(1), BucketName: "test", ObjectName: "test"},
		Task:          &gfsptask.GfSpTask{TaskPriority: 1, Timeout: 600, Retry: 1, MaxRetry: 9},
		StorageParams: &types0.Params{}, NotAvailableSpIdx: -1,
	}
	require.NoError(t, queue.Push(failed))
	assert.NoError(t, m.handleFailedReplicatePieceTask(t.Context(), failed))
	assert.Nil(t, <-next)
	assert.NotNil(t, queue.PopByKey(failed.Key()))
}

// A run of a replicate task that reports its error after the task was handed out again decides nothing: the task of the
// run that was handed out last keeps its place, and the secondary SPs of its gvg stay available.
func TestManageModular_IgnoresTheErrorOfAnOlderReplicateRun(t *testing.T) {
	run := func(gvgID uint32, retry int64) *gfsptask.GfSpReplicatePieceTask {
		return &gfsptask.GfSpReplicatePieceTask{
			ObjectInfo:    &types0.ObjectInfo{Id: sdkmath.NewUint(1), BucketName: "test", ObjectName: "test"},
			Task:          &gfsptask.GfSpTask{TaskPriority: 1, Retry: retry, MaxRetry: 3},
			StorageParams: &types0.Params{}, GlobalVirtualGroupId: gvgID, NotAvailableSpIdx: 1,
		}
	}
	for _, retry := range []int64{2, 4} { // the last one is beyond the retries
		m := setup(t)
		ctrl := gomock.NewController(t)
		m.replicateQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
		m.virtualGroupManager = vgmgr.NewMockVirtualGroupManager(ctrl)
		m.baseApp.SetConsensus(consensus.NewMockConsensus(ctrl))
		m.baseApp.SetGfSpDB(spdb.NewMockSPDB(ctrl))
		last := run(8, retry)
		require.NoError(t, m.replicateQueue.Push(last))

		older := run(7, retry-1)
		older.SetError(mockErr)
		assert.Equal(t, ErrCanceledTask, m.handleFailedReplicatePieceTask(t.Context(), older))
		assert.Same(t, last, m.replicateQueue.PopByKey(older.Key()))
	}
}

func TestManageModular_WaitsForThePiecesOfAnUpdate(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	con := consensus.NewMockConsensus(ctrl)
	m.baseApp.SetConsensus(con)
	con.EXPECT().QueryShadowObjectInfo(gomock.Any(), "b", "o").Return(&types0.ShadowObjectInfo{Version: 2}, nil)

	waits, err := m.waitsForPieces(t.Context(), &types0.ObjectInfo{
		BucketName: "b", ObjectName: "o", ObjectStatus: types0.OBJECT_STATUS_SEALED, IsUpdating: true, Version: 1,
	}, 2)

	assert.NoError(t, err)
	assert.True(t, waits)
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

// A finished gc object task leaves the queue together with its row. As long as the row can't be deleted, the task stays
// in the queue.
func TestManageModular_HandleGCObjectTask_FinishesWithItsRow(t *testing.T) {
	m := setup(t)
	m.gcObjectQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
	db := spdb.NewMockSPDB(gomock.NewController(t))
	m.baseApp.SetGfSpDB(db)
	require.NoError(t, m.gcObjectQueue.Push(&gfsptask.GfSpGCObjectTask{Task: &gfsptask.GfSpTask{MaxRetry: 3}, StartBlockNumber: 1, EndBlockNumber: 10, CurrentBlockNumber: 5}))
	finished := &gfsptask.GfSpGCObjectTask{Task: &gfsptask.GfSpTask{MaxRetry: 3}, StartBlockNumber: 1, EndBlockNumber: 10, CurrentBlockNumber: 11}

	failed := db.EXPECT().DeleteGCObjectProgress(finished.Key().String()).Return(mockErr)
	db.EXPECT().DeleteGCObjectProgress(finished.Key().String()).Return(nil).After(failed)

	require.ErrorIs(t, m.HandleGCObjectTask(context.Background(), finished), mockErr)
	require.True(t, m.gcObjectQueue.Has(finished.Key()))
	require.NoError(t, m.HandleGCObjectTask(context.Background(), finished))
	require.False(t, m.gcObjectQueue.Has(finished.Key()))
}

// Two runs of a gc object task report. The run that is behind is canceled, and the task stays in the queue for the other.
func TestManageModular_HandleGCObjectTask_CancelsTheRunThatIsBehind(t *testing.T) {
	m := setup(t)
	m.gcObjectQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", 2)
	db := spdb.NewMockSPDB(gomock.NewController(t))
	m.baseApp.SetGfSpDB(db)
	run := func(block uint64) *gfsptask.GfSpGCObjectTask {
		return &gfsptask.GfSpGCObjectTask{Task: &gfsptask.GfSpTask{MaxRetry: 3}, StartBlockNumber: 1, EndBlockNumber: 10, CurrentBlockNumber: block}
	}
	require.NoError(t, m.gcObjectQueue.Push(run(7)))

	require.ErrorIs(t, m.HandleGCObjectTask(context.Background(), run(3)), ErrCanceledTask)

	queued := m.gcObjectQueue.PopByKey(run(7).Key())
	require.NotNil(t, queued)
	require.Equal(t, uint64(7), queued.(*gfsptask.GfSpGCObjectTask).GetCurrentBlockNumber())
	require.NoError(t, m.gcObjectQueue.Push(queued))
	db.EXPECT().DeleteGCObjectProgress(run(11).Key().String()).Return(nil)
	require.NoError(t, m.HandleGCObjectTask(context.Background(), run(11)))
}

// The tasks of a full queue keep their places while they report their progress and the manager tries to hand out the next
// block range.
func TestManageModular_HandleGCObjectTask_KeepsItsPlaceInAFullQueue(t *testing.T) {
	const tasks, reports = 4, 1000
	ctx := context.Background()
	m := setup(t)
	m.gcObjectQueue = gfsptqueue.NewGfSpTQueueWithLimit("test", tasks)
	m.gcBlockHeight, m.gcObjectBlockInterval = 1_000_000, 1000
	ctrl := gomock.NewController(t)
	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(1)<<40, nil).AnyTimes()
	m.baseApp.SetConsensus(chain)
	db := spdb.NewMockSPDB(ctrl)
	db.EXPECT().InsertGCObjectProgress(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().DeleteGCObjectProgress(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().UpdateGCObjectProgress(gomock.Any()).Return(nil).Times(tasks * reports)
	m.baseApp.SetGfSpDB(db)
	run := func(id, block uint64) *gfsptask.GfSpGCObjectTask {
		start := id * 10 * reports
		return &gfsptask.GfSpGCObjectTask{
			Task: &gfsptask.GfSpTask{MaxRetry: 3, Timeout: 600}, StartBlockNumber: start, EndBlockNumber: start + 2*reports, CurrentBlockNumber: start + block,
		}
	}
	for id := range uint64(tasks) {
		require.NoError(t, m.gcObjectQueue.Push(run(id, 0)))
	}

	var runs, ticks sync.WaitGroup
	done := make(chan struct{})
	ticks.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
				m.pushGCObjectTask(ctx)
			}
		}
	})
	for id := range uint64(tasks) {
		runs.Go(func() {
			for block := range uint64(reports) {
				if !assert.NoError(t, m.HandleGCObjectTask(ctx, run(id, block+1)), "task %d, report %d", id, block) {
					return
				}
			}
		})
	}
	runs.Wait()
	close(done)
	ticks.Wait()
	require.Equal(t, uint64(1_000_000), m.gcBlockHeight, "no room for another range")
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
