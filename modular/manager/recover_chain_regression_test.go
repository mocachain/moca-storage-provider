package manager

import (
	"sync/atomic"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-common/go/hash"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestVerifyObjectRejectsMatchingRowWhenChainDiffers(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	checksums := [][]byte{hash.GenerateChecksum([]byte("indexed data"))}
	db := spdb.NewMockSPDB(ctrl)
	db.EXPECT().GetObjectIntegrity(uint64(701), int32(-1)).Return(&spdb.IntegrityMeta{
		PieceChecksumList: checksums,
	}, nil).AnyTimes()
	m.baseApp.SetGfSpDB(db)
	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "701").Return(&storagetypes.ObjectInfo{
		Id: sdkmath.NewUint(701), PayloadSize: 12,
		Checksums: [][]byte{[]byte("different sealed checksum")},
	}, nil).AnyTimes()
	m.baseApp.SetConsensus(chain)

	db.EXPECT().GetRecoverGVGStats(uint32(7)).Return(&spdb.RecoverGVGStats{VirtualGroupID: 7, RedundancyIndex: -1}, nil)
	db.EXPECT().InsertRecoverFailedObject(&spdb.RecoverFailedObject{ObjectID: 701, VirtualGroupID: 7, RedundancyIndex: -1}).Return(nil)
	scheduler := NewVerifyGVGScheduler(m, 7, -1, new(atomic.Uint64))

	require.NoError(t, scheduler.verifyObject(&storagetypes.ObjectInfo{Id: sdkmath.NewUint(701)}))
	require.Empty(t, scheduler.verifySuccessObjects, "matching SPDB rows must not override the chain checksum")
	require.Zero(t, scheduler.verified.Load(), "a failed object counts as verified")
}
