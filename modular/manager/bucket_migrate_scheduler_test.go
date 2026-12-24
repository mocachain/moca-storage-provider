package manager

import (
	"context"
	"errors"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/spdb"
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
	manager.baseApp.SetGfSpDB(db)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	manager.baseApp.SetGfSpClient(client)

	plan := newBucketMigrateExecutePlan(manager, 7, nil, &sptypes.StorageProvider{Id: 2})
	for _, id := range []uint32{18, 19} {
		plan.gvgUnitMap[id] = newBucketMigrateGVGExecuteUnit(7, &virtualgrouptypes.GlobalVirtualGroup{Id: id}, plan.srcSP, nil, Migrating, 0, 0, nil)
	}

	first, last := plan.gvgUnitMap[18], plan.gvgUnitMap[19]
	require.NoError(t, plan.updateMigrateGVGStatus(first.Key(), &gfsptask.GfSpMigrateGVGTask{}, first, Migrated))

	completing := errors.New("completing")
	client.EXPECT().SignBucketMigrationInfo(gomock.Any(), gomock.Any()).Return(nil, completing)
	require.ErrorIs(t, plan.updateMigrateGVGStatus(last.Key(), &gfsptask.GfSpMigrateGVGTask{}, last, Migrated), completing)
}

// A migration to this SP ends in one of four ways. Each way leaves the same trace in the database and at the
// source SP, and only a rejected or cancelled one is followed by a cleanup of the copied pieces.
func TestBucketMigrateSchedulerEndsMigration(t *testing.T) {
	const (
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
			states: []int{rejected, cleaning},
		},
		{
			name: "cancelled",
			end: func(s *BucketMigrateScheduler, _ *gfspclient.MockGfSpClientAPI) {
				require.NoError(t, s.processEvents(&metadatatypes.ListMigrateBucketEvents{
					CancelEvent: &storagetypes.EventCancelMigrationBucket{BucketId: bucketID},
				}))
			},
			states: []int{cancelled, cleaning},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			manager := setup(t)
			db := spdb.NewMockSPDB(ctrl)
			manager.baseApp.SetGfSpDB(db)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			manager.baseApp.SetGfSpClient(client)
			// the cleanup starts ten seconds later, on its own
			client.EXPECT().GetBucketSize(gomock.Any(), gomock.Any()).Return("", errors.New("no cleanup in this test")).AnyTimes()

			s := &BucketMigrateScheduler{manager: manager, executePlanIDMap: make(map[uint64]*BucketMigrateExecutePlan)}
			manager.bucketMigrateScheduler = s
			srcSP := &sptypes.StorageProvider{Id: 2, Endpoint: "http://src"}
			plan := newBucketMigrateExecutePlan(manager, 7, s, srcSP)
			plan.gvgUnitMap[18] = newBucketMigrateGVGExecuteUnit(7, &virtualgrouptypes.GlobalVirtualGroup{Id: 18}, srcSP, nil, Migrated, 0, 0, nil)
			s.executePlanIDMap[7] = plan
			stopped := make(chan struct{})
			go func() {
				<-plan.stopSignal
				close(stopped)
			}()

			var steps []any
			for i, state := range c.states {
				if i == len(c.states)-1 {
					steps = append(steps, db.EXPECT().DeleteMigrateGVGUnitsByBucketID(uint64(7)).Return(nil))
				}
				steps = append(steps, db.EXPECT().UpdateBucketMigrationProgress(uint64(7), state).Return(nil))
			}
			gomock.InOrder(steps...)
			if c.told {
				client.EXPECT().SignBucketMigrationInfo(gomock.Any(), gomock.Any()).Return([]byte("sig"), nil)
				client.EXPECT().PostMigrateBucket(gomock.Any(), "http://src", gomock.Any()).DoAndReturn(
					func(_ context.Context, _ string, msg *gfsptask.GfSpBucketMigrationInfo) (gfsptask.GfSpBucketQuotaInfo, error) {
						require.True(t, msg.GetFinished())
						return gfsptask.GfSpBucketQuotaInfo{}, nil
					})
			}

			c.end(s, client)

			<-stopped
			_, err := s.getExecutePlanByBucketID(7)
			require.Error(t, err)
		})
	}
}
