package manager

import (
	"slices"
	"testing"
	"testing/synctest"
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

// The buckets that have moved away since the last round are cleaned up one after another, although the queue holds one
// task. A round that cannot be saved is repeated.
func TestBucketMigrateScheduler_GCCompletedMigrations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, db, client := newSubscribeScheduler(t)
		moved := []*storagetypes.EventCompleteMigrationBucket{{BucketId: sdkmath.NewUint(7)}, {BucketId: sdkmath.NewUint(8)}}
		client.EXPECT().GetBucketSize(gomock.Any(), gomock.Any()).Return("100", nil).AnyTimes()
		queued := func() (keys []coretask.TKey) {
			s.manager.gcBucketMigrationQueue.ScanTask(func(task coretask.Task) { keys = append(keys, task.Key()) })
			return keys
		}

		// neither round is saved
		client.EXPECT().ListCompleteMigrationBucketEvents(gomock.Any(), uint64(41), uint32(3)).Return(moved, uint64(900), nil).Times(3)
		db.EXPECT().StartBucketMigrationGC(uint64(7)).Return(false, mockErr)
		require.ErrorIs(t, s.gcCompletedMigrations(t.Context()), mockErr)
		db.EXPECT().StartBucketMigrationGC(gomock.Any()).Return(true, nil).Times(4)
		db.EXPECT().UpdateBucketMigrateGCSubscribeProgress(uint64(900)).Return(mockErr)
		require.ErrorIs(t, s.gcCompletedMigrations(t.Context()), mockErr)
		time.Sleep(3 * bucketMigrationGCWaitTime)
		require.Empty(t, queued())

		db.EXPECT().UpdateBucketMigrateGCSubscribeProgress(uint64(900)).Return(nil)
		require.NoError(t, s.gcCompletedMigrations(t.Context()))
		time.Sleep(3 * bucketMigrationGCWaitTime)
		first := queued()
		require.Len(t, first, 1)
		s.manager.gcBucketMigrationQueue.PopByKey(first[0])
		time.Sleep(3 * bucketMigrationGCWaitTime)
		require.ElementsMatch(t, []coretask.TKey{gfsptask.GfSpGCBucketMigrationTaskKey(7), gfsptask.GfSpGCBucketMigrationTaskKey(8)},
			append(first, queued()...))

		// the next round starts after the last block
		client.EXPECT().ListCompleteMigrationBucketEvents(gomock.Any(), uint64(901), uint32(3)).Return(nil, uint64(0), mockErr)
		require.ErrorIs(t, s.gcCompletedMigrations(t.Context()), mockErr)
		require.Equal(t, uint64(900), s.lastSubscribedBlockHeightGC)
	})
}

// A bucket that has moved away and has a migration back to this sp since is not cleaned up. While that migration has
// ended on the chain and not yet here, the round is repeated.
func TestBucketMigrateScheduler_GCCompletedMigrationsOfABucketThatComesBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, db, client := newSubscribeScheduler(t)
		chain := consensus.NewMockConsensus(gomock.NewController(t))
		s.manager.baseApp.SetConsensus(chain)
		client.EXPECT().GetBucketSize(gomock.Any(), gomock.Any()).Return("100", nil).AnyTimes()
		client.EXPECT().ListCompleteMigrationBucketEvents(gomock.Any(), uint64(41), uint32(3)).Return(
			[]*storagetypes.EventCompleteMigrationBucket{{BucketId: sdkmath.NewUint(7)}, {BucketId: sdkmath.NewUint(8)}}, uint64(900), nil).Times(3)
		db.EXPECT().StartBucketMigrationGC(uint64(7)).Return(false, nil).Times(3)

		chain.EXPECT().QueryBucketInfoById(gomock.Any(), uint64(7)).Return(nil, mockErr)
		require.ErrorIs(t, s.gcCompletedMigrations(t.Context()), mockErr)

		chain.EXPECT().QueryBucketInfoById(gomock.Any(), uint64(7)).Return(&storagetypes.BucketInfo{BucketStatus: storagetypes.BUCKET_STATUS_CREATED}, nil)
		require.Error(t, s.gcCompletedMigrations(t.Context()))
		require.Equal(t, uint64(40), s.lastSubscribedBlockHeightGC)

		chain.EXPECT().QueryBucketInfoById(gomock.Any(), uint64(7)).Return(&storagetypes.BucketInfo{BucketStatus: storagetypes.BUCKET_STATUS_MIGRATING}, nil)
		db.EXPECT().StartBucketMigrationGC(uint64(8)).Return(true, nil)
		db.EXPECT().UpdateBucketMigrateGCSubscribeProgress(uint64(900)).Return(nil)
		require.NoError(t, s.gcCompletedMigrations(t.Context()))
		time.Sleep(3 * bucketMigrationGCWaitTime)
		var queued []coretask.TKey
		s.manager.gcBucketMigrationQueue.ScanTask(func(task coretask.Task) { queued = append(queued, task.Key()) })
		require.Equal(t, []coretask.TKey{gfsptask.GfSpGCBucketMigrationTaskKey(8)}, queued)
	})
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
