package executor

import (
	"context"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-common/go/hash"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	metadatatypes "github.com/mocachain/moca-storage-provider/modular/metadata/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtualgrouptypes "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

func TestExecuteModular_setMigratePiecesMetadataWithoutChecksum(t *testing.T) {
	for name, checksums := range map[string][][]byte{"no list": nil, "short list": {{0}, {1}}} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			db := spdb.NewMockSPDB(gomock.NewController(t))
			db.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([][]byte{{1}}, nil)
			e.baseApp.SetGfSpDB(db)
			objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), Checksums: checksums}
			assert.ErrorIs(t, e.setMigratePiecesMetadata(objectInfo, [][]byte{{1}}, 5), ErrMigratedPieceChecksum)
		})
	}
}

func TestExecuteModular_setMigratePiecesMetadataOfVersion(t *testing.T) {
	e := setup(t)
	db := spdb.NewMockSPDB(gomock.NewController(t))
	e.baseApp.SetGfSpDB(db)
	pieceChecksums := [][]byte{{1}, {2}}
	checksum := hash.GenerateIntegrityHash(pieceChecksums)
	db.EXPECT().GetAllReplicatePieceChecksumOptimized(uint64(1), int32(0), int64(3), uint32(2)).Return(pieceChecksums, nil)
	db.EXPECT().SetSealedIntegrity(&spdb.IntegrityMeta{ObjectID: 1, IntegrityChecksum: checksum, PieceChecksumList: pieceChecksums, Version: 3}).Return(nil)
	db.EXPECT().DeleteAllReplicatePieceChecksum(uint64(1), int32(0), uint32(2)).Return(nil)

	objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), Version: 3, Checksums: [][]byte{{0}, checksum}}
	assert.NoError(t, e.setMigratePiecesMetadata(objectInfo, pieceChecksums, 0))
}

func TestExecuteModular_HandleMigrateGVGTaskSkipsAnObjectWithoutContent(t *testing.T) {
	e := setup(t)
	e.maxObjectMigrationRetry = 1
	ctrl := gomock.NewController(t)
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	e.baseApp.SetGfSpClient(client)
	e.baseApp.SetConsensus(consensus.NewMockConsensus(ctrl)) // nothing is asked about the object
	empty := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(7), Version: 1, Checksums: [][]byte{{1}, {2}, {3}}}
	client.EXPECT().ListObjectsInGVG(gomock.Any(), uint32(5), uint64(0), gomock.Any()).
		Return([]*metadatatypes.ObjectDetails{{Object: &metadatatypes.Object{ObjectInfo: empty}}}, nil)
	client.EXPECT().ReportTask(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	task := &gfsptask.GfSpMigrateGVGTask{
		Task:       &gfsptask.GfSpTask{},
		SrcGvg:     &virtualgrouptypes.GlobalVirtualGroup{Id: 5},
		ExpireTime: time.Now().Add(time.Hour).Unix(),
	}

	e.HandleMigrateGVGTask(context.Background(), task)

	assert.NoError(t, task.Error())
	assert.True(t, task.GetFinished())
	assert.Equal(t, uint64(7), task.GetLastMigratedObjectID())
}
