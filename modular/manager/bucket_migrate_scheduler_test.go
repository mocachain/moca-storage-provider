package manager

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/spdb"

	sptypes "github.com/mocachain/moca/v2/x/sp/types"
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
