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
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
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
// saves nothing, pushes no task and takes no report.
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
	srcSP := &sptypes.StorageProvider{Id: 2, Endpoint: "http://src", TotalDeposit: sdkmath.ZeroInt()}
	gvg := &virtualgrouptypes.GlobalVirtualGroup{Id: 18, TotalDeposit: sdkmath.ZeroInt()}
	plan := newBucketMigrateExecutePlan(manager, 7, s, srcSP)
	plan.gvgUnitMap[18] = newBucketMigrateGVGExecuteUnit(7, gvg, srcSP, nil, Migrated, 0, gvg)
	s.executePlanIDMap[7] = plan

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

	plan.gvgUnitMap[18].MigrateStatus = WaitForMigrate
	plan.schedule()
	require.Equal(t, 0, manager.migrateGVGQueue.Len())
	report := &gfsptask.GfSpMigrateGVGTask{BucketId: 7, SrcGvg: gvg}
	require.Error(t, s.UpdateMigrateProgress(report))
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
				client.EXPECT().CompleteMigrateBucket(gomock.Any(), gomock.Any()).Return("tx", nil)
				db.EXPECT().UpdateBucketMigrationProgress(uint64(7), sent).Return(nil)
			}

			plan := newBucketMigrateExecutePlan(manager, 7, nil, &sptypes.StorageProvider{Id: 2})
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
	)
	bucketID := sdkmath.NewUint(7)
	confirm := &spdb.MigrateBucketProgressMeta{
		BucketID: 7, MigrateState: int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_SEND_COMPLETE_TX_DONE),
	}
	cases := []struct {
		name string
		end  func(s *BucketMigrateScheduler, client *gfspclient.MockGfSpClientAPI)
		// the state that is saved when an event of the chain ends the migration
		saved int
		// the states that are saved, in order; the saved units are deleted before the last one
		states []int
		// the source sp is told that the migration is complete
		told bool
	}{
		{
			name: "completed on chain",
			end: func(s *BucketMigrateScheduler, client *gfspclient.MockGfSpClientAPI) {
				client.EXPECT().GetBucketByBucketID(gomock.Any(), int64(7), true).Return(&metadatatypes.Bucket{
					BucketInfo: &storagetypes.BucketInfo{BucketStatus: storagetypes.BUCKET_STATUS_CREATED},
				}, nil)
				s.confirmCompleteTxEvents(context.Background(), confirm)
			},
			states: []int{completed, finished},
			told:   true,
		},
		{
			name: "bucket deleted before the completion is confirmed",
			end: func(s *BucketMigrateScheduler, client *gfspclient.MockGfSpClientAPI) {
				client.EXPECT().GetBucketByBucketID(gomock.Any(), int64(7), true).Return(nil, nil)
				s.confirmCompleteTxEvents(context.Background(), confirm)
			},
			states: []int{finished},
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
				// the cleanup starts ten seconds later, on its own
				client.EXPECT().GetBucketSize(gomock.Any(), gomock.Any()).Return("", errors.New("no cleanup in this test")).AnyTimes()

				s := &BucketMigrateScheduler{manager: manager, executePlanIDMap: make(map[uint64]*BucketMigrateExecutePlan)}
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
					steps = append(steps, db.EXPECT().ListMigrateGVGUnitsByBucketID(uint64(7)).Return(
						[]*spdb.MigrateGVGUnitMeta{{GlobalVirtualGroupID: 18, BucketID: 7, SrcSPID: 2, DestSPID: 1}}, nil))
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
					client.EXPECT().PostMigrateBucket(gomock.Any(), "http://src", gomock.Any()).DoAndReturn(
						func(_ context.Context, _ string, msg *gfsptask.GfSpBucketMigrationInfo) (gfsptask.GfSpBucketQuotaInfo, error) {
							require.True(t, msg.GetFinished())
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
