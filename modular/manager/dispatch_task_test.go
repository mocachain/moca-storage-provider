package manager

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsplimit"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/rcmgr"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

// countingTask counts how often its limit is read.
type countingTask struct {
	*gfsptask.GfSpRecoverPieceTask
	reads atomic.Int64
}

func (c *countingTask) EstimateLimit() rcmgr.Limit {
	c.reads.Add(1)
	return c.GfSpRecoverPieceTask.EstimateLimit()
}

func TestManageModular_DispatchTask_OffersARefusedTaskLater(t *testing.T) {
	const segment = 16 << 20
	params := &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: segment}}
	newTask := func(id, payloadSize uint64) *gfsptask.GfSpRecoverPieceTask {
		task := &gfsptask.GfSpRecoverPieceTask{}
		task.InitRecoverPieceTask(&storagetypes.ObjectInfo{Id: sdkmath.NewUint(id), PayloadSize: payloadSize},
			params, coretask.DefaultSmallerPriority, 0, -1, segment, 50, 3)
		return task
	}
	ask := func(m *ManageModular, memory int64, wait time.Duration) coretask.Task {
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		got, err := m.DispatchTask(ctx, &gfsplimit.GfSpLimit{Memory: memory, Tasks: 1, TasksMediumPriority: 1})
		assert.NoError(t, err)
		return got
	}
	m := setup(t)
	m.recoveryQueue = gfsptqueue.NewGfSpTQueueWithLimit(t.Name(), 2)
	m.recoveryQueue.SetFilterTaskStrategy(m.FilterUploadingTask)
	large, small := &countingTask{GfSpRecoverPieceTask: newTask(1, segment)}, newTask(2, 10)
	assert.NoError(t, m.recoveryQueue.Push(large))
	assert.NoError(t, m.recoveryQueue.Push(small))

	assert.Equal(t, coretask.Task(small), ask(m, segment, time.Second), "the task behind the refused one")
	before := large.reads.Load()
	assert.Nil(t, ask(m, segment, dispatchInterval/2))
	assert.LessOrEqual(t, large.reads.Load()-before, int64(1), "looked at once while waiting")
	assert.Equal(t, coretask.Task(large), ask(m, 2*segment, time.Second), "an executor with more room")
}

func TestManageModular_HandsOutABucketMigrationCleanupAgain(t *testing.T) {
	const (
		finished = "finished"
		failed   = "failed"
		silent   = "no report"
		slow     = "reports progress after its timeout"
		older    = "finishes after the run before it failed late"

		doingState    = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_GC_DOING)
		finishedState = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED)
	)
	cases := []struct {
		name      string
		runs      []string
		wantState int
	}{
		{name: "first run finishes", runs: []string{finished}, wantState: finishedState},
		{name: "first run fails", runs: []string{failed}, wantState: doingState},
		{name: "first run stops", runs: []string{silent, finished}, wantState: finishedState},
		{name: "first run is slow", runs: []string{slow, finished}, wantState: finishedState},
		{name: "last run fails", runs: []string{silent, silent, failed}, wantState: doingState},
		{name: "all runs stop", runs: []string{silent, silent, silent}, wantState: doingState},
		{name: "second run fails during the last one", runs: []string{silent, silent, older}, wantState: finishedState},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			ctrl := gomock.NewController(t)
			m := setup(t)
			m.gcBucketMigrationQueue = gfsptqueue.NewGfSpTQueueWithLimit(t.Name(), DefaultGlobalGCBucketMigrationParallel)
			m.bucketMigrateScheduler = &BucketMigrateScheduler{manager: m}
			resources := rcmgr.NewMockResourceManager(ctrl)
			resources.EXPECT().OpenService(gomock.Any()).Return(nil, mockErr)
			m.baseApp.SetResourceManager(resources)
			assert.Equal(t, mockErr, m.Start(ctx), "sets the strategies of the queues, then stops")
			state := doingState
			db := spdb.NewMockSPDB(ctrl)
			db.EXPECT().UpdateBucketMigrationGCProgress(gomock.Any()).DoAndReturn(func(meta spdb.MigrateBucketProgressMeta) error {
				if meta.MigrateState != 0 { // the database leaves the state as it is without a new one
					state = meta.MigrateState
				}
				return nil
			}).AnyTimes()
			m.baseApp.SetGfSpDB(db)

			create := func(bucketID uint64) error {
				task := &gfsptask.GfSpGCBucketMigrationTask{}
				task.InitGCBucketMigrationTask(m.baseApp.TaskPriority(task), bucketID, m.baseApp.TaskTimeout(task, 0), m.baseApp.TaskMaxRetry(task))
				return m.HandleCreateGCBucketMigrationTask(ctx, task)
			}
			handOut := func() *gfsptask.GfSpGCBucketMigrationTask {
				if task := m.nextTask(&rcmgr.Unlimited{}, "executor"); task != nil {
					return task.(*gfsptask.GfSpGCBucketMigrationTask)
				}
				return nil
			}
			passTimeout := func() {
				m.gcBucketMigrationQueue.ScanTask(func(task coretask.Task) {
					task.SetUpdateTime(time.Now().Unix() - task.GetTimeout() - 1)
				})
			}

			assert.NoError(t, create(5))
			for i, run := range tt.runs {
				task := handOut()
				if !assert.NotNil(t, task, "run %d", i+1) {
					return
				}
				base := *task.Task
				report := &gfsptask.GfSpGCBucketMigrationTask{Task: &base, BucketId: task.BucketId}
				switch run {
				case finished:
					report.SetFinished(true)
				case failed:
					report.SetError(mockErr)
				case slow:
					passTimeout()
				case older:
					before := *task.Task
					before.Retry--
					late := &gfsptask.GfSpGCBucketMigrationTask{Task: &before, BucketId: task.BucketId}
					late.SetError(mockErr)
					assert.Equal(t, ErrCanceledTask, m.HandleGCBucketMigrationTask(ctx, late))
					report.SetFinished(true)
				}
				if run != silent {
					assert.NoError(t, m.HandleGCBucketMigrationTask(ctx, report), "run %d", i+1)
				}
				assert.Nil(t, handOut(), "handed out again before the timeout")
				passTimeout()
			}
			assert.Nil(t, handOut(), "handed out after its last run")
			assert.Equal(t, tt.wantState, state)
			assert.NoError(t, create(6), "the queue is free for the cleanup of another bucket")
		})
	}
}

// An executor reports the progress of a cleanup while the start of the next migration asks for its task.
func TestManageModular_BucketMigrationCleanupReportsWhileItsTaskIsWanted(t *testing.T) {
	const bucketID = 5
	m := setup(t)
	m.gcBucketMigrationQueue = gfsptqueue.NewGfSpTQueueWithLimit(t.Name(), 4)
	m.bucketMigrateScheduler = &BucketMigrateScheduler{manager: m}
	db := spdb.NewMockSPDB(gomock.NewController(t))
	db.EXPECT().UpdateBucketMigrationGCProgress(gomock.Any()).Return(nil).AnyTimes()
	m.baseApp.SetGfSpDB(db)
	newTask := func() *gfsptask.GfSpGCBucketMigrationTask {
		task := &gfsptask.GfSpGCBucketMigrationTask{}
		task.InitGCBucketMigrationTask(m.baseApp.TaskPriority(task), bucketID, m.baseApp.TaskTimeout(task, 0), m.baseApp.TaskMaxRetry(task))
		return task
	}
	assert.NoError(t, m.HandleCreateGCBucketMigrationTask(context.Background(), newTask()))
	assert.NotNil(t, m.nextTask(&rcmgr.Unlimited{}, "executor"))

	reported := make(chan struct{})
	go func() {
		defer close(reported)
		for range 200 {
			assert.NoError(t, m.HandleGCBucketMigrationTask(context.Background(), newTask()))
		}
	}()
	for asked := 0; ; asked++ {
		select {
		case <-reported:
			assert.Positive(t, asked)
			return
		default:
			assert.False(t, m.dropGCBucketMigrationTask(bucketID), "an executor is at work on it")
		}
	}
}

// The start of the next migration takes the task of a cleanup that no executor has: the task is not handed out meanwhile.
func TestManageModular_HandsOutNoTaskOfADroppedCleanup(t *testing.T) {
	const bucketID = 5
	m := setup(t)
	next := make(chan coretask.Task, 1)
	m.gcBucketMigrationQueue = askingQueue{TQueueOnStrategyWithLimit: gfsptqueue.NewGfSpTQueueWithLimit(t.Name(), 4), ask: func() {
		asked := make(chan struct{})
		go func() {
			next <- m.nextTask(&rcmgr.Unlimited{}, "executor")
			close(asked)
		}()
		select {
		case <-asked:
		case <-time.After(50 * time.Millisecond): // it waits for the end of the drop
		}
	}}
	task := &gfsptask.GfSpGCBucketMigrationTask{}
	task.InitGCBucketMigrationTask(m.baseApp.TaskPriority(task), bucketID, m.baseApp.TaskTimeout(task, 0), m.baseApp.TaskMaxRetry(task))
	assert.NoError(t, m.HandleCreateGCBucketMigrationTask(context.Background(), task))
	assert.True(t, m.dropGCBucketMigrationTask(bucketID))
	assert.Nil(t, <-next)
}
