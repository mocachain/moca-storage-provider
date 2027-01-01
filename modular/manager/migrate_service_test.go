package manager

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
	storetypes "github.com/mocachain/moca-storage-provider/store/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// TestManageModular_NotifyPostMigrateBucketAndRecoupQuota holds what the source sp does when it is told that a
// migration has ended: unless the migration is finished, it has the sp db give the quota back and close the
// pre-deduction in one step, whatever the dest sp reports as migrated.
func TestManageModular_NotifyPostMigrateBucketAndRecoupQuota(t *testing.T) {
	cases := []struct {
		name      string
		notice    gfsptask.GfSpBucketMigrationInfo
		recoupErr error
		// the sp db is asked to give the quota back
		wantRecoup bool
	}{
		{name: "the dest sp reports nothing as migrated", wantRecoup: true},
		{name: "the dest sp reports all as migrated", notice: gfsptask.GfSpBucketMigrationInfo{MigratedBytesSize: 1 << 40},
			wantRecoup: true},
		{name: "the quota cannot be given back", recoupErr: mockErr, wantRecoup: true},
		{name: "the migration is finished", notice: gfsptask.GfSpBucketMigrationInfo{Finished: true}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			m := setup(t)
			ctrl := gomock.NewController(t)
			db := spdb.NewMockSPDB(ctrl)
			m.baseApp.SetGfSpDB(db)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			m.baseApp.SetGfSpClient(client)
			client.EXPECT().GetLatestBucketReadQuota(gomock.Any(), uint64(1)).Return(
				&gfsptask.GfSpBucketQuotaInfo{Month: "2024-01"}, nil).Times(1)
			migration := spdb.BucketMigration{BucketID: 1, DstSPID: 8, StartBlock: 500}
			if tt.wantRecoup {
				db.EXPECT().RecoupBucketMigrationQuota(migration).Return(uint64(40), tt.recoupErr).Times(1)
			}

			quota, err := m.NotifyPostMigrateBucketAndRecoupQuota(context.Background(), migration, &tt.notice)
			assert.ErrorIs(t, err, tt.recoupErr)
			assert.Equal(t, "2024-01", quota.GetMonth())
		})
	}
	_, err := setup(t).NotifyPostMigrateBucketAndRecoupQuota(context.Background(), spdb.BucketMigration{BucketID: 1, StartBlock: 500}, &gfsptask.GfSpBucketMigrationInfo{})
	assert.ErrorContains(t, err, "names no migration")
}

// The destination SP stores the quota of the bucket that it asked for, in a month that is not later than the
// present one. The charged quota is the bucket's on chain, and the free quota is at most the source SP's on chain.
func TestBucketMigrateExecutePlan_SyncBucketQuotaFromSrcSP(t *testing.T) {
	const bucketID, chargedQuota, srcFreeQuota = uint64(7), uint64(500), uint64(100)
	currentMonth := sqldb.GetCurrentYearMonth()
	srcSP := &sptypes.StorageProvider{Id: 2, OperatorAddress: "src", Endpoint: "http://src"}
	cases := []struct {
		name  string
		reply gfsptask.GfSpBucketQuotaInfo
		want  *spdb.BucketTraffic // nil if the reply is refused
	}{
		{
			name: "present month",
			reply: gfsptask.GfSpBucketQuotaInfo{
				BucketId: bucketID, Month: currentMonth, BucketName: "bucket",
				ReadConsumedSize: 5, FreeQuotaConsumedSize: 40, FreeQuotaSize: 60, ChargedQuotaSize: chargedQuota,
			},
			want: &spdb.BucketTraffic{
				BucketID: bucketID, YearMonth: currentMonth, BucketName: "bucket",
				ReadConsumedSize: 5, FreeQuotaConsumedSize: 40, FreeQuotaSize: 60, ChargedQuotaSize: chargedQuota,
			},
		},
		{
			name:  "last read in a past month",
			reply: gfsptask.GfSpBucketQuotaInfo{BucketId: bucketID, Month: "2024-01", FreeQuotaSize: 60, ChargedQuotaSize: chargedQuota},
			want: &spdb.BucketTraffic{
				BucketID: bucketID, YearMonth: "2024-01", BucketName: "bucket", FreeQuotaSize: 60, ChargedQuotaSize: chargedQuota,
			},
		},
		{
			name:  "later month and larger quota",
			reply: gfsptask.GfSpBucketQuotaInfo{BucketId: bucketID, Month: "9999-01", FreeQuotaSize: 1 << 40, ChargedQuotaSize: 1 << 40},
			want: &spdb.BucketTraffic{
				BucketID: bucketID, YearMonth: currentMonth, BucketName: "bucket", FreeQuotaSize: srcFreeQuota, ChargedQuotaSize: chargedQuota,
			},
		},
		{
			name:  "other bucket",
			reply: gfsptask.GfSpBucketQuotaInfo{BucketId: 8, Month: currentMonth},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			m := setup(t)
			ctrl := gomock.NewController(t)
			client := gfspclient.NewMockGfSpClientAPI(ctrl)
			client.EXPECT().SignBucketMigrationInfo(gomock.Any(), gomock.Any()).Return([]byte("signature"), nil)
			client.EXPECT().QueryLatestBucketQuota(gomock.Any(), srcSP.Endpoint, gomock.Any()).Return(tt.reply, nil)
			m.baseApp.SetGfSpClient(client)
			chain := consensus.NewMockConsensus(ctrl)
			chain.EXPECT().QueryBucketInfoById(gomock.Any(), bucketID).Return(
				&storagetypes.BucketInfo{BucketName: "bucket", ChargedReadQuota: chargedQuota}, nil).AnyTimes()
			chain.EXPECT().QuerySPFreeQuota(gomock.Any(), srcSP.OperatorAddress).Return(srcFreeQuota, nil).AnyTimes()
			m.baseApp.SetConsensus(chain)
			db := spdb.NewMockSPDB(ctrl)
			var stored *spdb.BucketTraffic
			db.EXPECT().UpdateBucketTraffic(bucketID, gomock.Any()).DoAndReturn(func(_ uint64, update *spdb.BucketTraffic) error {
				stored = update
				return nil
			}).AnyTimes()
			db.EXPECT().UpdateBucketMigrationProgress(bucketID, gomock.Any()).Return(nil).AnyTimes()
			m.baseApp.SetGfSpDB(db)

			err := newBucketMigrateExecutePlan(m, bucketID, nil, srcSP).syncBucketQuotaFromSrcSP(bucketID, srcSP)
			assert.Equal(t, tt.want == nil, err != nil, "error: %v", err)
			assert.Equal(t, tt.want, stored)
		})
	}
}

// preMigrateManager is a manager of a source sp with bucket 7 of 40 bytes, whose chain answers the charged quota 500 or
// chainErr.
func preMigrateManager(t *testing.T, traffic *spdb.BucketTraffic, chainErr error) (*ManageModular, *spdb.MockSPDB) {
	m, db, chain := preMigrateManagerOfSP(t, traffic, chainErr)
	chain.EXPECT().QueryVirtualGroupFamily(gomock.Any(), uint32(9)).Return(&virtualgrouptypes.GlobalVirtualGroupFamily{PrimarySpId: 3}, nil).AnyTimes()
	return m, db
}

// preMigrateManagerOfSP returns the manager of sp 3. The bucket is in family 9, whose primary sp the test sets.
func preMigrateManagerOfSP(t *testing.T, traffic *spdb.BucketTraffic, chainErr error) (*ManageModular, *spdb.MockSPDB, *consensus.MockConsensus) {
	m := setup(t)
	m.spID = 3
	ctrl := gomock.NewController(t)
	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	m.spMonthlyFreeQuota = 30
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	m.baseApp.SetGfSpClient(client)
	chain := consensus.NewMockConsensus(ctrl)
	m.baseApp.SetConsensus(chain)

	db.EXPECT().QueryMigrateBucketState(uint64(7)).Return(0, nil).AnyTimes()
	client.EXPECT().GetBucketSize(gomock.Any(), uint64(7)).DoAndReturn(func(context.Context, uint64, ...grpc.DialOption) (string, error) {
		time.Sleep(20 * time.Millisecond)
		return "40", nil
	}).AnyTimes()
	client.EXPECT().GetLatestBucketReadQuota(gomock.Any(), uint64(7)).Return(&gfsptask.GfSpBucketQuotaInfo{Month: "2026-12"}, nil).AnyTimes()
	db.EXPECT().GetBucketTraffic(uint64(7), gomock.Any()).Return(traffic, nil).AnyTimes()
	chain.EXPECT().QueryBucketInfoById(gomock.Any(), uint64(7)).Return(&storagetypes.BucketInfo{ChargedReadQuota: 500, GlobalVirtualGroupFamilyId: 9}, chainErr).AnyTimes()
	chain.EXPECT().QuerySPFreeQuota(gomock.Any(), gomock.Any()).Return(uint64(100), nil).AnyTimes()
	return m, db, chain
}

// The source sp deducts the quota for a bucket migration once, also when it gets the notice again while it handles the
// first one.
func TestManageModular_NotifyPreMigrateBucketTwiceAtOnce(t *testing.T) {
	m, db := preMigrateManager(t, &spdb.BucketTraffic{}, nil)
	migration := spdb.BucketMigration{BucketID: 7, DstSPID: 8, StartBlock: 500}
	var inside, notices atomic.Int64
	db.EXPECT().PreDeductBucketMigrationQuota(migration, gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ spdb.BucketMigration, record *spdb.ReadRecord, quota *spdb.BucketQuota) (bool, error) {
			assert.Equal(t, int64(1), inside.Add(1), "one notice at a time")
			defer inside.Add(-1)
			time.Sleep(20 * time.Millisecond)
			require.Equal(t, uint64(7), record.BucketID)
			require.Equal(t, uint64(40), record.ReadSize)
			require.Equal(t, &spdb.BucketQuota{ChargedQuotaSize: 500, MonthlyFreeQuotaSize: 30}, quota)
			return notices.Add(1) == 1, nil
		}).Times(2)

	answers := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := m.NotifyPreMigrateBucketAndDeductQuota(context.Background(), migration)
			answers <- err
		}()
	}
	done, refused := <-answers, <-answers
	if done != nil { // the answers can arrive in either order
		done, refused = refused, done
	}
	require.NoError(t, done)
	require.ErrorContains(t, refused, "already notified")
}

// A notice is refused, without a pre-deduction, when it names no migration or when the charged quota is not known.
func TestManageModular_NotifyPreMigrateBucketRefused(t *testing.T) {
	for name, tt := range map[string]struct {
		migration spdb.BucketMigration
		chainErr  error
		wantErr   string
	}{
		"no destination sp":         {migration: spdb.BucketMigration{BucketID: 7, StartBlock: 500}, wantErr: "names no migration"},
		"no start block":            {migration: spdb.BucketMigration{BucketID: 7, DstSPID: 8}, wantErr: "names no migration"},
		"the chain gives no bucket": {migration: spdb.BucketMigration{BucketID: 7, DstSPID: 8, StartBlock: 500}, chainErr: mockErr, wantErr: mockErr.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := preMigrateManager(t, &spdb.BucketTraffic{}, tt.chainErr)
			_, err := m.NotifyPreMigrateBucketAndDeductQuota(context.Background(), tt.migration)
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

// Only the primary sp of the bucket takes the notice.
func TestManageModular_NotifyPreMigrateBucketOfAnotherPrimary(t *testing.T) {
	for name, tt := range map[string]struct {
		family  *virtualgrouptypes.GlobalVirtualGroupFamily
		err     error
		wantErr string
	}{
		"the bucket is at another sp":   {family: &virtualgrouptypes.GlobalVirtualGroupFamily{PrimarySpId: 4}, wantErr: "bucket 7 is at sp 4, not at this sp"},
		"the chain gives no primary sp": {err: mockErr, wantErr: mockErr.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			m, _, chain := preMigrateManagerOfSP(t, nil, nil)
			chain.EXPECT().QueryVirtualGroupFamily(gomock.Any(), uint32(9)).Return(tt.family, tt.err)
			_, err := m.NotifyPreMigrateBucketAndDeductQuota(t.Context(), spdb.BucketMigration{BucketID: 7, DstSPID: 8, StartBlock: 500})
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

// The first notice of a month makes the traffic row of the bucket before the quota is deducted from it.
func TestManageModular_NotifyPreMigrateBucketWithoutTraffic(t *testing.T) {
	m, db := preMigrateManager(t, nil, nil)
	migration := spdb.BucketMigration{BucketID: 7, DstSPID: 8, StartBlock: 500}
	quota := &spdb.BucketQuota{ChargedQuotaSize: 500, FreeQuotaSize: 100, MonthlyFreeQuotaSize: 30}
	gomock.InOrder(
		db.EXPECT().InitBucketTraffic(gomock.Any(), quota).Return(nil),
		db.EXPECT().PreDeductBucketMigrationQuota(migration, gomock.Any(), quota).Return(false, mockErr),
	)
	_, err := m.NotifyPreMigrateBucketAndDeductQuota(context.Background(), migration)
	require.ErrorIs(t, err, mockErr)
}

// While a migration to this sp has not ended here, a notice that the bucket migrates on is refused and changes nothing.
func TestManageModular_NotifyPreMigrateBucketDuringItsOwnMigration(t *testing.T) {
	completed := int(storetypes.BucketMigrationState_BUCKET_MIGRATION_STATE_WAIT_COMPLETE_TX_EVENT_DONE)
	for _, state := range append(slices.Clone(runningMigrationStates), completed) {
		m := setup(t)
		db := spdb.NewMockSPDB(gomock.NewController(t))
		db.EXPECT().QueryMigrateBucketState(uint64(7)).Return(state, nil)
		m.baseApp.SetGfSpDB(db)
		_, err := m.NotifyPreMigrateBucketAndDeductQuota(context.Background(), spdb.BucketMigration{BucketID: 7, DstSPID: 8, StartBlock: 500})
		require.ErrorContains(t, err, "has not ended here yet", "state %d", state)
		require.NotContains(t, err.Error(), "already notified")
	}
}
