package executor

import (
	"context"
	"errors"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// The pieces of an updated object have the storage settings of the time of its latest update.
func TestDoObjectMigrationUsesSettingsOfLatestUpdate(t *testing.T) {
	ctrl := gomock.NewController(t)
	e := setup(t)
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	chain := consensus.NewMockConsensus(ctrl)
	e.baseApp.SetConsensus(chain)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	e.baseApp.SetGfSpClient(client)

	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 1, CreateAt: 10, UpdatedAt: 20}
	gvg := &virtualgrouptypes.GlobalVirtualGroup{Id: 18, PrimarySpId: 2}
	params := storagetypes.DefaultParams()
	chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), object.UpdatedAt).Return(&params, nil)
	chain.EXPECT().QueryObjectInfo(gomock.Any(), gomock.Any(), gomock.Any()).Return(object, nil).AnyTimes()
	refused := errors.New("no permission")
	client.EXPECT().MigratePiece(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, _ *gfsptask.GfSpMigrateGVGTask, piece *gfsptask.GfSpMigratePieceTask) ([]byte, error) {
			require.Equal(t, &params, piece.GetStorageParams())
			return nil, refused
		})

	task := &gfsptask.GfSpMigrateGVGTask{}
	task.InitMigrateGVGTask(0, 0, gvg, -1, &sptypes.StorageProvider{Id: 2}, 0, 0)
	err := e.doObjectMigration(context.Background(), task, 0, &metadatatypes.ObjectDetails{Object: &metadatatypes.Object{ObjectInfo: object}, Gvg: gvg})
	require.ErrorContains(t, err, refused.Error())
}
