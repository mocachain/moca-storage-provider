package manager

import (
	"context"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-common/go/hash"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	"github.com/mocachain/moca-storage-provider/core/spdb"
)

func TestTaskRetryScheduler_makeCheckSumsForAgentUpload_UsesTheChecksumsOfTheUpload(t *testing.T) {
	m := setup(t)
	ctrl := gomock.NewController(t)
	object := &storagetypes.ObjectInfo{Id: sdkmath.NewUint(1), PayloadSize: 8, CreateAt: 10, UpdatedAt: 20, Version: 2, IsUpdating: true}
	uploaded, replicated := [][]byte{hash.GenerateChecksum([]byte("new"))}, [][]byte{hash.GenerateChecksum([]byte("new piece"))}
	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	db.EXPECT().GetPendingIntegrity(object, int32(piecestore.PrimarySPRedundancyIndex)).Return(&spdb.IntegrityMeta{PieceChecksumList: uploaded}, nil).Times(2)
	db.EXPECT().GetAllReplicatePieceChecksum(uint64(1), int32(0), uint32(1)).Return(replicated, nil)
	chain := consensus.NewMockConsensus(ctrl)
	m.baseApp.SetConsensus(chain)
	chain.EXPECT().QueryStorageParamsByTimestamp(gomock.Any(), int64(20)).Return(&storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 16}}, nil).Times(2)
	pieceOp := piecestore.NewMockPieceOp(ctrl)
	m.baseApp.SetPieceOp(pieceOp)
	pieceOp.EXPECT().SegmentPieceCount(uint64(8), uint64(16)).Return(uint32(1))

	s := &TaskRetryScheduler{manager: m}
	checksums, err := s.makeCheckSumsForAgentUpload(context.Background(), object, []string{"secondary"})
	assert.NoError(t, err)
	assert.Equal(t, [][]byte{hash.GenerateIntegrityHash(uploaded), hash.GenerateIntegrityHash(replicated)}, checksums)

	object.PayloadSize = 40
	pieceOp.EXPECT().SegmentPieceCount(uint64(40), uint64(16)).Return(uint32(3))
	_, err = s.makeCheckSumsForAgentUpload(context.Background(), object, []string{"secondary"})
	assert.ErrorContains(t, err, "the checksums of 1 segments, the object has 3 segments")
}
