package manager

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

func newSubscribeScheduler(t *testing.T) (*BucketMigrateScheduler, *spdb.MockSPDB, *gfspclient.MockGfSpClientAPI) {
	ctrl := gomock.NewController(t)
	db, client := spdb.NewMockSPDB(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
	m := setup(t)
	m.gcBucketMigrationQueue = gfsptqueue.NewGfSpTQueueWithLimit(t.Name(), DefaultGlobalGCBucketMigrationParallel)
	m.baseApp.SetGfSpDB(db)
	m.baseApp.SetGfSpClient(client)
	return &BucketMigrateScheduler{
		manager: m, selfSP: &sptypes.StorageProvider{Id: 3}, lastSubscribedBlockHeight: 100, lastSubscribedBlockHeightGC: 40,
	}, db, client
}

// The gc of each bucket that has moved away since the last round is saved as started. A round that cannot be saved is
// repeated.
func TestBucketMigrateScheduler_GCCompletedMigrations(t *testing.T) {
	s, db, client := newSubscribeScheduler(t)
	moved := []gfspclient.CompletedMigration{{BucketID: 7, Block: 50}, {BucketID: 8, Block: 60}}

	// neither round is saved
	client.EXPECT().ListCompleteMigrationBucketEvents(gomock.Any(), uint64(41), uint32(3)).Return(moved, uint64(900), nil).Times(3)
	db.EXPECT().StartBucketMigrationGC(uint64(7), uint64(50)).Return(false, mockErr)
	require.ErrorIs(t, s.gcCompletedMigrations(t.Context()), mockErr)
	db.EXPECT().StartBucketMigrationGC(uint64(7), uint64(50)).Return(true, nil).Times(2)
	db.EXPECT().StartBucketMigrationGC(uint64(8), uint64(60)).Return(true, nil).Times(2)
	db.EXPECT().UpdateBucketMigrateGCSubscribeProgress(uint64(900)).Return(mockErr)
	require.ErrorIs(t, s.gcCompletedMigrations(t.Context()), mockErr)
	require.Equal(t, uint64(40), s.lastSubscribedBlockHeightGC)
	db.EXPECT().UpdateBucketMigrateGCSubscribeProgress(uint64(900)).Return(nil)
	require.NoError(t, s.gcCompletedMigrations(t.Context()))

	// the next round starts after the last block
	client.EXPECT().ListCompleteMigrationBucketEvents(gomock.Any(), uint64(901), uint32(3)).Return(nil, uint64(0), mockErr)
	require.ErrorIs(t, s.gcCompletedMigrations(t.Context()), mockErr)
	require.Equal(t, uint64(900), s.lastSubscribedBlockHeightGC)
}

// Each bucket whose gc is saved as started gets a task, one after another because the queue holds one, and again when
// its task has failed for the last time or could not be made. A bucket that is migrating waits, a deleted one is done.
func TestBucketMigrateScheduler_PushGCTasks(t *testing.T) {
	const gcDoing, gone, moving = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SRC_SP_GC_DOING), uint64(5), uint64(6)
	s, db, client := newSubscribeScheduler(t)
	chain := consensus.NewMockConsensus(gomock.NewController(t))
	s.manager.baseApp.SetConsensus(chain)
	status := map[uint64]storagetypes.BucketStatus{moving: storagetypes.BUCKET_STATUS_MIGRATING, 7: storagetypes.BUCKET_STATUS_CREATED, 8: storagetypes.BUCKET_STATUS_CREATED}
	waiting := []uint64{8, moving, gone, 7}
	db.EXPECT().ListBucketMigrationToConfirm(gomock.Any()).DoAndReturn(func([]int) (records []*spdb.MigrateBucketProgressMeta, _ error) {
		for _, bucketID := range waiting {
			records = append(records, &spdb.MigrateBucketProgressMeta{BucketID: bucketID, MigrateState: gcDoing})
		}
		return records, nil
	}).AnyTimes()
	var chainErr error
	chain.EXPECT().QueryBucketInfoById(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, bucketID uint64) (*storagetypes.BucketInfo, error) {
		if chainErr != nil {
			return nil, chainErr
		}
		if bucketID == gone {
			return nil, storagetypes.ErrNoSuchBucket
		}
		return &storagetypes.BucketInfo{BucketStatus: status[bucketID]}, nil
	}).AnyTimes()
	db.EXPECT().UpdateBucketMigrationGCProgress(spdb.MigrateBucketProgressMeta{
		BucketID: gone, MigrateState: int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED),
	}).DoAndReturn(func(spdb.MigrateBucketProgressMeta) error {
		waiting = slices.DeleteFunc(waiting, func(bucketID uint64) bool { return bucketID == gone })
		return nil
	}).Times(1)
	next := func() coretask.TKey {
		var keys []coretask.TKey
		s.manager.gcBucketMigrationQueue.ScanTask(func(task coretask.Task) { keys = append(keys, task.Key()) })
		require.Len(t, keys, 1)
		s.manager.gcBucketMigrationQueue.PopByKey(keys[0])
		return keys[0]
	}

	chainErr = mockErr
	require.ErrorIs(t, s.pushGCTasks(t.Context()), mockErr, "no answer from the chain")
	require.Len(t, waiting, 4)
	chainErr = nil
	client.EXPECT().GetBucketSize(gomock.Any(), gomock.Any()).Return("", mockErr).Times(2)
	require.ErrorIs(t, s.pushGCTasks(t.Context()), mockErr, "no task can be made")
	require.Zero(t, s.manager.gcBucketMigrationQueue.Len())

	client.EXPECT().GetBucketSize(gomock.Any(), gomock.Any()).Return("100", nil).AnyTimes()
	for i, want := range []uint64{7, 8, 7, 8} {
		require.NoError(t, s.pushGCTasks(t.Context()))
		require.NoError(t, s.pushGCTasks(t.Context()), "the queue is full")
		require.Equal(t, gfsptask.GfSpGCBucketMigrationTaskKey(want), next(), "turn %d", i+1)
	}
	status[moving] = storagetypes.BUCKET_STATUS_CREATED
	require.NoError(t, s.pushGCTasks(t.Context()))
	require.Equal(t, gfsptask.GfSpGCBucketMigrationTaskKey(moving), next(), "its migration has ended")

	waiting = nil
	require.NoError(t, s.pushGCTasks(t.Context()))
	require.Zero(t, s.manager.gcBucketMigrationQueue.Len())
}

// After a failed run the gc of a bucket waits for the timeout of its task, and the queue is free for the other buckets.
func TestBucketMigrateScheduler_PushGCTasksAfterAFailedRun(t *testing.T) {
	s, db, client := newSubscribeScheduler(t)
	s.manager.bucketMigrateScheduler = s
	chain := consensus.NewMockConsensus(gomock.NewController(t))
	s.manager.baseApp.SetConsensus(chain)
	chain.EXPECT().QueryBucketInfoById(gomock.Any(), gomock.Any()).Return(&storagetypes.BucketInfo{BucketStatus: storagetypes.BUCKET_STATUS_CREATED}, nil).AnyTimes()
	client.EXPECT().GetBucketSize(gomock.Any(), gomock.Any()).Return("100", nil).AnyTimes()
	db.EXPECT().ListBucketMigrationToConfirm(gomock.Any()).Return([]*spdb.MigrateBucketProgressMeta{{BucketID: 7}, {BucketID: 8}}, nil).AnyTimes()
	var saved spdb.MigrateBucketProgressMeta
	db.EXPECT().UpdateBucketMigrationGCProgress(gomock.Any()).DoAndReturn(func(progress spdb.MigrateBucketProgressMeta) error {
		saved = progress
		return nil
	}).AnyTimes()
	queued := func() (task *gfsptask.GfSpGCBucketMigrationTask) {
		s.manager.gcBucketMigrationQueue.ScanTask(func(qTask coretask.Task) { task = qTask.(*gfsptask.GfSpGCBucketMigrationTask) })
		return task
	}
	run := func(bucketID uint64, err error, wait time.Duration) {
		t.Helper()
		require.NoError(t, s.pushGCTasks(t.Context()))
		require.Equal(t, 1, s.manager.gcBucketMigrationQueue.Len())
		task := queued()
		require.Equal(t, bucketID, task.GetBucketId())
		base := *task.Task
		report := &gfsptask.GfSpGCBucketMigrationTask{Task: &base, BucketId: bucketID}
		report.LastGcObjectId = 90
		require.NoError(t, s.manager.HandleGCBucketMigrationTask(t.Context(), report))
		require.Equal(t, spdb.MigrateBucketProgressMeta{BucketID: bucketID, LastGcObjectID: 90}, saved, "the state is left as it is")
		if report.SetError(err); err == nil {
			report.SetFinished(true)
		}
		before := time.Now()
		require.NoError(t, s.manager.HandleGCBucketMigrationTask(t.Context(), report))
		if err == nil {
			require.Equal(t, int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED), saved.MigrateState)
			require.NotContains(t, s.gcPostponed, bucketID)
			return
		}
		require.WithinRange(t, s.gcPostponed[bucketID].until, before.Add(wait), time.Now().Add(wait))
		require.NoError(t, s.pushGCTasks(t.Context()))
		if next := queued(); next != nil {
			require.NotEqual(t, bucketID, next.GetBucketId(), "it waits")
		}
	}
	waited := func(bucketID uint64) {
		postponed := s.gcPostponed[bucketID]
		postponed.until = time.Now()
		s.gcPostponed[bucketID] = postponed
	}

	first := time.Duration(s.manager.baseApp.TaskTimeout(&gfsptask.GfSpGCBucketMigrationTask{}, 0)) * time.Second
	require.Greater(t, first, 10*time.Minute)
	run(7, mockErr, first)
	run(8, mockErr, first)
	require.Zero(t, s.manager.gcBucketMigrationQueue.Len(), "both wait")
	// the wait grows with each failed run in a row
	for wait := 2 * first; wait < 24*time.Hour; wait *= 2 {
		waited(7)
		run(7, mockErr, wait)
	}
	for range 2 {
		waited(7)
		run(7, mockErr, 24*time.Hour)
	}
	waited(7)
	run(7, nil, 0)
	run(7, mockErr, first)
}

// A bucket that has moved away and has a migration back to this sp since is not cleaned up. While that migration has
// ended on the chain and not yet here, the round is repeated.
func TestBucketMigrateScheduler_GCCompletedMigrationsOfABucketThatComesBack(t *testing.T) {
	s, db, client := newSubscribeScheduler(t)
	chain := consensus.NewMockConsensus(gomock.NewController(t))
	s.manager.baseApp.SetConsensus(chain)
	client.EXPECT().ListCompleteMigrationBucketEvents(gomock.Any(), uint64(41), uint32(3)).Return(
		[]gfspclient.CompletedMigration{{BucketID: 7, Block: 50}, {BucketID: 8, Block: 60}}, uint64(900), nil).Times(3)
	db.EXPECT().StartBucketMigrationGC(uint64(7), uint64(50)).Return(false, nil).Times(3)

	chain.EXPECT().QueryBucketInfoById(gomock.Any(), uint64(7)).Return(nil, mockErr)
	require.ErrorIs(t, s.gcCompletedMigrations(t.Context()), mockErr)

	chain.EXPECT().QueryBucketInfoById(gomock.Any(), uint64(7)).Return(&storagetypes.BucketInfo{BucketStatus: storagetypes.BUCKET_STATUS_CREATED}, nil)
	require.Error(t, s.gcCompletedMigrations(t.Context()))
	require.Equal(t, uint64(40), s.lastSubscribedBlockHeightGC)

	chain.EXPECT().QueryBucketInfoById(gomock.Any(), uint64(7)).Return(&storagetypes.BucketInfo{BucketStatus: storagetypes.BUCKET_STATUS_MIGRATING}, nil)
	db.EXPECT().StartBucketMigrationGC(uint64(8), uint64(60)).Return(true, nil)
	db.EXPECT().UpdateBucketMigrateGCSubscribeProgress(uint64(900)).Return(nil)
	require.NoError(t, s.gcCompletedMigrations(t.Context()))
	require.Equal(t, uint64(900), s.lastSubscribedBlockHeightGC)
}

// The index lists every migration to this sp that was ever cancelled or rejected. Only the ones that are open here are
// looked at again.
func TestBucketMigrateScheduler_FollowMigrationsPassesOverEndedOnes(t *testing.T) {
	s, db, client := newSubscribeScheduler(t)
	var listed []*metadatatypes.ListMigrateBucketEvents
	for id := range uint64(6) {
		events := &metadatatypes.ListMigrateBucketEvents{Event: &storagetypes.EventMigrationBucket{BucketId: sdkmath.NewUint(id)}}
		if id%2 == 0 {
			events.CancelEvent = &storagetypes.EventCancelMigrationBucket{BucketId: sdkmath.NewUint(id)}
		} else {
			events.RejectEvent = &storagetypes.EventRejectMigrateBucket{BucketId: sdkmath.NewUint(id)}
		}
		listed = append(listed, events)
	}
	client.EXPECT().ListMigrateBucketEventsUntilLatest(gomock.Any(), uint64(101), uint32(3)).Return(listed, uint64(5000), nil).Times(2)

	db.EXPECT().ListBucketMigrationToConfirm(gomock.Any()).Return(nil, mockErr)
	require.ErrorIs(t, s.followMigrations(t.Context()), mockErr)
	require.Equal(t, uint64(100), s.lastSubscribedBlockHeight)

	waitCancel := int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE)
	doing := int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DOING)
	db.EXPECT().ListBucketMigrationToConfirm(gomock.Any()).DoAndReturn(func(states []int) (records []*spdb.MigrateBucketProgressMeta, err error) {
		for id, state := range map[uint64]int{2: waitCancel, 5: doing} {
			if slices.Contains(states, state) {
				records = append(records, &spdb.MigrateBucketProgressMeta{BucketID: id, MigrateState: state})
			}
		}
		return records, nil
	}).Times(2)
	// each of the two is ended as far as its state is read
	db.EXPECT().QueryMigrateBucketState(uint64(2)).Return(0, mockErr)
	db.EXPECT().QueryMigrateBucketState(uint64(5)).Return(0, mockErr)
	db.EXPECT().UpdateBucketMigrateSubscribeProgress(uint64(5000)).Return(nil)
	require.NoError(t, s.followMigrations(t.Context()))
}

// The migrations to this sp are followed up to the latest block in the index.
func TestBucketMigrateScheduler_FollowMigrations(t *testing.T) {
	s, db, client := newSubscribeScheduler(t)
	db.EXPECT().ListBucketMigrationToConfirm(gomock.Any()).Return(nil, nil).AnyTimes()
	client.EXPECT().ListMigrateBucketEventsUntilLatest(gomock.Any(), uint64(101), uint32(3)).Return([]*metadatatypes.ListMigrateBucketEvents{}, uint64(5000), nil)
	db.EXPECT().UpdateBucketMigrateSubscribeProgress(uint64(5000)).Return(nil)
	require.NoError(t, s.followMigrations(t.Context()))

	client.EXPECT().ListMigrateBucketEventsUntilLatest(gomock.Any(), uint64(5001), uint32(3)).Return(nil, uint64(0), mockErr)
	require.ErrorIs(t, s.followMigrations(t.Context()), mockErr)
	require.Equal(t, uint64(5000), s.lastSubscribedBlockHeight)
}

// Both subscribe loops go on from their saved block after a restart.
func TestBucketMigrateSchedulerLoadsSavedBlocks(t *testing.T) {
	store := newMigrateStore(t)
	require.NoError(t, store.UpdateBucketMigrateSubscribeProgress(700))
	require.NoError(t, store.UpdateBucketMigrateGCSubscribeProgress(500))
	s := (&migrateWorld{}).start(t, store).scheduler
	require.Equal(t, uint64(700), s.lastSubscribedBlockHeight)
	require.Equal(t, uint64(500), s.lastSubscribedBlockHeightGC)
}

// A bucket that has moved away, came back and migrates away again is cleaned up after that migration. The other buckets
// don't wait for it.
func TestBucketMigrateScheduler_GCCompletedMigrationsOfABucketThatMigratesAgain(t *testing.T) {
	s, db, client := newSubscribeScheduler(t)
	client.EXPECT().ListCompleteMigrationBucketEvents(gomock.Any(), uint64(41), uint32(3)).Return(
		[]gfspclient.CompletedMigration{{BucketID: 7, Block: 50}, {BucketID: 8, Block: 60}}, uint64(900), nil)
	db.EXPECT().StartBucketMigrationGC(uint64(7), uint64(50)).Return(false, fmt.Errorf("failed to start the gc: %w", sqldb.ErrLaterMigration))
	db.EXPECT().StartBucketMigrationGC(uint64(8), uint64(60)).Return(true, nil)
	db.EXPECT().UpdateBucketMigrateGCSubscribeProgress(uint64(900)).Return(nil)
	require.NoError(t, s.gcCompletedMigrations(t.Context()))
	require.Equal(t, uint64(900), s.lastSubscribedBlockHeightGC)
}
