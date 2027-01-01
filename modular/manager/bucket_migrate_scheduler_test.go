package manager

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsptqueue"
	"github.com/mocachain/moca-storage-provider/base/types/gfspserver"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	"github.com/mocachain/moca-storage-provider/core/taskqueue"
	"github.com/mocachain/moca-storage-provider/core/vgmgr"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"

	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// The destination SP starts to complete a bucket migration, beginning with the quota of the source SP,
// only after the last gvg is copied. From then on it reads no pieces from the source SP.
func TestBucketMigrateExecutePlanCompletesAfterLastGVG(t *testing.T) {
	ctrl := gomock.NewController(t)
	manager := setup(t)
	db := spdb.NewMockSPDB(ctrl)
	db.EXPECT().UpdateMigrateGVGUnitStatus(gomock.Any(), int(Migrated)).Return(nil).Times(2)
	db.EXPECT().UpdateBucketMigrationMigratingProgress(uint64(7), uint32(2), gomock.Any()).Return(nil).Times(2)
	db.EXPECT().QueryMigrateBucketState(uint64(7)).Return(int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DOING), nil)
	manager.baseApp.SetGfSpDB(db)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	manager.baseApp.SetGfSpClient(client)

	plan := newBucketMigrateExecutePlan(manager, 7, nil, &sptypes.StorageProvider{Id: 2})
	for _, id := range []uint32{18, 19} {
		plan.gvgUnitMap[id] = newBucketMigrateGVGExecuteUnit(7, &virtualgrouptypes.GlobalVirtualGroup{Id: id}, plan.srcSP, nil, Migrating, 0, nil)
	}

	first, last := plan.gvgUnitMap[18], plan.gvgUnitMap[19]
	require.NoError(t, plan.updateMigrateGVGStatus(first.Key(), &gfsptask.GfSpMigrateGVGTask{}, first, Migrated))

	completing := errors.New("completing")
	client.EXPECT().SignBucketMigrationInfo(gomock.Any(), gomock.Any()).Return(nil, completing)
	require.ErrorIs(t, plan.updateMigrateGVGStatus(last.Key(), &gfsptask.GfSpMigrateGVGTask{}, last, Migrated), completing)
}

// Stopping a plan ends what the plan is doing, here its wait for the source SP, and waits for that. Afterwards the plan
// saves nothing, pushes no task and takes no report: a task that it pushed before does not go back into the queue.
func TestBucketMigrateExecutePlanStops(t *testing.T) {
	ctrl := gomock.NewController(t)
	manager := setup(t)
	manager.migrateGVGQueue = gfsptqueue.NewGfSpTQueueWithLimit("migrate-gvg-test", 16)
	db := spdb.NewMockSPDB(ctrl)
	db.EXPECT().QueryMigrateBucketState(uint64(7)).Return(int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DOING), nil)
	manager.baseApp.SetGfSpDB(db)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	manager.baseApp.SetGfSpClient(client)

	s := &BucketMigrateScheduler{manager: manager, executePlanIDMap: make(map[uint64]*BucketMigrateExecutePlan)}
	manager.bucketMigrateScheduler = s
	srcSP := &sptypes.StorageProvider{Id: 2, Endpoint: "http://src", TotalDeposit: sdkmath.ZeroInt()}
	gvg := &virtualgrouptypes.GlobalVirtualGroup{Id: 18, TotalDeposit: sdkmath.ZeroInt()}
	plan := newBucketMigrateExecutePlan(manager, 7, s, srcSP)
	unit := newBucketMigrateGVGExecuteUnit(7, gvg, srcSP, nil, WaitForMigrate, 0, gvg)
	plan.gvgUnitMap[18] = unit
	s.executePlanIDMap[7] = plan
	db.EXPECT().UpdateMigrateGVGUnitStatus(unit.Key(), int(Migrating)).Return(nil)
	db.EXPECT().UpdateBucketMigrationProgress(uint64(7), int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DOING)).Return(nil)
	plan.schedule()
	pushed := manager.migrateGVGQueue.PopByKey(gfsptask.GfSpMigrateGVGTaskKey(18, 7, piecestore.PrimarySPRedundancyIndex)).(*gfsptask.GfSpMigrateGVGTask)
	unit.MigrateStatus = Migrated

	asked, released := make(chan struct{}), make(chan struct{})
	defer close(released)
	client.EXPECT().SignBucketMigrationInfo(gomock.Any(), gomock.Any()).Return([]byte("sig"), nil)
	client.EXPECT().QueryLatestBucketQuota(gomock.Any(), "http://src", gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ string, _ *gfsptask.GfSpBucketMigrationInfo) (gfsptask.GfSpBucketQuotaInfo, error) {
			close(asked)
			select {
			case <-ctx.Done():
				return gfsptask.GfSpBucketQuotaInfo{}, ctx.Err()
			case <-released:
				return gfsptask.GfSpBucketQuotaInfo{}, errors.New("the plan did not end the request")
			}
		})
	go plan.schedule()
	<-asked

	stopped := make(chan struct{})
	go func() {
		plan.stopSPSchedule()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the plan is not stopped")
	}

	unit.MigrateStatus = WaitForMigrate
	plan.schedule()
	require.Equal(t, 0, manager.migrateGVGQueue.Len())

	unit.MigrateStatus = Migrating
	require.ErrorIs(t, manager.HandleMigrateGVGTask(context.Background(), pushed), ErrCanceledTask)
	require.Equal(t, 0, manager.migrateGVGQueue.Len())
}

// The transaction that completes a migration is sent again when it is saved as sent and the chain still has the bucket
// in migration, and only then. The saved state stays as it is until the transaction is sent.
func TestBucketMigrateExecutePlanSendsCompleteAgain(t *testing.T) {
	const (
		sent      = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE)
		completed = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_COMPLETE_TX_EVENT_DONE)
	)
	cases := []struct {
		name   string
		saved  int
		status storagetypes.BucketStatus
		again  bool
	}{
		{name: "the chain still has the bucket in migration", saved: sent, status: storagetypes.BUCKET_STATUS_MIGRATING, again: true},
		{name: "the chain has completed the migration", saved: sent, status: storagetypes.BUCKET_STATUS_CREATED},
		{name: "the end of the migration has begun", saved: completed, status: storagetypes.BUCKET_STATUS_MIGRATING},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			manager := setup(t)
			db := spdb.NewMockSPDB(ctrl)
			db.EXPECT().QueryMigrateBucketState(uint64(7)).Return(c.saved, nil)
			manager.baseApp.SetGfSpDB(db)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			manager.baseApp.SetGfSpClient(client)
			chain := consensus.NewMockConsensus(ctrl)
			manager.baseApp.SetConsensus(chain)
			groups := vgmgr.NewMockVirtualGroupManager(ctrl)
			manager.virtualGroupManager = groups
			if c.saved == sent {
				chain.EXPECT().QueryBucketInfoById(gomock.Any(), uint64(7)).Return(&storagetypes.BucketInfo{BucketStatus: c.status}, nil)
			}
			if c.again {
				groups.EXPECT().PickVirtualGroupFamily(gomock.Any()).Return(&vgmgr.VirtualGroupFamilyMeta{ID: 9}, nil)
				client.EXPECT().GetBucketByBucketID(gomock.Any(), int64(7), true).Return(&metadatatypes.Bucket{
					BucketInfo: &storagetypes.BucketInfo{Id: sdkmath.NewUint(7), BucketName: "bucket"},
				}, nil)
				chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(900), nil)
				client.EXPECT().ListMigrateBucketEventsUntilLatest(gomock.Any(), uint64(900), uint32(3)).Return([]*metadatatypes.ListMigrateBucketEvents{
					{Event: &storagetypes.EventMigrationBucket{BucketId: sdkmath.NewUint(7), DstPrimarySpId: 3}, BlockId: 40},
				}, uint64(905), nil)
				client.EXPECT().CompleteMigrateBucket(gomock.Any(), gomock.Any()).Return("tx", nil)
				db.EXPECT().UpdateBucketMigrationProgress(uint64(7), sent).Return(nil)
			}

			plan := newBucketMigrateExecutePlan(manager, 7, &BucketMigrateScheduler{selfSP: &sptypes.StorageProvider{Id: 3}}, &sptypes.StorageProvider{Id: 2})
			require.NoError(t, plan.complete())
		})
	}
}

// A migration to this SP ends in one of four ways. Each way leaves the same trace in the database and at the
// source SP, and only a rejected or cancelled one is followed by a cleanup of the copied pieces. It ends from what is
// saved of it, so also after a restart, when no plan for it is in memory.
func TestBucketMigrateSchedulerEndsMigration(t *testing.T) {
	const (
		running   = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DOING)
		completed = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_COMPLETE_TX_EVENT_DONE)
		rejected  = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_REJECT_TX_EVENT_DONE)
		cancelled = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE)
		cleaning  = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING)
		finished  = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATION_FINISHED)
		sent      = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE)
	)
	bucketID := sdkmath.NewUint(7)
	open := &metadatatypes.ListMigrateBucketEvents{Event: &storagetypes.EventMigrationBucket{BucketId: bucketID, DstPrimarySpId: 1}}
	cancelEvent := &metadatatypes.ListMigrateBucketEvents{
		Event: open.Event, CancelEvent: &storagetypes.EventCancelMigrationBucket{BucketId: bucketID},
	}
	// confirm runs the step of the subscribe loop that ends what the chain has completed, for a block whose events are
	// listed, with the migration saved in the state saved
	confirm := func(s *BucketMigrateScheduler, saved int, listed ...*metadatatypes.ListMigrateBucketEvents) {
		s.manager.baseApp.GfSpDB().(*spdb.MockSPDB).EXPECT().ListBucketMigrationToConfirm(gomock.Any()).DoAndReturn(
			func(states []int) ([]*spdb.MigrateBucketProgressMeta, error) {
				require.Contains(t, states, saved)
				require.NotContains(t, states, cancelled)
				require.NotContains(t, states, cleaning)
				return []*spdb.MigrateBucketProgressMeta{{BucketID: 7, MigrateState: saved}}, nil
			})
		require.NoError(t, s.confirmCompleted(listed))
	}
	found := &metadatatypes.Bucket{BucketInfo: &storagetypes.BucketInfo{BucketStatus: storagetypes.BUCKET_STATUS_MIGRATING}}
	cases := []struct {
		name string
		end  func(s *BucketMigrateScheduler, client *gfspclient.MockGfSpClientAPI)
		// the state that is saved when an event of the chain ends the migration
		saved int
		// the states that are saved, in order; the saved units are deleted before the last one
		states []int
		// the source sp is told how the migration ended
		told bool
	}{
		{
			name: "completed on chain",
			end: func(s *BucketMigrateScheduler, client *gfspclient.MockGfSpClientAPI) {
				client.EXPECT().GetBucketByBucketID(gomock.Any(), int64(7), true).Return(found, nil)
				confirm(s, sent)
			},
			states: []int{completed, finished},
			told:   true,
		},
		{
			name: "completed on chain, and the completing transaction is not saved as sent",
			end: func(s *BucketMigrateScheduler, client *gfspclient.MockGfSpClientAPI) {
				client.EXPECT().GetBucketByBucketID(gomock.Any(), int64(7), true).Return(found, nil)
				confirm(s, running)
			},
			states: []int{completed, finished},
			told:   true,
		},
		{
			name: "gvgs are copied",
			end: func(s *BucketMigrateScheduler, _ *gfspclient.MockGfSpClientAPI) {
				confirm(s, running, open)
			},
		},
		{
			name: "completed on chain, and the end was cut short before the bucket migrates here again",
			end: func(s *BucketMigrateScheduler, client *gfspclient.MockGfSpClientAPI) {
				client.EXPECT().GetBucketByBucketID(gomock.Any(), int64(7), true).Return(found, nil)
				confirm(s, completed, open)
			},
			states: []int{completed, finished},
			told:   true,
		},
		{
			name: "bucket deleted before the completion is confirmed",
			end: func(s *BucketMigrateScheduler, client *gfspclient.MockGfSpClientAPI) {
				client.EXPECT().GetBucketByBucketID(gomock.Any(), int64(7), true).Return(nil, nil)
				confirm(s, sent)
			},
			states: []int{finished},
		},
		{
			name: "the completing transaction is sent and the chain has not completed the migration",
			end: func(s *BucketMigrateScheduler, _ *gfspclient.MockGfSpClientAPI) {
				confirm(s, sent, open)
			},
		},
		{
			name: "cancelled although the completing transaction is saved as sent",
			end: func(s *BucketMigrateScheduler, _ *gfspclient.MockGfSpClientAPI) {
				confirm(s, sent, cancelEvent)
				require.NoError(t, s.processEvents(cancelEvent))
			},
			saved:  sent,
			states: []int{cancelled, cleaning},
			told:   true,
		},
		{
			name: "rejected",
			end: func(s *BucketMigrateScheduler, _ *gfspclient.MockGfSpClientAPI) {
				require.NoError(t, s.processEvents(&metadatatypes.ListMigrateBucketEvents{
					RejectEvent: &storagetypes.EventRejectMigrateBucket{BucketId: bucketID},
				}))
			},
			saved:  running,
			states: []int{rejected, cleaning},
			told:   true,
		},
		{
			name: "cancelled",
			end: func(s *BucketMigrateScheduler, _ *gfspclient.MockGfSpClientAPI) {
				require.NoError(t, s.processEvents(&metadatatypes.ListMigrateBucketEvents{
					CancelEvent: &storagetypes.EventCancelMigrationBucket{BucketId: bucketID},
				}))
			},
			saved:  running,
			states: []int{cancelled, cleaning},
			told:   true,
		},
		{
			name: "cancelled, and the end was cut short",
			end: func(s *BucketMigrateScheduler, _ *gfspclient.MockGfSpClientAPI) {
				require.NoError(t, s.processEvents(&metadatatypes.ListMigrateBucketEvents{
					CancelEvent: &storagetypes.EventCancelMigrationBucket{BucketId: bucketID},
				}))
			},
			saved:  cancelled,
			states: []int{cancelled, cleaning},
			told:   true,
		},
		{
			name: "cancelled, and the end of a rejected migration was cut short",
			end: func(s *BucketMigrateScheduler, _ *gfspclient.MockGfSpClientAPI) {
				require.NoError(t, s.processEvents(&metadatatypes.ListMigrateBucketEvents{
					CancelEvent: &storagetypes.EventCancelMigrationBucket{BucketId: bucketID},
				}))
			},
			saved:  rejected,
			states: []int{cancelled, cleaning},
			told:   true,
		},
		{
			name: "cancelled and ended before",
			end: func(s *BucketMigrateScheduler, _ *gfspclient.MockGfSpClientAPI) {
				require.NoError(t, s.processEvents(&metadatatypes.ListMigrateBucketEvents{
					CancelEvent: &storagetypes.EventCancelMigrationBucket{BucketId: bucketID},
				}))
			},
			saved: finished,
		},
	}
	for _, c := range cases {
		for _, inMemory := range []bool{true, false} {
			name := c.name
			if !inMemory {
				name += ", no plan in memory"
			}
			t.Run(name, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				manager := setup(t)
				db := spdb.NewMockSPDB(ctrl)
				manager.baseApp.SetGfSpDB(db)
				client := gfspclient.NewMockGfSpClientAPI(ctrl)
				manager.baseApp.SetGfSpClient(client)
				groups := vgmgr.NewMockVirtualGroupManager(ctrl)
				manager.virtualGroupManager = groups

				s := &BucketMigrateScheduler{
					manager: manager, executePlanIDMap: make(map[uint64]*BucketMigrateExecutePlan), settleRounds: make(map[uint64]int),
				}
				manager.bucketMigrateScheduler = s
				srcSP := &sptypes.StorageProvider{Id: 2, Endpoint: "http://src"}
				plan := newBucketMigrateExecutePlan(manager, 7, s, srcSP)
				if inMemory {
					plan.gvgUnitMap[18] = newBucketMigrateGVGExecuteUnit(7, &virtualgrouptypes.GlobalVirtualGroup{Id: 18}, srcSP, nil, Migrated, 0, nil)
					s.executePlanIDMap[7] = plan
				}

				if c.saved != 0 {
					db.EXPECT().QueryMigrateBucketState(uint64(7)).Return(c.saved, nil)
				}
				var steps []any
				if len(c.states) > 0 {
					steps = append(steps, db.EXPECT().ListMigrateGVGUnitsByBucketID(uint64(7)).Return([]*spdb.MigrateGVGUnitMeta{
						{GlobalVirtualGroupID: 18, BucketID: 7, SrcSPID: 2, DestSPID: 1, MigratedBytesSize: 300},
						{GlobalVirtualGroupID: 19, BucketID: 7, SrcSPID: 2, DestSPID: 1, MigratedBytesSize: 50},
					}, nil))
				}
				for i, state := range c.states {
					if i == len(c.states)-1 {
						steps = append(steps, db.EXPECT().DeleteMigrateGVGUnitsByBucketID(uint64(7)).Return(nil))
					}
					steps = append(steps, db.EXPECT().UpdateBucketMigrationProgress(uint64(7), state).Return(nil))
				}
				gomock.InOrder(steps...)
				if c.told {
					groups.EXPECT().QuerySPByID(uint32(2)).Return(srcSP, nil)
					client.EXPECT().SignBucketMigrationInfo(gomock.Any(), gomock.Any()).Return([]byte("sig"), nil)
					db.EXPECT().QueryMigrateBucketProgress(uint64(7)).Return(&spdb.MigrateBucketProgressMeta{SubscribedBlockHeight: 500}, nil)
					client.EXPECT().PostMigrateBucket(gomock.Any(), "http://src", uint64(500), gomock.Any()).DoAndReturn(
						func(_ context.Context, _ string, _ uint64, msg *gfsptask.GfSpBucketMigrationInfo) (gfsptask.GfSpBucketQuotaInfo, error) {
							if c.states[0] == completed {
								require.True(t, msg.GetFinished())
							} else {
								require.False(t, msg.GetFinished())
								require.Equal(t, uint64(350), msg.GetMigratedBytesSize())
							}
							return gfsptask.GfSpBucketQuotaInfo{}, nil
						})
				}

				c.end(s, client)

				_, err := s.getExecutePlanByBucketID(7)
				if len(c.states) == 0 && inMemory {
					require.NoError(t, err)
					return
				}
				require.Error(t, err)
				if inMemory {
					require.Error(t, plan.ctx.Err())
				}
			})
		}
	}
}

// A source sp that cannot be told how a migration stopped is told in later rounds of the subscribe loop, with growing
// gaps. Until it is told, or was tried for the last time, the migration keeps its saved units and is not cleaned up.
func TestBucketMigrateSchedulerTellsSourceSPLater(t *testing.T) {
	const (
		cancelled = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_CANCEL_TX_EVENT_DONE)
		cleaning  = int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_DEST_SP_GC_DOING)
	)
	cancel := &metadatatypes.ListMigrateBucketEvents{CancelEvent: &storagetypes.EventCancelMigrationBucket{BucketId: sdkmath.NewUint(7)}}
	srcSP := &sptypes.StorageProvider{Id: 2, Endpoint: "http://src"}
	down := errors.New("the source sp does not answer")
	cases := []struct {
		name string
		// the rounds before the first one of the test
		before int
		// what the source sp answers in each round of the test; a round in which it must not be asked has errNotAsked
		answers []error
	}{
		{name: "told in the round in which it answers", answers: []error{down, down, errNotAsked, nil}},
		{name: "a refusal is an answer", answers: []error{down, gfspclient.ErrNoPermission}},
		{name: "not asked between the 4th and the 8th round", before: 4, answers: []error{errNotAsked, errNotAsked, errNotAsked, nil}},
		{name: "tried for the last time", before: settleMaxRounds - 1, answers: []error{down}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			manager := setup(t)
			db := spdb.NewMockSPDB(ctrl)
			manager.baseApp.SetGfSpDB(db)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			manager.baseApp.SetGfSpClient(client)
			groups := vgmgr.NewMockVirtualGroupManager(ctrl)
			manager.virtualGroupManager = groups
			client.EXPECT().SignBucketMigrationInfo(gomock.Any(), gomock.Any()).Return([]byte("sig"), nil).AnyTimes()
			groups.EXPECT().QuerySPByID(uint32(2)).Return(srcSP, nil).AnyTimes()
			db.EXPECT().QueryMigrateBucketState(uint64(7)).Return(cancelled, nil).AnyTimes()
			db.EXPECT().QueryMigrateBucketProgress(uint64(7)).Return(&spdb.MigrateBucketProgressMeta{SubscribedBlockHeight: 500}, nil).AnyTimes()
			db.EXPECT().ListMigrateGVGUnitsByBucketID(uint64(7)).Return(
				[]*spdb.MigrateGVGUnitMeta{{GlobalVirtualGroupID: 18, BucketID: 7, SrcSPID: 2, DestSPID: 1}}, nil).AnyTimes()

			s := &BucketMigrateScheduler{
				manager: manager, executePlanIDMap: make(map[uint64]*BucketMigrateExecutePlan), settleRounds: map[uint64]int{7: c.before},
			}
			manager.bucketMigrateScheduler = s
			for i, answer := range c.answers {
				last := i == len(c.answers)-1
				var steps []any
				steps = append(steps, db.EXPECT().UpdateBucketMigrationProgress(uint64(7), cancelled).Return(nil))
				if !errors.Is(answer, errNotAsked) {
					steps = append(steps, client.EXPECT().PostMigrateBucket(gomock.Any(), "http://src", uint64(500), gomock.Any()).Return(gfsptask.GfSpBucketQuotaInfo{}, answer))
				}
				if last {
					steps = append(steps, db.EXPECT().DeleteMigrateGVGUnitsByBucketID(uint64(7)).Return(nil),
						db.EXPECT().UpdateBucketMigrationProgress(uint64(7), cleaning).Return(nil))
				}
				gomock.InOrder(steps...)
				require.NoError(t, s.processEvents(cancel))
				require.True(t, ctrl.Satisfied(), "round %d", i+1)
			}
		})
	}
}

var errNotAsked = errors.New("the source sp is not asked in this round")

// When the report of a copied gvg can't be saved, the gvg gets another task, which goes on from the last saved object
// with the size up to it.
func TestUpdateMigrateProgressSchedulesAnUnsavedGVGAgain(t *testing.T) {
	for _, tt := range []struct {
		failing              string
		progressErr          error
		wantObject, wantSize uint64
	}{
		{failing: "the progress", progressErr: mockErr, wantObject: 40, wantSize: 300},
		{failing: "the status", wantObject: 90, wantSize: 500},
	} {
		t.Run(tt.failing, func(t *testing.T) {
			manager := setup(t)
			manager.migrateGVGQueue = gfsptqueue.NewGfSpTQueueWithLimit("migrate-gvg-test", 16)
			db := spdb.NewMockSPDB(gomock.NewController(t))
			manager.baseApp.SetGfSpDB(db)
			s := &BucketMigrateScheduler{manager: manager, executePlanIDMap: make(map[uint64]*BucketMigrateExecutePlan)}
			manager.bucketMigrateScheduler = s
			srcSP := &sptypes.StorageProvider{Id: 2, TotalDeposit: sdkmath.ZeroInt()}
			gvg := func(id uint32) *virtualgrouptypes.GlobalVirtualGroup {
				return &virtualgrouptypes.GlobalVirtualGroup{Id: id, TotalDeposit: sdkmath.ZeroInt()}
			}
			plan := newBucketMigrateExecutePlan(manager, 7, s, srcSP)
			plan.gvgUnitMap[18] = newBucketMigrateGVGExecuteUnit(7, gvg(18), srcSP, nil, WaitForMigrate, 0, gvg(77))
			s.executePlanIDMap[7] = plan
			queued := func() *gfsptask.GfSpMigrateGVGTask {
				found := manager.migrateGVGQueue.PopByKey(gfsptask.GfSpMigrateGVGTaskKey(18, 7, piecestore.PrimarySPRedundancyIndex))
				require.NotNil(t, found)
				require.NoError(t, manager.migrateGVGQueue.Push(found))
				copied := *found.(*gfsptask.GfSpMigrateGVGTask)
				return &copied
			}

			db.EXPECT().UpdateMigrateGVGUnitStatus(gomock.Any(), int(Migrating)).Return(nil).Times(2)
			db.EXPECT().UpdateBucketMigrationProgress(uint64(7), gomock.Any()).Return(nil).Times(2)
			plan.schedule()
			db.EXPECT().UpdateMigrateGVGProgress(gomock.Any(), uint64(40), uint64(300)).Return(nil)
			report := queued()
			report.SetLastMigratedObjectID(40)
			report.SetMigratedBytesSize(300)
			require.NoError(t, s.UpdateMigrateProgress(report))

			report = queued()
			report.SetLastMigratedObjectID(90)
			report.SetMigratedBytesSize(500)
			report.SetFinished(true)
			db.EXPECT().UpdateMigrateGVGProgress(gomock.Any(), uint64(90), uint64(500)).Return(tt.progressErr)
			if tt.progressErr == nil {
				db.EXPECT().UpdateMigrateGVGUnitStatus(gomock.Any(), int(Migrated)).Return(mockErr)
			}
			require.ErrorIs(t, s.UpdateMigrateProgress(report), mockErr)
			require.Zero(t, manager.migrateGVGQueue.Len())

			plan.schedule()
			again := queued()
			require.False(t, again.GetFinished())
			require.Equal(t, tt.wantObject, again.GetLastMigratedObjectID())
			require.Equal(t, tt.wantSize, again.GetMigratedBytesSize())
		})
	}
}

// A report on a migrate gvg task counts only for the task that the running plan of the bucket has pushed. The report
// of another task with the same key, which is what the job of an earlier migration of the bucket sends, is refused
// and leaves the plan and its task in the queue as they are.
func TestHandleMigrateGVGTaskOfAnotherMigration(t *testing.T) {
	ctrl := gomock.NewController(t)
	manager := setup(t)
	manager.migrateGVGQueue = gfsptqueue.NewGfSpTQueueWithLimit("migrate-gvg-test", 16)
	db := spdb.NewMockSPDB(ctrl)
	manager.baseApp.SetGfSpDB(db)
	s := &BucketMigrateScheduler{manager: manager, executePlanIDMap: make(map[uint64]*BucketMigrateExecutePlan)}
	manager.bucketMigrateScheduler = s

	srcSP := &sptypes.StorageProvider{Id: 2}
	srcGVG := &virtualgrouptypes.GlobalVirtualGroup{Id: 18}
	plan := newBucketMigrateExecutePlan(manager, 7, s, srcSP)
	unit := newBucketMigrateGVGExecuteUnit(7, srcGVG, srcSP, nil, WaitForMigrate, 0, &virtualgrouptypes.GlobalVirtualGroup{Id: 77})
	plan.gvgUnitMap[18] = unit
	s.executePlanIDMap[7] = plan
	db.EXPECT().UpdateMigrateGVGUnitStatus(unit.Key(), int(Migrating)).Return(nil)
	db.EXPECT().UpdateBucketMigrationProgress(uint64(7), int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_MIGRATE_GVG_DOING)).Return(nil)
	plan.schedule()
	key := gfsptask.GfSpMigrateGVGTaskKey(18, 7, piecestore.PrimarySPRedundancyIndex)
	require.True(t, manager.migrateGVGQueue.Has(key))

	earlier := &gfsptask.GfSpMigrateGVGTask{}
	earlier.InitMigrateGVGTask(0, 7, srcGVG, piecestore.PrimarySPRedundancyIndex, srcSP, 0, 0)
	earlier.SetLastMigratedObjectID(500)
	earlier.SetFinished(true)
	require.ErrorIs(t, manager.HandleMigrateGVGTask(context.Background(), earlier), ErrCanceledTask)
	require.True(t, manager.migrateGVGQueue.Has(key))
	require.Equal(t, Migrating, unit.MigrateStatus)

	pushed := manager.migrateGVGQueue.PopByKey(key).(*gfsptask.GfSpMigrateGVGTask)
	require.NoError(t, manager.migrateGVGQueue.Push(pushed))
	pushed.SetLastMigratedObjectID(10)
	db.EXPECT().UpdateMigrateGVGProgress(unit.Key(), uint64(10), uint64(0)).Return(nil)
	require.NoError(t, manager.HandleMigrateGVGTask(context.Background(), pushed))
	require.Equal(t, uint64(10), unit.LastMigratedObjectID)
}

// The list shows what is saved of each running migration. Migrations can start and end while it is made.
func TestBucketMigrateSchedulerListsRunningMigrations(t *testing.T) {
	manager := setup(t)
	db := spdb.NewMockSPDB(gomock.NewController(t))
	manager.baseApp.SetGfSpDB(db)
	s := &BucketMigrateScheduler{manager: manager, selfSP: &sptypes.StorageProvider{Id: 3}, executePlanIDMap: make(map[uint64]*BucketMigrateExecutePlan)}
	manager.bucketMigrateScheduler = s
	for _, bucketID := range []uint64{8, 7} {
		s.executePlanIDMap[bucketID] = newBucketMigrateExecutePlan(manager, bucketID, s, nil)
	}
	db.EXPECT().ListMigrateGVGUnitsByBucketID(uint64(7)).Return([]*spdb.MigrateGVGUnitMeta{
		{GlobalVirtualGroupID: 18, DestGlobalVirtualGroupID: 77, MigrateStatus: int(Migrated), LastMigratedObjectID: 500, MigratedBytesSize: 40},
		{GlobalVirtualGroupID: 19, DestGlobalVirtualGroupID: 78, MigrateStatus: int(Migrating), LastMigratedObjectID: 10, MigratedBytesSize: 2},
	}, nil).AnyTimes()
	db.EXPECT().ListMigrateGVGUnitsByBucketID(uint64(8)).Return(nil, nil).AnyTimes()

	res, err := manager.QueryBucketMigrate(context.Background())
	require.NoError(t, err)
	require.Equal(t, &gfspserver.GfSpQueryBucketMigrateResponse{SelfSpId: 3, BucketMigrate: []*gfspserver.GfSpBucketMigrate{
		{BucketId: 7, Finished: 1, MigratedBytesSize: 42, GvgTask: []*gfspserver.GfSpMigrateGVG{
			{SrcGvgId: 18, DestGvgId: 77, Status: int32(Migrated), LastMigratedObjectId: 500},
			{SrcGvgId: 19, DestGvgId: 78, Status: int32(Migrating), LastMigratedObjectId: 10},
		}},
		{BucketId: 8},
	}}, res)

	db.EXPECT().ListMigrateGVGUnitsByBucketID(gomock.Any()).Return(nil, nil).AnyTimes()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for bucketID := range uint64(1000) {
			s.mutex.Lock()
			s.executePlanIDMap[bucketID+9] = newBucketMigrateExecutePlan(manager, bucketID+9, s, nil)
			s.mutex.Unlock()
			s.takeExecutePlan(bucketID + 9)
		}
	}()
	for listing := true; listing; {
		select {
		case <-done:
			listing = false
		default:
		}
		_, err = manager.QueryBucketMigrate(context.Background())
		require.NoError(t, err)
	}
}

// The tasks of two plans of a bucket have different create times, also with a restart between them, and no create time is
// ahead of the clock for longer than a restart takes.
func TestBucketMigrateScheduler_NextTaskCreateTime(t *testing.T) {
	now := time.Now().Unix()
	s := &BucketMigrateScheduler{startTime: now}
	first := s.nextTaskCreateTime(1)
	require.Greater(t, first, now)
	require.Greater(t, s.nextTaskCreateTime(1), first)
	for bucketID := range uint64(100) {
		require.LessOrEqual(t, s.nextTaskCreateTime(bucketID+2), time.Now().Unix()+1)
	}

	s = &BucketMigrateScheduler{startTime: now - 100}
	require.GreaterOrEqual(t, s.nextTaskCreateTime(1), now)
	require.LessOrEqual(t, s.nextTaskCreateTime(2), time.Now().Unix())
}

// handingOutQueue hands out each task as soon as it is pushed.
type handingOutQueue struct {
	taskqueue.TQueueOnStrategyWithLimit
}

func (q handingOutQueue) Push(t coretask.Task) error {
	if err := q.TQueueOnStrategyWithLimit.Push(t); err != nil {
		return err
	}
	q.MarkByKey(t.Key(), func(queued coretask.Task) { queued.SetError(nil) })
	return nil
}

// A failed run of a gvg is counted if it has copied nothing, also when an executor gets the task again at once.
func TestUpdateMigrateProgressCountsRunsWithoutACopiedObject(t *testing.T) {
	manager := setup(t)
	manager.migrateGVGQueue = handingOutQueue{gfsptqueue.NewGfSpTQueueWithLimit("migrate-gvg-test", 16)}
	db := spdb.NewMockSPDB(gomock.NewController(t))
	manager.baseApp.SetGfSpDB(db)
	s := &BucketMigrateScheduler{manager: manager, executePlanIDMap: make(map[uint64]*BucketMigrateExecutePlan)}
	srcSP := &sptypes.StorageProvider{Id: 2, TotalDeposit: sdkmath.ZeroInt()}
	gvg := &virtualgrouptypes.GlobalVirtualGroup{Id: 18, TotalDeposit: sdkmath.ZeroInt()}
	plan := newBucketMigrateExecutePlan(manager, 7, s, srcSP)
	unit := newBucketMigrateGVGExecuteUnit(7, gvg, srcSP, nil, Migrating, 0, gvg)
	plan.gvgUnitMap[18], s.executePlanIDMap[7] = unit, plan

	saved := spdb.MigrateGVGUnitMeta{LastMigratedObjectID: 10}
	db.EXPECT().QueryMigrateGVGUnit(gomock.Any()).DoAndReturn(func(string) (*spdb.MigrateGVGUnitMeta, error) {
		copied := saved
		return &copied, nil
	}).AnyTimes()
	db.EXPECT().UpdateMigrateGVGProgress(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(_ string, id, _ uint64) error {
		saved.LastMigratedObjectID = id
		return nil
	}).AnyTimes()
	db.EXPECT().UpdateMigrateGVGRetryCount(gomock.Any(), gomock.Any()).DoAndReturn(func(_ string, count int) error {
		saved.RetryTime = count
		return nil
	}).AnyTimes()

	for _, run := range []struct {
		lastObject uint64
		wantCount  int
	}{{10, 1}, {12, 1}, {12, 2}} {
		report := &gfsptask.GfSpMigrateGVGTask{}
		report.InitMigrateGVGTask(1, 7, gvg, piecestore.PrimarySPRedundancyIndex, srcSP, 1800, 3)
		report.SetCreateTime(unit.TaskCreateTime)
		report.SetLastMigratedObjectID(run.lastObject)
		report.SetError(mockErr)
		require.NoError(t, s.UpdateMigrateProgress(report))
		require.Equal(t, run.lastObject, saved.LastMigratedObjectID)
		require.Equal(t, run.wantCount, saved.RetryTime, "after a run up to object %d", run.lastObject)
	}
}

// A report for a bucket without a plan takes only its own task out of the queue, not the one that a new plan has pushed
// for the same gvg.
func TestUpdateMigrateProgressWithoutAPlanKeepsAnotherTask(t *testing.T) {
	manager := setup(t)
	manager.migrateGVGQueue = gfsptqueue.NewGfSpTQueueWithLimit("migrate-gvg-test", 16)
	scheduler := &BucketMigrateScheduler{manager: manager, executePlanIDMap: make(map[uint64]*BucketMigrateExecutePlan)}
	task := func(createTime int64) *gfsptask.GfSpMigrateGVGTask {
		created := &gfsptask.GfSpMigrateGVGTask{}
		created.InitMigrateGVGTask(1, 7, &virtualgrouptypes.GlobalVirtualGroup{Id: 18}, piecestore.PrimarySPRedundancyIndex, &sptypes.StorageProvider{Id: 2}, 1800, 3)
		created.SetCreateTime(createTime)
		return created
	}
	require.NoError(t, manager.migrateGVGQueuePush(task(20)))
	require.ErrorIs(t, scheduler.UpdateMigrateProgress(task(10)), ErrCanceledTask)
	require.True(t, manager.migrateGVGQueue.Has(task(20).Key()))
	require.ErrorIs(t, scheduler.UpdateMigrateProgress(task(20)), ErrCanceledTask)
	require.False(t, manager.migrateGVGQueue.Has(task(20).Key()))
}
