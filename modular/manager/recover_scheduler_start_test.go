package manager

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdkmath "cosmossdk.io/math"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"gorm.io/gorm"
)

// All scheduler goroutines and their clock live inside the synctest bubble.
// DB reads and writes copy values to model persistence rather than pointer aliasing.
func TestRecoverGVGSchedulerStart_RetainsBatchAfterFailedRecordInsert(t *testing.T) {
	runRecoveryBatch(t, recoveryBatchCase{failures: 1})
}

type recoveryBatchCase struct {
	failures                                               int
	mixed, late, normal, cursorGetError, cursorUpdateError bool
}

func TestRecoverGVGSchedulerStart_BatchProgress(t *testing.T) {
	for name, tc := range map[string]recoveryBatchCase{
		"timeout_success":        {},
		"repeated_insert_errors": {failures: 2},
		"mixed_batch":            {failures: 2, mixed: true},
		"late_completion":        {failures: 1, late: true},
		"normal_completion":      {normal: true},
		"cursor_read_error":      {cursorGetError: true},
		"cursor_write_error":     {cursorUpdateError: true},
	} {
		t.Run(name, func(t *testing.T) { runRecoveryBatch(t, tc) })
	}
}

// The first read of the progress fails.
func TestRecoverGVGSchedulerStart_ReadsTheProgressAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := setup(t)
		ctrl := gomock.NewController(t)
		db, client := spdb.NewMockSPDB(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
		m.baseApp.SetGfSpDB(db)
		m.baseApp.SetGfSpClient(client)
		failed := db.EXPECT().GetRecoverGVGStats(uint32(1)).Return(nil, errors.New("database unavailable"))
		db.EXPECT().GetRecoverGVGStats(uint32(1)).Return(&spdb.RecoverGVGStats{VirtualGroupID: 1, Limit: 10}, nil).After(failed)
		client.EXPECT().ListObjectsInGVG(gomock.Any(), uint32(1), uint64(0), uint32(10)).Return(nil, nil)
		db.EXPECT().UpdateRecoverGVGStats(&spdb.RecoverGVGStats{VirtualGroupID: 1, Limit: 10, Status: spdb.Processed}).Return(nil)
		NewRecoverGVGScheduler(m, 1, 0).Start()
	})
}

func runRecoveryBatch(t *testing.T, tc recoveryBatchCase) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		m := setup(t)
		ctrl := gomock.NewController(t)
		db := spdb.NewMockSPDB(ctrl)
		con := consensus.NewMockConsensus(ctrl)
		client := gfspclient.NewMockGfSpClientAPI(ctrl)
		m.baseApp.SetGfSpDB(db)
		m.baseApp.SetConsensus(con)
		m.baseApp.SetGfSpClient(client)
		m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit("recovery", 10)
		m.recoverObjectStats = NewObjectsSegmentsStats()
		params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 10}}
		con.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), int64(7)).Return(params, nil).AnyTimes()
		persisted := spdb.RecoverGVGStats{VirtualGroupID: 1, StartAfter: 10, NextStartAfter: 100, Limit: 10, Status: spdb.Processing}
		cursorGetFailed, cursorUpdateFailed := false, false
		started := time.Now()
		db.EXPECT().GetRecoverGVGStats(uint32(1)).DoAndReturn(func(uint32) (*spdb.RecoverGVGStats, error) {
			if tc.cursorGetError && !cursorGetFailed && time.Since(started) >= 140*time.Second {
				cursorGetFailed = true
				return nil, errors.New("cursor read failed")
			}
			copy := persisted
			return &copy, nil
		}).AnyTimes()
		db.EXPECT().UpdateRecoverGVGStats(gomock.Any()).DoAndReturn(func(stats *spdb.RecoverGVGStats) error {
			if tc.cursorUpdateError && !cursorUpdateFailed {
				cursorUpdateFailed = true
				return errors.New("cursor write failed")
			}
			persisted = *stats
			return nil
		}).AnyTimes()
		var cursors []uint64
		client.EXPECT().ListObjectsInGVG(gomock.Any(), uint32(1), gomock.Any(), uint32(10)).DoAndReturn(func(_ context.Context, _ uint32, cursor uint64, _ uint32, _ ...grpc.DialOption) ([]*metadatatypes.ObjectDetails, error) {
			cursors = append(cursors, cursor)
			if cursor == 100 {
				return nil, nil
			}
			objects := []*metadatatypes.ObjectDetails{{Object: &metadatatypes.Object{ObjectInfo: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(100), Version: 2, PayloadSize: 1, UpdatedAt: 7}}, Gvg: &virtualgrouptypes.GlobalVirtualGroup{Id: 1}}}
			if tc.mixed {
				objects = append([]*metadatatypes.ObjectDetails{{Object: &metadatatypes.Object{ObjectInfo: &storagetypes.ObjectInfo{Id: sdkmath.NewUint(99), Version: 2, PayloadSize: 1, UpdatedAt: 7}}, Gvg: &virtualgrouptypes.GlobalVirtualGroup{Id: 1}}}, objects...)
			}
			return objects, nil
		}).AnyTimes()
		inserts := 0
		inserted := make(map[uint64]bool)
		db.EXPECT().InsertRecoverFailedObject(gomock.Any()).DoAndReturn(func(o *spdb.RecoverFailedObject) error {
			assert.Equal(t, uint32(1), o.VirtualGroupID)
			assert.Equal(t, int32(0), o.RedundancyIndex)
			if o.ObjectID == 100 {
				inserts++
			}
			if o.ObjectID == 100 && (inserts <= tc.failures || tc.late) {
				return errors.New("temporary database failure")
			}
			inserted[o.ObjectID] = true
			return nil
		}).AnyTimes()
		scheduler := &RecoverGVGScheduler{manager: m, gvgID: 1, currentBatchObjectIDs: make(map[objectVersion]struct{})}
		done := make(chan struct{})
		go func() { scheduler.Start(); close(done) }()
		synctest.Wait()
		complete := func(version int64) {
			task := &gfsptask.GfSpRecoverPieceTask{}
			info := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(100), Version: version, PayloadSize: 1}
			task.InitRecoverPieceTask(info, params, coretask.DefaultSmallerPriority, 0, 0, 10, MaxRecoveryTime, maxRecoveryRetry)
			task.SetBySuccessorSP(true)
			task.SetRecoverDone()
			assert.NoError(t, m.HandleRecoverPieceTask(context.Background(), task))
		}
		// Listing occurs at 10s; exactly 120s of monitoring must not time out.
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if tc.normal {
			complete(2)
		}
		time.Sleep(120 * time.Second)
		synctest.Wait()
		assert.Zero(t, inserts)
		if !tc.normal {
			assert.Equal(t, uint64(10), persisted.StartAfter)
			assert.Equal(t, []uint64{10}, cursors)
		}
		for i := 0; i < tc.failures; i++ {
			time.Sleep(10 * time.Second)
			synctest.Wait()
			assert.Equal(t, i+1, inserts)
			assert.Equal(t, uint64(10), persisted.StartAfter, "insert failure must retain the persisted cursor")
			assert.Equal(t, []uint64{10}, cursors, "must not list a subsequent batch after an insert failure")
		}
		if tc.late {
			complete(3) // An old/different version must not complete the current batch.
			time.Sleep(10 * time.Second)
			synctest.Wait()
			assert.Equal(t, uint64(10), persisted.StartAfter)
			// Keep the next timeout insert failing to observe version isolation.
			complete(2)
		}
		if tc.cursorGetError || tc.cursorUpdateError {
			time.Sleep(10 * time.Second)
			synctest.Wait()
			assert.Equal(t, uint64(10), persisted.StartAfter)
			assert.Equal(t, []uint64{10}, cursors)
		}
		time.Sleep(30 * time.Second)
		synctest.Wait()
		assert.Equal(t, uint64(100), persisted.StartAfter)
		assert.Equal(t, []uint64{10, 100}, cursors)
		if tc.late {
			assert.Equal(t, 2, inserts)
		}
		if tc.normal {
			assert.Empty(t, inserted)
		} else if !tc.late {
			assert.True(t, inserted[100])
			if !tc.cursorGetError && !tc.cursorUpdateError {
				assert.Equal(t, tc.failures+1, inserts)
			}
			if tc.mixed {
				assert.True(t, inserted[99])
			}
		}
		<-done
	})
}

func TestRecoverFailedObjectSchedulerStart_DoesNotBurnRetryOnEnqueueFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		enqueueErr error
		tried      bool // the first pass starts a try, and the second one finds it over without a new record
	}{
		"ordinary_error":    {enqueueErr: errors.New("queue unavailable"), tried: true},
		"queue_full":        {enqueueErr: gfsptqueue.ErrTaskQueueExceed, tried: true},
		"still_queued":      {},
		"already_recovered": {tried: true},
		"checksum_error":    {enqueueErr: errors.New("checksum query failed")},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := setup(t)
				ctrl := gomock.NewController(t)
				db := spdb.NewMockSPDB(ctrl)
				con := consensus.NewMockConsensus(ctrl)
				client := gfspclient.NewMockGfSpClientAPI(ctrl)
				queue := taskqueue.NewMockTQueueOnStrategyWithLimit(ctrl)
				m.baseApp.SetGfSpDB(db)
				m.baseApp.SetConsensus(con)
				m.baseApp.SetGfSpClient(client)
				m.recoveryQueue = queue
				m.recoverObjectStats = NewObjectsSegmentsStats()
				con.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), int64(7)).Return(&storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 10}}, nil).AnyTimes()
				completeSwapIn := reservedSwapIn(con, db, 1)
				persisted := spdb.RecoverFailedObject{ObjectID: 100, VirtualGroupID: 1, RetryTime: 2}
				db.EXPECT().GetRecoverFailedObjects([]uint32{1}, uint32(maxRecoveryRetry-1), uint32(recoverBatchSize)).DoAndReturn(func([]uint32, uint32, uint32) ([]*spdb.RecoverFailedObject, error) {
					copy := persisted
					return []*spdb.RecoverFailedObject{&copy}, nil
				}).Times(2)
				con.EXPECT().QueryObjectInfoByID(gomock.Any(), "100").Return(&storagetypes.ObjectInfo{Id: sdkmath.NewUint(100), Version: 2, PayloadSize: 11, UpdatedAt: 7}, nil).Times(2)
				round, reads := 0, 2
				if name == "still_queued" {
					reads = 1 // after the last try has ended
				}
				db.EXPECT().GetObjectIntegrity(uint64(100), int32(0)).DoAndReturn(func(uint64, int32) (*spdb.IntegrityMeta, error) {
					round++
					return nil, gorm.ErrRecordNotFound
				}).Times(2)
				db.EXPECT().ListReplicatePieceSegments(uint64(100), int32(0), int64(2)).DoAndReturn(func(uint64, int32, int64) ([]uint32, error) {
					if name == "checksum_error" && round == 1 {
						return nil, tc.enqueueErr
					}
					if name == "already_recovered" {
						return []uint32{0, 1}, nil
					}
					return nil, nil
				}).Times(reads)
				queue.EXPECT().Has(gomock.Any()).DoAndReturn(func(key coretask.TKey) bool {
					second := &gfsptask.GfSpRecoverPieceTask{}
					second.InitRecoverPieceTask(&storagetypes.ObjectInfo{Id: sdkmath.NewUint(100)}, &storagetypes.Params{}, 0, 1, 0, 0, 0, 0)
					return name == "still_queued" && round == 1 && key == second.Key()
				}).AnyTimes()
				if name == "already_recovered" {
					queue.EXPECT().Push(gomock.Any()).DoAndReturn(func(task coretask.Task) error {
						assert.Equal(t, uint32(1), task.(coretask.RecoveryPieceTask).GetSegmentIdx(), "only the last segment is recovered again")
						return nil
					}).Times(2)
				} else {
					queue.EXPECT().Push(gomock.Any()).DoAndReturn(func(task coretask.Task) error {
						if task.(coretask.RecoveryPieceTask).GetSegmentIdx() == 1 && round == 1 {
							return tc.enqueueErr
						}
						return nil
					}).AnyTimes()
				}
				updates := 0
				db.EXPECT().UpdateRecoverFailedObject(gomock.Any()).DoAndReturn(func(o *spdb.RecoverFailedObject) error { updates++; persisted = *o; return nil }).AnyTimes()
				done := make(chan struct{})
				go func() { (&RecoverFailedObjectScheduler{manager: m, gvgID: 1}).Start(); close(done) }()
				synctest.Wait()
				time.Sleep(20 * time.Second)
				synctest.Wait()
				assert.Zero(t, updates, "partial enqueue or checksum failure must not consume an object retry")
				assert.Equal(t, 2, persisted.RetryTime)
				time.Sleep(20 * time.Second)
				synctest.Wait()
				if tc.tried {
					assert.Equal(t, 1, updates)
					assert.Equal(t, 3, persisted.RetryTime)
				} else {
					assert.Zero(t, updates)
					assert.Equal(t, 2, persisted.RetryTime)
				}
				completeSwapIn()
				time.Sleep(20 * time.Second)
				synctest.Wait()
				<-done
			})
		})
	}
}

// No segment of the three objects can be recovered, and no task gets an answer. The first object does not fit into the
// queue. The manager hands out one task a second and an executor asks for one every ask seconds.
func TestRecoverFailedObjectSchedulerStart_EndsTheTriesOfEveryObject(t *testing.T) {
	const allRuns = maxRecoveryRetry * maxRecoveryRetry
	cases := []struct {
		name  string
		ask   int
		sizes map[uint64]uint64
	}{
		{name: "an executor is always free", ask: 1, sizes: map[uint64]uint64{100: 400, 101: 10, 102: 250}},
		{name: "every executor is busy for longer than a check", ask: 60, sizes: map[uint64]uint64{101: 10}},
		{name: "more tasks than the executors can take", ask: 7, sizes: map[uint64]uint64{101: 10, 102: 250}},
		{name: "no executor asks", sizes: map[uint64]uint64{101: 10, 102: 250}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m := setup(t)
				ctrl := gomock.NewController(t)
				db, con := spdb.NewMockSPDB(ctrl), consensus.NewMockConsensus(ctrl)
				m.baseApp.SetGfSpDB(db)
				m.baseApp.SetConsensus(con)
				m.recoverObjectStats = NewObjectsSegmentsStats()
				m.taskCh = make(chan coretask.Task, 100)
				m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit("recovery", 30)
				m.recoveryQueue.SetRetireTaskStrategy(m.GCRecoverQueue)
				m.recoveryQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
				con.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), gomock.Any()).Return(&storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 10}}, nil).AnyTimes()
				con.EXPECT().QueryObjectInfoByID(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id string) (*storagetypes.ObjectInfo, error) {
					objectID := sdkmath.NewUintFromString(id)
					return &storagetypes.ObjectInfo{Id: objectID, PayloadSize: tt.sizes[objectID.Uint64()]}, nil
				}).AnyTimes()
				completeSwapIn := reservedSwapIn(con, db, 1)

				var mu sync.Mutex
				retries, runs := map[uint64]int{}, map[string]int{}
				db.EXPECT().GetRecoverFailedObjects([]uint32{1}, gomock.Any(), gomock.Any()).DoAndReturn(func(_ []uint32, retry, _ uint32) (failed []*spdb.RecoverFailedObject, err error) {
					mu.Lock()
					defer mu.Unlock()
					for _, id := range slices.Sorted(maps.Keys(tt.sizes)) {
						if retries[id] <= int(retry) {
							failed = append(failed, &spdb.RecoverFailedObject{ObjectID: id, VirtualGroupID: 1, RetryTime: retries[id]})
						}
					}
					return failed, nil
				}).AnyTimes()
				db.EXPECT().UpdateRecoverFailedObject(gomock.Any()).DoAndReturn(func(o *spdb.RecoverFailedObject) error {
					mu.Lock()
					defer mu.Unlock()
					retries[o.ObjectID] = o.RetryTime
					if o.RetryTime == maxRecoveryRetry {
						assert.Equal(t, allRuns, runs[firstSegmentKey(o.ObjectID)], "runs of the first segment of object %d when it is given up", o.ObjectID)
					}
					return nil
				}).AnyTimes()
				db.EXPECT().GetObjectIntegrity(gomock.Any(), int32(0)).Return(nil, gorm.ErrRecordNotFound).AnyTimes()
				db.EXPECT().ListReplicatePieceSegments(gomock.Any(), int32(0), int64(0)).Return(nil, nil).AnyTimes()

				done := make(chan struct{})
				go func() { NewRecoverFailedObjectScheduler(m, 0, 1, new(atomic.Uint64)).Start(); close(done) }()
				for second := 1; second <= 6*3600; second++ {
					time.Sleep(time.Second)
					m.backUpTask()
					assert.LessOrEqual(t, m.recoveryQueueLen(), m.recoveryQueue.Cap())
					if tt.ask == 0 || second%tt.ask != 0 || len(m.taskCh) == 0 {
						continue
					}
					task, err := m.DispatchTask(context.Background(), &rcmgr.Unlimited{})
					assert.NoError(t, err)
					mu.Lock()
					runs[task.Key().String()]++
					mu.Unlock()
				}
				completeSwapIn()
				<-done

				if tt.ask == 0 {
					assert.Empty(t, retries, "nothing was tried")
					assert.Equal(t, 26, m.recoveryQueueLen(), "one task for each segment")
					return
				}
				for id := range tt.sizes {
					assert.Equal(t, maxRecoveryRetry, retries[id], "object %d", id)
				}
				for key, times := range runs {
					assert.LessOrEqual(t, times, allRuns, key)
				}
			})
		})
	}
}

func firstSegmentKey(objectID uint64) string {
	return gfsptask.GfSpRecoverPieceTaskKey("", "", sdkmath.NewUint(objectID).String(), 0, 0).String()
}

// A task that is handed out keeps its key and its place in the recovery queue until it is back.
func TestManageModular_RecoveryTaskKeepsItsPlace(t *testing.T) {
	newTask := newRecoveryTask
	m := setup(t)
	m.taskCh = make(chan coretask.Task, 2)
	m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit("recovery", 2)
	m.recoveryQueue.SetRetireTaskStrategy(m.GCRecoverQueue)
	m.recoveryQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
	ctx, first, second := context.Background(), newTask(1), newTask(2)
	assert.NoError(t, m.recoveryQueuePush(first))
	m.backUpTask()

	assert.Len(t, m.taskCh, 1)
	assert.True(t, m.TaskRecovering(ctx, first))
	assert.Equal(t, 1, m.recoveryQueueLen())
	assert.Equal(t, gfsptqueue.ErrTaskRepeated, m.recoveryQueuePush(newTask(1)))
	assert.NoError(t, m.recoveryQueuePush(second))
	assert.Equal(t, gfsptqueue.ErrTaskQueueExceed, m.recoveryQueuePush(newTask(3)))

	got, err := m.DispatchTask(ctx, &rcmgr.Unlimited{})
	assert.NoError(t, err)
	assert.Equal(t, coretask.Task(first), got)
	assert.True(t, m.recoveryQueue.Has(first.Key()), "back in the queue while it runs")
	assert.Equal(t, 2, m.recoveryQueueLen())

	failed := newTask(1)
	failed.SetError(mockErr)
	assert.NoError(t, m.HandleRecoverPieceTask(ctx, failed))
	assert.True(t, m.TaskRecovering(ctx, first), "waits for its next run")
	first.SetRetry(maxRecoveryRetry)
	assert.True(t, m.TaskRecovering(ctx, first), "its last run has not ended")
	assert.NoError(t, m.HandleRecoverPieceTask(ctx, failed))
	assert.False(t, m.TaskRecovering(ctx, first), "its last run failed")
	assert.Equal(t, ErrCanceledTask, m.HandleRecoverPieceTask(ctx, failed))
}

func newRecoveryTask(objectID uint64) *gfsptask.GfSpRecoverPieceTask {
	task := &gfsptask.GfSpRecoverPieceTask{}
	task.InitRecoverPieceTask(&storagetypes.ObjectInfo{Id: sdkmath.NewUint(objectID), ObjectName: fmt.Sprintf("object%d", objectID), PayloadSize: 10},
		&storagetypes.Params{}, coretask.DefaultSmallerPriority, 0, 0, 10, MaxRecoveryTime, maxRecoveryRetry)
	return task
}

// The object of each recovery task without another run is noted as failed, also if many executors report at the same
// time, while the queue retires tasks that got no answer and while the list is read.
func TestManageModular_NotesEveryFailedRecovery(t *testing.T) {
	const tasks = 400
	m, ctx := setup(t), context.Background()
	m.recoveryTaskMap = make(map[string]string)
	m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit("recovery", tasks)
	m.recoveryQueue.SetRetireTaskStrategy(m.GCRecoverQueue)
	m.recoveryQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
	var want []string
	for id := range uint64(tasks) {
		task := newRecoveryTask(id)
		want = append(want, task.GetObjectInfo().GetObjectName())
		assert.NoError(t, m.HandleRecoverPieceTask(ctx, task))
		task.SetRetry(maxRecoveryRetry)
		if id%2 == 1 { // no answer
			task.SetUpdateTime(time.Now().Unix() - MaxRecoveryTime - 1)
		}
	}
	_, _, _, _, _, _, running, noted := m.QueryTasksStats(ctx)
	assert.Equal(t, tasks, running)
	assert.Empty(t, noted)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for id := range uint64(tasks) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if id%2 == 1 {
				assert.False(t, m.recoveryQueueHas(newRecoveryTask(id).Key()))
				return
			}
			failed := newRecoveryTask(id)
			failed.SetError(mockErr)
			assert.NoError(t, m.HandleRecoverPieceTask(ctx, failed))
			m.QueryTasksStats(ctx)
		}()
	}
	close(start)
	wg.Wait()
	_, _, _, _, _, _, running, noted = m.QueryTasksStats(ctx)
	assert.Zero(t, running)
	assert.ElementsMatch(t, want, noted)

	assert.Empty(t, m.ResetRecoveryFailedList(ctx))
	_, _, _, _, _, _, _, left := m.QueryTasksStats(ctx)
	assert.Empty(t, left)
	assert.ElementsMatch(t, want, noted, "a list that was read stays as it is")
}

// reservedSwapIn makes the secondary slot of the GVG read as reserved by this SP and not yet recovered.
// After the returned function is called it reads as swapped in, and its record is gone once the chain was asked.
func reservedSwapIn(con *consensus.MockConsensus, db *spdb.MockSPDB, gvgID uint32) (complete func()) {
	var completed, noticed atomic.Bool
	con.EXPECT().QuerySwapInInfo(gomock.Any(), uint32(0), gvgID).DoAndReturn(func(context.Context, uint32, uint32) (*virtualgrouptypes.SwapInInfo, error) {
		if completed.Load() {
			noticed.Store(true)
			return nil, errors.New("swap in info not exist")
		}
		return &virtualgrouptypes.SwapInInfo{SuccessorSpId: 1}, nil
	}).AnyTimes()
	con.EXPECT().QueryGlobalVirtualGroup(gomock.Any(), gvgID).Return(&virtualgrouptypes.GlobalVirtualGroup{Id: gvgID, SecondarySpIds: []uint32{1}}, nil).AnyTimes()
	db.EXPECT().GetRecoverGVGStats(gvgID).Return(&spdb.RecoverGVGStats{VirtualGroupID: gvgID}, nil).AnyTimes()
	db.EXPECT().ListRecoverGVGStats().DoAndReturn(func() ([]*spdb.RecoverGVGStats, error) {
		if noticed.Load() {
			return nil, nil
		}
		return []*spdb.RecoverGVGStats{{VirtualGroupID: gvgID}}, nil
	}).AnyTimes()
	return func() { completed.Store(true) }
}
