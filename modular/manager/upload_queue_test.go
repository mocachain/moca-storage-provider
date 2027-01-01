package manager

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfspconfig"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/store/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// configuredManager is a manager with the queues that the options make from the config, on mocks that accept everything.
func configuredManager(t *testing.T, parallel gfspconfig.ParallelConfig) (*ManageModular, *vgmgr.MockVirtualGroupManager) {
	ctrl := gomock.NewController(t)
	m := &ManageModular{baseApp: &gfspapp.GfSpBaseApp{}}
	vgm := vgmgr.NewMockVirtualGroupManager(ctrl)
	require.NoError(t, DefaultManagerOptions(m, &gfspconfig.GfSpConfig{Parallel: parallel, Customize: &gfspconfig.Customize{
		NewStrategyTQueueFunc:          gfsptqueue.NewGfSpTQueue,
		NewStrategyTQueueWithLimitFunc: gfsptqueue.NewGfSpTQueueWithLimit,
		NewVirtualGroupManagerFunc: func(string, consensus.Consensus, gfspclient.GfSpClientAPI, bool) (vgmgr.VirtualGroupManager, error) {
			return vgm, nil
		},
	}}))
	resources := rcmgr.NewMockResourceManager(ctrl)
	resources.EXPECT().OpenService(gomock.Any()).Return(nil, mockErr)
	m.baseApp.SetResourceManager(resources)
	require.Equal(t, mockErr, m.Start(context.Background()), "sets the strategies of the queues, then stops")

	db := spdb.NewMockSPDB(ctrl)
	db.EXPECT().InsertUploadProgress(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().UpdateUploadProgress(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().InsertPutEvent(gomock.Any()).Return(nil).AnyTimes()
	m.baseApp.SetGfSpDB(db)
	con := consensus.NewMockConsensus(ctrl)
	con.EXPECT().QueryObjectInfoByID(gomock.Any(), gomock.Any()).Return(&storagetypes.ObjectInfo{}, nil).AnyTimes()
	m.baseApp.SetConsensus(con)
	return m, vgm
}

func uploadOf(owner string, id int) *gfsptask.GfSpUploadObjectTask {
	upload := &gfsptask.GfSpUploadObjectTask{}
	upload.InitUploadObjectTask(1, &storagetypes.ObjectInfo{
		Id: sdkmath.NewUint(uint64(id)), Owner: owner, BucketName: "bucket", ObjectName: fmt.Sprint(id), PayloadSize: 10_000,
	}, &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{
		MaxSegmentSize: 16 << 20, RedundantDataChunkNum: 1, RedundantParityChunkNum: 1,
	}}, 600, false)
	upload.SetCreateTime(int64(id))
	return upload
}

func startUpload(m *ManageModular, owner string, id int) error {
	return m.HandleCreateUploadObjectTask(context.Background(), uploadOf(owner, id))
}

// upload is a whole upload, it leaves a replicate task.
func upload(t *testing.T, m *ManageModular, owner string, id int) error {
	task := uploadOf(owner, id)
	if err := m.HandleCreateUploadObjectTask(context.Background(), task); err != nil {
		return err
	}
	require.NoError(t, m.HandleDoneUploadObjectTask(context.Background(), task), "upload %d", id)
	return nil
}

func unfinished(m *ManageModular) int {
	return m.unfinishedUploads(func(string) bool { return true })
}

func objectID(task coretask.Task) int {
	return int(task.(coretask.ObjectTask).GetObjectInfo().Id.Uint64())
}

func TestManageModular_ReplicatesEveryUploadThatItTook(t *testing.T) {
	const arrivals, workers = 1000, 8
	m, vgm := configuredManager(t, gfspconfig.ParallelConfig{
		GlobalMaxUploadingParallel: 384, GlobalUploadObjectParallel: 128, GlobalReplicatePieceParallel: 128, GlobalSealObjectParallel: 128,
	})
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
	taken, replicated := map[int]bool{}, map[int]int{}
	var running []coretask.Task
	work := func() { // an executor finishes a task when all are busy, and gets the next one
		if len(running) == workers || len(taken) == len(replicated) && len(running) > 0 {
			done := running[0].(*gfsptask.GfSpReplicatePieceTask)
			if objectID(done)%2 == 0 { // sealed with the replicate task, or later
				require.NotNil(t, m.replicateQueue.PopByKey(done.Key()))
			} else {
				require.NoError(t, m.HandleReplicatePieceTask(context.Background(), done))
				require.NotNil(t, m.sealQueue.PopByKey(done.Key()))
			}
			running = running[1:]
		}
		if next := m.nextTask(&rcmgr.Unlimited{}, "executor"); next != nil {
			if _, ok := next.(*gfsptask.GfSpReplicatePieceTask); ok {
				running = append(running, next)
				replicated[objectID(next)]++
			}
		}
	}
	most, refused := 0, map[error]int{}
	for id := 1; id <= arrivals; id++ {
		if err := upload(t, m, fmt.Sprint("account ", id%3), id); err != nil {
			refused[err]++
		} else {
			taken[id] = true
		}
		most = max(most, unfinished(m))
		if id%3 == 0 {
			work()
		}
	}
	assert.Equal(t, 384, most)
	assert.Equal(t, arrivals-len(taken), refused[ErrExceedTask]+refused[ErrExceedAccountTask], "%v", refused)
	for range 2 * arrivals {
		work()
	}
	assert.Len(t, replicated, len(taken))
	for id, times := range replicated {
		assert.True(t, taken[id] && times == 1, "object %d replicated %d times", id, times)
	}
	assert.Zero(t, unfinished(m))
}

func TestManageModular_LimitsTheUnfinishedUploadsOfAnAccount(t *testing.T) {
	m, vgm := configuredManager(t, gfspconfig.ParallelConfig{GlobalMaxUploadingParallel: 10, MaxUploadingParallelPerAccount: 4})
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
	require.NoError(t, startUpload(m, "a", 1))
	for id := 2; id <= 4; id++ {
		require.NoError(t, upload(t, m, "a", id))
	}
	resumable := &gfsptask.GfSpResumableUploadObjectTask{}
	resumable.InitResumableUploadObjectTask(1, uploadOf("a", 5).GetObjectInfo(), uploadOf("a", 5).GetStorageParams(), 600, true, 0, false)
	assert.Equal(t, ErrExceedAccountTask, startUpload(m, "a", 5))
	assert.Equal(t, ErrExceedAccountTask, m.HandleCreateResumableUploadObjectTask(context.Background(), resumable))
	assert.Equal(t, ErrRepeatedTask, startUpload(m, "a", 4))
	require.NoError(t, upload(t, m, "b", 6), "another account")

	first := m.nextTask(&rcmgr.Unlimited{}, "executor")
	assert.Equal(t, 2, objectID(first))
	assert.Equal(t, 6, objectID(m.nextTask(&rcmgr.Unlimited{}, "executor")), "the account without a running task")
	assert.Equal(t, 3, objectID(m.nextTask(&rcmgr.Unlimited{}, "executor")))
	assert.Equal(t, ErrExceedAccountTask, startUpload(m, "a", 5), "a running task is unfinished")
	m.replicateQueue.PopByKey(first.Key())
	assert.NoError(t, m.HandleCreateResumableUploadObjectTask(context.Background(), resumable))
}

func TestManageModular_RefusesAnUploadWhenItsQueueIsFull(t *testing.T) {
	m, _ := configuredManager(t, gfspconfig.ParallelConfig{GlobalMaxUploadingParallel: 10, GlobalUploadObjectParallel: 1})
	resumable := func(id int) error {
		task := &gfsptask.GfSpResumableUploadObjectTask{}
		task.InitResumableUploadObjectTask(1, uploadOf("a", id).GetObjectInfo(), uploadOf("a", id).GetStorageParams(), 600, true, 0, false)
		return m.HandleCreateResumableUploadObjectTask(context.Background(), task)
	}
	require.NoError(t, startUpload(m, "a", 1))
	assert.Equal(t, ErrExceedTask, startUpload(m, "b", 2))
	require.NoError(t, resumable(3), "resumable uploads have a queue of their own")
	assert.Equal(t, ErrExceedTask, resumable(4))
	assert.Equal(t, 2, unfinished(m))
}

func TestManageModular_CountsAnUploadThatMovesToTheNextQueueForItsAccount(t *testing.T) {
	m, vgm := configuredManager(t, gfspconfig.ParallelConfig{GlobalMaxUploadingParallel: 10, MaxUploadingParallelPerAccount: 2})
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).DoAndReturn(func(any, any) (*vgmgr.GlobalVirtualGroupMeta, error) {
		assert.Zero(t, m.uploadQueue.Len()+m.replicateQueue.Len())
		assert.NoError(t, startUpload(m, "a", 2))
		assert.Equal(t, ErrExceedAccountTask, startUpload(m, "a", 3))
		assert.NoError(t, startUpload(m, "b", 4))
		return &vgmgr.GlobalVirtualGroupMeta{}, nil
	})
	require.NoError(t, upload(t, m, "a", 1))
	assert.Empty(t, m.movingUploads)
}

// An object belongs to one task at every moment, also while a report takes its task from one queue to the next. The records
// of the objects would let an upload in.
func TestManageModular_KeepsAnObjectWhileItsTaskMoves(t *testing.T) {
	const objects = 200
	ctx := context.Background()
	replicateOf := func(id int) *gfsptask.GfSpReplicatePieceTask {
		task := &gfsptask.GfSpReplicatePieceTask{}
		task.InitReplicatePieceTask(uploadOf("a", id).GetObjectInfo(), uploadOf("a", id).GetStorageParams(), 1, 600, 1000, false)
		return task
	}
	sealOf := func(id int) *gfsptask.GfSpSealObjectTask {
		task := &gfsptask.GfSpSealObjectTask{}
		task.InitSealObjectTask(1, uploadOf("a", id).GetObjectInfo(), uploadOf("a", id).GetStorageParams(), 1, nil, nil, 600, 1000, false)
		return task
	}
	for name, tt := range map[string]struct {
		reports int
		start   func(m *ManageModular, id int) error
		report  func(m *ManageModular, id int) error
	}{
		"a failed replication": {
			reports: 20,
			start:   func(m *ManageModular, id int) error { return m.pushRetriedReplicate(ctx, replicateOf(id)) },
			report: func(m *ManageModular, id int) error {
				failed := replicateOf(id)
				failed.SetError(mockErr)
				failed.SetNotAvailableSpIdx(-1)
				return m.HandleReplicatePieceTask(ctx, failed)
			},
		},
		"a replication without a seal": {
			reports: 1,
			start:   func(m *ManageModular, id int) error { return m.pushRetriedReplicate(ctx, replicateOf(id)) },
			report:  func(m *ManageModular, id int) error { return m.HandleReplicatePieceTask(ctx, replicateOf(id)) },
		},
		"a failed seal": {
			reports: 20,
			start:   func(m *ManageModular, id int) error { return m.sealQueue.Push(sealOf(id)) },
			report: func(m *ManageModular, id int) error {
				failed := sealOf(id)
				failed.SetError(mockErr)
				return m.HandleSealObjectTask(ctx, failed)
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := configuredManager(t, gfspconfig.ParallelConfig{GlobalMaxUploadingParallel: 4 * objects})
			var object atomic.Int64
			var wg sync.WaitGroup
			done := make(chan struct{})
			for range 4 {
				wg.Go(func() {
					for {
						select {
						case <-done:
							return
						default:
						}
						if id := int(object.Load()); id > 0 && !assert.Equal(t, ErrRepeatedTask, startUpload(m, "a", id), "object %d", id) {
							return
						}
					}
				})
			}
			for id := 1; id <= objects; id++ {
				require.NoError(t, tt.start(m, id))
				object.Store(int64(id))
				for range tt.reports {
					require.NoError(t, tt.report(m, id))
				}
			}
			close(done)
			wg.Wait()
			assert.Equal(t, objects, m.replicateQueue.Len()+m.sealQueue.Len())
			assert.Zero(t, m.uploadQueue.Len())
			assert.Empty(t, m.movingUploads)
		})
	}
}

// The manager asks the chain for another gvg while it has the task of a failed replication.
func TestManageModular_KeepsAnObjectWhileItGetsAnotherGVG(t *testing.T) {
	ctx := context.Background()
	m, _ := configuredManager(t, gfspconfig.ParallelConfig{})
	failed := &gfsptask.GfSpReplicatePieceTask{}
	failed.InitReplicatePieceTask(uploadOf("a", 1).GetObjectInfo(), uploadOf("a", 1).GetStorageParams(), 1, 600, 3, false)
	require.NoError(t, m.pushRetriedReplicate(ctx, failed))
	chain := consensus.NewMockConsensus(gomock.NewController(t))
	m.baseApp.SetConsensus(chain)
	chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").DoAndReturn(func(context.Context, string) (*storagetypes.ObjectInfo, error) {
		assert.Zero(t, m.replicateQueue.Len())
		assert.Equal(t, ErrRepeatedTask, startUpload(m, "a", 1))
		assert.Equal(t, ErrRepeatedTask, m.pushRetriedReplicate(ctx, failed))
		return nil, mockErr
	})
	report := *failed
	report.Task = &gfsptask.GfSpTask{}
	report.SetError(mockErr)
	report.SetNotAvailableSpIdx(0)
	require.NoError(t, m.HandleReplicatePieceTask(ctx, &report))
	assert.Equal(t, 1, m.replicateQueue.Len())
	assert.Zero(t, m.uploadQueue.Len())
}

// Uploads that pause for longer than their timeout make room at a limit. Those that go on again keep to the limit.
func TestManageModular_EndsUploadsThatPauseAtALimit(t *testing.T) {
	for name, parallel := range map[string]gfspconfig.ParallelConfig{
		"of an account": {GlobalMaxUploadingParallel: 10, MaxUploadingParallelPerAccount: 2},
		"of all":        {GlobalMaxUploadingParallel: 2, MaxUploadingParallelPerAccount: 2},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, _ := configuredManager(t, parallel)
				start := func(id int) (*gfsptask.GfSpUploadObjectTask, error) {
					task := uploadOf("a", id)
					task.SetAddress(fmt.Sprint("upload ", id))
					task.SetUpdateTime(0)
					return task, m.HandleCreateUploadObjectTask(context.Background(), task)
				}
				goOn := func(task *gfsptask.GfSpUploadObjectTask) error {
					sent := *task
					return m.HandleCreateUploadObjectTask(context.Background(), &sent)
				}
				first, err := start(1)
				require.NoError(t, err)
				second, err := start(2)
				require.NoError(t, err)
				_, err = start(3)
				require.Error(t, err)
				time.Sleep(601 * time.Second) // the timeout of the uploads
				require.NoError(t, goOn(first), "nobody needs its place")
				_, err = start(3)
				require.NoError(t, err)
				assert.Equal(t, ErrRepeatedTask, goOn(second), "another upload has its place")
				require.NoError(t, goOn(first))
				_, err = start(4)
				require.Error(t, err)
				assert.Equal(t, 2, unfinished(m))
				synctest.Wait()
			})
		})
	}
}

func TestManageModular_CountsAnUploadThatMovesToTheNextQueue(t *testing.T) {
	m, vgm := configuredManager(t, gfspconfig.ParallelConfig{GlobalMaxUploadingParallel: 2, MaxUploadingParallelPerAccount: 2})
	retried := &gfsptask.GfSpReplicatePieceTask{}
	retried.InitReplicatePieceTask(uploadOf("c", 9).GetObjectInfo(), uploadOf("c", 9).GetStorageParams(), 1, 1, 1, false)
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).DoAndReturn(func(any, any) (*vgmgr.GlobalVirtualGroupMeta, error) {
		assert.Zero(t, m.uploadQueue.Len()+m.replicateQueue.Len())
		assert.NoError(t, startUpload(m, "b", 2))
		assert.Equal(t, ErrExceedTask, startUpload(m, "b", 3))
		assert.Equal(t, ErrExceedTask, m.pushRetriedReplicate(context.Background(), retried))
		return &vgmgr.GlobalVirtualGroupMeta{}, nil
	})
	require.NoError(t, upload(t, m, "a", 1))
	assert.Equal(t, 2, unfinished(m))
	m.replicateQueue.PopByKey(uploadOf("a", 1).Key())
	assert.NoError(t, m.pushRetriedReplicate(context.Background(), retried))
}

// The replicate task of an earlier upload is not queued while another task has the object.
func TestManageModular_RetriesAReplicateTaskWithoutAnotherTaskOfTheObject(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		m, _ := configuredManager(t, gfspconfig.ParallelConfig{})
		retry := func() error {
			retried := &gfsptask.GfSpReplicatePieceTask{}
			retried.InitReplicatePieceTask(uploadOf("a", 1).GetObjectInfo(), uploadOf("a", 1).GetStorageParams(), 1, 1, 1, false)
			return m.pushRetriedReplicate(ctx, retried)
		}
		require.NoError(t, startUpload(m, "a", 1))
		assert.Equal(t, ErrRepeatedTask, retry(), "an upload has the object")
		assert.Equal(t, 1, m.uploadQueue.Len())
		time.Sleep(601 * time.Second)
		assert.NoError(t, retry(), "the timeout of the upload is over")
		assert.Zero(t, m.uploadQueue.Len())
		assert.Equal(t, ErrRepeatedTask, retry(), "a replicate task has the object")
	})
}

// An upload whose timeout is over keeps its place if the next one of the object is refused.
func TestManageModular_KeepsAnExpiredUploadWhenTheNextOneIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		m, _ := configuredManager(t, gfspconfig.ParallelConfig{GlobalUploadObjectParallel: 1})
		inParts := &gfsptask.GfSpResumableUploadObjectTask{}
		inParts.InitResumableUploadObjectTask(1, uploadOf("a", 1).GetObjectInfo(), uploadOf("a", 1).GetStorageParams(), 600, false, 0, false)
		require.NoError(t, m.HandleCreateResumableUploadObjectTask(ctx, inParts))
		time.Sleep(601 * time.Second)
		require.NoError(t, startUpload(m, "b", 2))

		assert.Error(t, startUpload(m, "a", 1), "the queue is full")
		assert.Equal(t, 1, m.resumableUploadQueue.Len())
	})
}

// The retry of a replication leaves the upload record as it is, also when a seal task has the object: the record keeps the
// gvg of its signatures.
func TestTaskRetryScheduler_LeavesTheRecordOfAReplication(t *testing.T) {
	for _, sealing := range []bool{true, false} {
		t.Run(fmt.Sprintf("sealing %v", sealing), func(t *testing.T) {
			m, vgm := configuredManager(t, gfspconfig.ParallelConfig{})
			object, params := uploadOf("a", 1).GetObjectInfo(), uploadOf("a", 1).GetStorageParams()
			ctrl := gomock.NewController(t)
			con, client := consensus.NewMockConsensus(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
			m.baseApp.SetConsensus(con)
			m.baseApp.SetGfSpClient(client)
			m.baseApp.SetGfSpDB(spdb.NewMockSPDB(ctrl)) // no call
			con.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(object, nil)
			con.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(params, nil)
			client.EXPECT().GetBucketByBucketName(gomock.Any(), "bucket", true).Return(&metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{GlobalVirtualGroupFamilyId: 5}}, nil)
			vgm.EXPECT().PickGlobalVirtualGroup(uint32(5), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{ID: 8, SecondarySPEndpoints: []string{"sp2"}}, nil)
			if sealing {
				seal := &gfsptask.GfSpSealObjectTask{}
				seal.InitSealObjectTask(7, object, params, 1, []string{"sp3"}, [][]byte{{1}}, 600, 3, false)
				require.NoError(t, m.sealQueue.Push(seal))
			}
			err := NewTaskRetryScheduler(m).retryReplicateTask(&spdb.UploadObjectMeta{ObjectID: 1})
			if sealing {
				assert.Equal(t, ErrRepeatedTask, err)
				assert.Zero(t, m.replicateQueue.Len())
				return
			}
			assert.NoError(t, err)
			replicate := m.replicateQueue.PopByKey(uploadOf("a", 1).Key())
			require.NotNil(t, replicate)
			assert.Equal(t, uint32(8), replicate.(*gfsptask.GfSpReplicatePieceTask).GetGlobalVirtualGroupId())
		})
	}
}

// The record of an upload gets its gvg together with the signatures of the secondary SPs.
func TestManageModular_RecordsTheGVGWithItsSignatures(t *testing.T) {
	m, vgm := configuredManager(t, gfspconfig.ParallelConfig{})
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{ID: 8, SecondarySPEndpoints: []string{"sp2"}}, nil).Times(2)
	db := spdb.NewMockSPDB(gomock.NewController(t))
	m.baseApp.SetGfSpDB(db)
	recorded := make(chan spdb.UploadObjectMeta, 1)
	db.EXPECT().InsertUploadProgress(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().InsertPutEvent(gomock.Any()).Return(nil).AnyTimes()
	db.EXPECT().UpdateUploadProgress(gomock.Any()).DoAndReturn(func(meta *spdb.UploadObjectMeta) error {
		recorded <- *meta
		return nil
	}).AnyTimes()

	require.NoError(t, upload(t, m, "a", 1))
	assert.Equal(t, spdb.UploadObjectMeta{ObjectID: 1, TaskState: types.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING}, <-recorded)

	resumable := &gfsptask.GfSpResumableUploadObjectTask{}
	resumable.InitResumableUploadObjectTask(1, uploadOf("a", 2).GetObjectInfo(), uploadOf("a", 2).GetStorageParams(), 600, true, 0, false)
	require.NoError(t, m.HandleCreateResumableUploadObjectTask(context.Background(), resumable))
	require.NoError(t, m.HandleDoneResumableUploadObjectTask(context.Background(), resumable))
	assert.Equal(t, spdb.UploadObjectMeta{ObjectID: 2, TaskState: types.TaskState_TASK_STATE_REPLICATE_OBJECT_DOING}, <-recorded)

	replicated := m.nextTask(&rcmgr.Unlimited{}, "executor").(*gfsptask.GfSpReplicatePieceTask)
	replicated.SetSecondarySignatures([][]byte{{1}})
	require.NoError(t, m.HandleReplicatePieceTask(context.Background(), replicated))
	assert.Equal(t, spdb.UploadObjectMeta{
		ObjectID: 1, TaskState: types.TaskState_TASK_STATE_SEAL_OBJECT_DOING,
		GlobalVirtualGroupID: 8, SecondaryEndpoints: []string{"sp2"}, SecondarySignatures: [][]byte{{1}},
	}, <-recorded)
}

// An upload whose next task is queued before its report ends counts once, also with a second report about it.
func TestManageModular_CountsAnUploadOnceWhileItMoves(t *testing.T) {
	m, vgm := configuredManager(t, gfspconfig.ParallelConfig{GlobalMaxUploadingParallel: 10, MaxUploadingParallelPerAccount: 2})
	vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
	first, second := m.moveUpload(uploadOf("a", 1)), m.moveUpload(uploadOf("a", 1))
	assert.Equal(t, 1, unfinished(m))
	replicate := &gfsptask.GfSpReplicatePieceTask{}
	replicate.InitReplicatePieceTask(uploadOf("a", 1).GetObjectInfo(), uploadOf("a", 1).GetStorageParams(), 1, 600, 3, false)
	require.NoError(t, m.replicateQueue.Push(replicate))
	assert.Equal(t, 1, unfinished(m))
	require.NoError(t, startUpload(m, "a", 2), "the account has room for another upload")
	first()
	assert.Equal(t, 2, unfinished(m))
	second()
	assert.Equal(t, 2, unfinished(m))
	assert.Equal(t, ErrExceedAccountTask, startUpload(m, "a", 3))
}

// A second upload of an object is refused as one. At the limit it ends no upload that pauses.
func TestManageModular_ARepeatedUploadEndsNoOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, vgm := configuredManager(t, gfspconfig.ParallelConfig{GlobalMaxUploadingParallel: 2, MaxUploadingParallelPerAccount: 2})
		vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
		require.NoError(t, upload(t, m, "a", 1))
		require.NoError(t, startUpload(m, "a", 2))
		time.Sleep(601 * time.Second) // the timeout of the upload
		assert.Equal(t, ErrRepeatedTask, startUpload(m, "a", 1))
		assert.Equal(t, 1, m.uploadQueue.Len())
		synctest.Wait()
	})
}

// The replicate queue is full of tasks that have timed out too often. Uploads that end at the same time all get a place.
func TestManageModular_ReplacesTheExpiredTasksOfAFullQueue(t *testing.T) {
	const uploads = 50
	synctest.Test(t, func(t *testing.T) {
		m, vgm := configuredManager(t, gfspconfig.ParallelConfig{
			GlobalMaxUploadingParallel: uploads, MaxUploadingParallelPerAccount: uploads, GlobalReplicatePieceParallel: 1,
		})
		vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
		for id := 1; id <= uploads; id++ {
			replicate := &gfsptask.GfSpReplicatePieceTask{}
			replicate.InitReplicatePieceTask(uploadOf("a", id).GetObjectInfo(), uploadOf("a", id).GetStorageParams(), 1, 1, 1, false)
			require.NoError(t, m.replicateQueue.Push(replicate))
			require.NotNil(t, m.nextTask(&rcmgr.Unlimited{}, "executor"))
		}
		require.Equal(t, m.replicateQueue.Cap(), m.replicateQueue.Len())
		time.Sleep(3 * time.Second)
		var wg sync.WaitGroup
		for id := uploads + 1; id <= 2*uploads; id++ {
			wg.Go(func() { assert.NoError(t, upload(t, m, "a", id)) })
		}
		wg.Wait()
		synctest.Wait()
		assert.Equal(t, uploads, unfinished(m))
	})
}

func TestManageModular_RetriesAReplicateTaskWithoutAnswerAboutItsGVG(t *testing.T) {
	cases := map[string]struct{ object, gvg, list, pick error }{
		"object": {object: mockErr}, "gvg": {gvg: mockErr}, "gvgs of the sp": {list: mockErr}, "another gvg": {pick: mockErr}, "all answered": {},
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			m, vgm := configuredManager(t, gfspconfig.ParallelConfig{})
			m.spID = 1
			failed := &gfsptask.GfSpReplicatePieceTask{}
			failed.InitReplicatePieceTask(uploadOf("a", 1).GetObjectInfo(), uploadOf("a", 1).GetStorageParams(), 1, 600, 3, false)
			failed.GlobalVirtualGroupId, failed.NotAvailableSpIdx = 7, 0
			require.NoError(t, m.replicateQueue.Push(failed))
			require.NotNil(t, m.nextTask(&rcmgr.Unlimited{}, "executor"))

			ctrl := gomock.NewController(t)
			con, client := consensus.NewMockConsensus(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
			m.baseApp.SetConsensus(con)
			m.baseApp.SetGfSpClient(client)
			con.EXPECT().QueryObjectInfoByID(gomock.Any(), "1").Return(&storagetypes.ObjectInfo{}, tt.object).AnyTimes()
			con.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), uint32(7)).Return(&virtualgrouptypes.GlobalVirtualGroup{SecondarySpIds: []uint32{2}}, tt.gvg).AnyTimes()
			con.EXPECT().QueryBucketInfo(gomock.Any(), gomock.Any()).Return(&storagetypes.BucketInfo{}, nil).AnyTimes()
			client.EXPECT().ListGlobalVirtualGroupsBySecondarySP(gomock.Any(), uint32(2)).Return(nil, tt.list).AnyTimes()
			vgm.EXPECT().FreezeSPAndGVGs(gomock.Any(), gomock.Any()).AnyTimes()
			vgm.EXPECT().ReleaseAllSP().AnyTimes()
			vgm.EXPECT().ForceRefreshMeta().Return(tt.pick).AnyTimes()
			vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{ID: 8}, tt.pick).AnyTimes()
			vgm.EXPECT().GenerateGlobalVirtualGroupMeta(gomock.Any(), gomock.Any()).Return(nil, tt.pick).AnyTimes()

			base := *failed.Task
			report := &gfsptask.GfSpReplicatePieceTask{Task: &base, ObjectInfo: failed.ObjectInfo, StorageParams: failed.StorageParams}
			report.SetError(mockErr)
			require.NoError(t, m.HandleReplicatePieceTask(context.Background(), report))
			wantGVG := uint32(7)
			if tt == (struct{ object, gvg, list, pick error }{}) {
				wantGVG = 8
			}
			queued := m.replicateQueue.PopByKey(failed.Key())
			require.NotNil(t, queued)
			assert.Equal(t, wantGVG, queued.(*gfsptask.GfSpReplicatePieceTask).GetGlobalVirtualGroupId())
			assert.Equal(t, int64(1), queued.GetRetry())
		})
	}
}

func TestManageModular_DispatchTaskWaitsForATask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, vgm := configuredManager(t, gfspconfig.ParallelConfig{})
		vgm.EXPECT().PickGlobalVirtualGroup(gomock.Any(), gomock.Any()).Return(&vgmgr.GlobalVirtualGroupMeta{}, nil).AnyTimes()
		start := time.Now()
		ctx, cancel := context.WithCancel(context.Background())
		got := make(chan string)
		for range 3 {
			go func() {
				task, err := m.DispatchTask(ctx, &rcmgr.Unlimited{})
				assert.NoError(t, err)
				if task == nil {
					got <- fmt.Sprint("none after ", time.Since(start))
					return
				}
				got <- fmt.Sprint(objectID(task), " after ", time.Since(start))
			}()
		}
		time.Sleep(2300 * time.Millisecond)
		require.NoError(t, upload(t, m, "a", 1))
		require.NoError(t, upload(t, m, "a", 2))
		assert.ElementsMatch(t, []string{"1 after 2.3s", "2 after 2.3s"}, []string{<-got, <-got})
		cancel()
		assert.Equal(t, "none after 2.3s", <-got)
	})
}

func TestDefaultManagerOptions_UploadQueues(t *testing.T) {
	cases := []struct {
		name                 string
		parallel             gfspconfig.ParallelConfig
		account, replicating int
	}{
		{name: "defaults", account: 20480, replicating: 40960},
		{name: "smaller queues than uploads", parallel: gfspconfig.ParallelConfig{
			GlobalMaxUploadingParallel: 3072, GlobalReplicatePieceParallel: 1024, GlobalSealObjectParallel: 1024,
		}, account: 1536, replicating: 3072},
		{name: "larger queues than uploads", parallel: gfspconfig.ParallelConfig{
			GlobalMaxUploadingParallel: 1, GlobalReplicatePieceParallel: 5, GlobalSealObjectParallel: 5,
		}, account: 1, replicating: 5},
		{name: "own limit for an account", parallel: gfspconfig.ParallelConfig{
			GlobalMaxUploadingParallel: 100, MaxUploadingParallelPerAccount: 90, GlobalReplicatePieceParallel: 1, GlobalSealObjectParallel: 1,
		}, account: 90, replicating: 100},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := configuredManager(t, tt.parallel)
			assert.Equal(t, tt.account, m.maxUploadObjectNumberPerAccount)
			assert.Equal(t, tt.replicating, m.replicateQueue.Cap())
			assert.Equal(t, tt.replicating, m.sealQueue.Cap())
		})
	}
}

func TestDefaultManagerOptions_RefusesANegativeUploadLimit(t *testing.T) {
	for name, parallel := range map[string]gfspconfig.ParallelConfig{
		"GlobalMaxUploadingParallel":     {GlobalMaxUploadingParallel: -1},
		"MaxUploadingParallelPerAccount": {MaxUploadingParallelPerAccount: -1},
		"GlobalUploadObjectParallel":     {GlobalUploadObjectParallel: -1},
	} {
		err := DefaultManagerOptions(&ManageModular{baseApp: &gfspapp.GfSpBaseApp{}}, &gfspconfig.GfSpConfig{Parallel: parallel})
		assert.ErrorContains(t, err, name)
	}
}
