package manager

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/spdb"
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
