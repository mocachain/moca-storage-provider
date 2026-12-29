package executor

import (
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-common/go/hash"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/core/spdb"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

func TestExecuteModular_setMigratePiecesMetadataWithoutChecksum(t *testing.T) {
	for name, checksums := range map[string][][]byte{"no list": nil, "short list": {{0}, {1}}} {
		t.Run(name, func(t *testing.T) {
			e := setup(t)
			db := spdb.NewMockSPDB(gomock.NewController(t))
			db.EXPECT().GetAllReplicatePieceChecksumOptimized(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return([][]byte{{1}}, nil)
			e.baseApp.SetGfSpDB(db)
			objectInfo := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), Checksums: checksums}
			assert.ErrorIs(t, e.setMigratePiecesMetadata(objectInfo, 1, 5), ErrMigratedPieceChecksum)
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
	assert.NoError(t, e.setMigratePiecesMetadata(objectInfo, 2, 0))
}
