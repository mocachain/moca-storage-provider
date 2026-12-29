package manager

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"

	sdkmath "cosmossdk.io/math"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	"github.com/mocachain/moca-storage-provider/core/spdb"
	st "github.com/mocachain/moca/v2/x/storage/types"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type recoveryMemoryStore struct {
	mu     sync.Mutex
	pieces map[string][]byte
	err    error
}

func (s *recoveryMemoryStore) GetPiece(ctx context.Context, key string, offset, limit int64) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	data, ok := s.pieces[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	if limit > 0 && int64(len(data)) > limit {
		data = data[:limit]
	}
	return append([]byte(nil), data...), ctx.Err()
}
func (s *recoveryMemoryStore) PutPiece(ctx context.Context, key string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.pieces[key] = append([]byte(nil), data...)
	return ctx.Err()
}
func (s *recoveryMemoryStore) DeletePiece(ctx context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pieces, key)
	return ctx.Err()
}
func (s *recoveryMemoryStore) DeletePiecesByPrefix(context.Context, string) (uint64, error) {
	return 0, errors.New("prefix deletion forbidden")
}

// Fixture hashes use the standard-library SHA-256 on known content, independently
// of the recovery implementation's hash helpers and candidate traversal.
func recoveryFixture(t *testing.T, r int32) (*ManageModular, *st.ObjectInfo, *st.Params, *spdb.MockSPDB, *consensus.MockConsensus, *recoveryMemoryStore, *spdb.IntegrityMeta) {
	t.Helper()
	m := setup(t)
	ctrl := gomock.NewController(t)
	pieces := [][]byte{[]byte("abcd"), []byte("efgh"), []byte("i")}
	var list [][]byte
	var joined []byte
	for _, piece := range pieces {
		sum := sha256.Sum256(piece)
		list = append(list, sum[:])
		joined = append(joined, sum[:]...)
	}
	root := sha256.Sum256(joined)
	object := &st.ObjectInfo{Id: sdkmath.NewUint(91), PayloadSize: 9, Version: 2, CreateAt: 12, UpdatedAt: 123, ObjectStatus: st.OBJECT_STATUS_SEALED, Checksums: [][]byte{root[:], root[:]}}
	params := &st.Params{VersionedParams: st.VersionedParams{MaxSegmentSize: 4, RedundantDataChunkNum: 1}}
	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "91").Return(object, nil).AnyTimes()
	m.baseApp.SetConsensus(chain)
	m.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	store := &recoveryMemoryStore{pieces: make(map[string][]byte)}
	for i, piece := range pieces {
		key := m.baseApp.PieceOp().ChallengePieceKey(91, uint32(i), r, 2)
		store.pieces[key] = piece
	}
	m.baseApp.SetPieceStore(store)
	db := spdb.NewMockSPDB(ctrl)
	m.baseApp.SetGfSpDB(db)
	meta := &spdb.IntegrityMeta{ObjectID: 91, RedundancyIndex: r, PieceChecksumList: list, IntegrityChecksum: root[:], ObjectSize: 9}
	return m, object, params, db, chain, store, meta
}
func TestVerifyIntegrityReadsAllHistoricalVersionPieces(t *testing.T) {
	for _, r := range []int32{-1, 0} {
		t.Run(fmt.Sprint(r), func(t *testing.T) {
			m, object, _, db, _, _, meta := recoveryFixture(t, r)
			db.EXPECT().GetObjectIntegrity(uint64(91), r).Return(meta, nil)
			ok, err := verifyIntegrity(m, object, r)
			require.NoError(t, err)
			require.True(t, ok)
		})
	}
}
func TestVerifyIntegrityRejectsLostOrCorruptPieces(t *testing.T) {
	for _, kind := range []string{"first missing", "middle missing", "tail missing", "truncated", "long", "same length corrupt", "empty", "short list", "long list", "reordered"} {
		t.Run(kind, func(t *testing.T) {
			m, object, _, db, _, store, meta := recoveryFixture(t, -1)
			key := m.baseApp.PieceOp().ChallengePieceKey(91, 1, -1, 2)
			switch kind {
			case "first missing":
				delete(store.pieces, m.baseApp.PieceOp().ChallengePieceKey(91, 0, -1, 2))
			case "middle missing":
				delete(store.pieces, key)
			case "tail missing":
				delete(store.pieces, m.baseApp.PieceOp().ChallengePieceKey(91, 2, -1, 2))
			case "truncated":
				store.pieces[key] = []byte("efg")
			case "long":
				store.pieces[key] = []byte("efghx")
			case "same length corrupt":
				store.pieces[key] = []byte("xxxx")
			case "empty":
				store.pieces[key] = nil
			case "short list":
				meta.PieceChecksumList = meta.PieceChecksumList[:2]
			case "long list":
				meta.PieceChecksumList = append(meta.PieceChecksumList, []byte("extra"))
			case "reordered":
				meta.PieceChecksumList[0], meta.PieceChecksumList[1] = meta.PieceChecksumList[1], meta.PieceChecksumList[0]
			}
			db.EXPECT().GetObjectIntegrity(uint64(91), int32(-1)).Return(meta, nil)
			ok, err := verifyIntegrity(m, object, -1)
			require.NoError(t, err)
			require.False(t, ok)
		})
	}
}
func TestVerifyIntegrityStoreUnavailableRemainsUnknown(t *testing.T) {
	m, object, _, db, _, store, meta := recoveryFixture(t, -1)
	store.err = errors.New("access denied")
	db.EXPECT().GetObjectIntegrity(uint64(91), int32(-1)).Return(meta, nil)
	ok, err := verifyIntegrity(m, object, -1)
	require.ErrorIs(t, err, store.err)
	require.False(t, ok)
}

func TestVerifyIntegrityEmptyObjectUsesUploadProtocolVector(t *testing.T) {
	m, object, _, db, _, _, _ := recoveryFixture(t, -1)
	// Independent vector confirmed with the SDK CreateFolder upload hash path:
	// ComputeIntegrityHash(empty reader,4,1,1,true), N=0, all roots SHA256(empty).
	root, err := hex.DecodeString("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855")
	require.NoError(t, err)
	object.PayloadSize = 0
	object.Checksums = [][]byte{root, root}
	db.EXPECT().GetObjectIntegrity(uint64(91), int32(-1)).Return(&spdb.IntegrityMeta{PieceChecksumList: [][]byte{}}, nil)
	ok, err := verifyIntegrity(m, object, -1)
	require.NoError(t, err)
	require.True(t, ok)
}

func TestQueryRecoveryObjectTellsDeletionFromOtherErrors(t *testing.T) {
	unavailable := status.Error(codes.Unavailable, "connection refused")
	for _, tc := range []struct{ rpcErr, want error }{
		{status.Error(codes.Unknown, "No such object: unknown request"), errRecoveryObjectDeleted},
		{status.Error(codes.InvalidArgument, "No such object: invalid request"), errRecoveryObjectDeleted},
		{unavailable, unavailable},
		{context.DeadlineExceeded, context.DeadlineExceeded},
	} {
		t.Run(tc.rpcErr.Error(), func(t *testing.T) {
			m := setup(t)
			chain := consensus.NewMockConsensus(gomock.NewController(t))
			chain.EXPECT().QueryObjectInfoByID(gomock.Any(), "91").Return(nil, tc.rpcErr)
			m.baseApp.SetConsensus(chain)
			_, err := m.queryRecoveryObject(91)
			require.ErrorIs(t, err, tc.want)
		})
	}
}
