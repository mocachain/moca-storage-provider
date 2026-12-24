package executor

import (
	"testing"

	sdkmath "cosmossdk.io/math"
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
