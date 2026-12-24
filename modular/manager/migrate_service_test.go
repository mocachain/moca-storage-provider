package manager

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	"github.com/mocachain/moca-storage-provider/store/sqldb"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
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
			if tt.wantRecoup {
				db.EXPECT().RecoupBucketMigrationQuota(uint64(1), "2024-01").Return(uint64(40), tt.recoupErr).Times(1)
			}

			tt.notice.BucketId = 1
			quota, err := m.NotifyPostMigrateBucketAndRecoupQuota(context.Background(), &tt.notice)
			assert.ErrorIs(t, err, tt.recoupErr)
			assert.Equal(t, "2024-01", quota.GetMonth())
		})
	}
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
