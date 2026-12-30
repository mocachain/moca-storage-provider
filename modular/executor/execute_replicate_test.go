package executor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	"github.com/0xPolygon/polygon-edge/bls"
	"github.com/cometbft/cometbft/votepool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/gfsppieceop"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/piecestore"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	sptypes "github.com/mocachain/moca/v2/x/sp/types"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
	virtual_types "github.com/mocachain/moca/v2/x/virtualgroup/types"
)

// TestExecuteModular_handleReplicatePiece_RejectsCardinalityMismatchBeforeReplicating
// covers a gvg whose secondary SP count no longer matches the task's secondary
// endpoints. The mismatch must be rejected before any piece is touched: no
// PieceStore expectation is registered, so gomock fails loudly if the handler
// still reaches the replication loop.
func TestExecuteModular_handleReplicatePiece_RejectsCardinalityMismatchBeforeReplicating(t *testing.T) {
	e := setup(t)
	ctrl := gomock.NewController(t)

	pieceOp := piecestore.NewMockPieceOp(ctrl)
	pieceOp.EXPECT().SegmentPieceCount(gomock.Any(), gomock.Any()).Return(uint32(1)).Times(1)
	e.baseApp.SetPieceOp(pieceOp)
	e.baseApp.SetPieceStore(piecestore.NewMockPieceStore(ctrl))

	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	// the gvg has only one secondary SP, but the task names two secondary
	// endpoints - a cardinality mismatch that must be caught up front.
	client.EXPECT().GetGlobalVirtualGroupByGvgID(gomock.Any(), gomock.Any()).
		Return(&virtual_types.GlobalVirtualGroup{SecondarySpIds: []uint32{1}}, nil).Times(1)
	e.baseApp.SetGfSpClient(client)

	rTask := &gfsptask.GfSpReplicatePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:          sdkmath.NewUint(1),
			PayloadSize: 100,
		},
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{
				MaxSegmentSize:          16 * 1024 * 1024,
				RedundantDataChunkNum:   1,
				RedundantParityChunkNum: 1,
			},
		},
		SecondaryEndpoints: []string{"secondary-1", "secondary-2"},
	}

	err := e.handleReplicatePiece(context.Background(), rTask)
	assert.ErrorIs(t, err, ErrReplicateIdsOutOfBounds)
}

// TestExecuteModular_handleReplicatePiece_PropagatesGvgQueryErrorBeforeReplicating
// covers the sibling failure mode: if the gvg lookup itself fails, that must
// also be caught before any piece is touched.
func TestExecuteModular_handleReplicatePiece_PropagatesGvgQueryErrorBeforeReplicating(t *testing.T) {
	e := setup(t)
	ctrl := gomock.NewController(t)

	pieceOp := piecestore.NewMockPieceOp(ctrl)
	pieceOp.EXPECT().SegmentPieceCount(gomock.Any(), gomock.Any()).Return(uint32(1)).Times(1)
	e.baseApp.SetPieceOp(pieceOp)
	e.baseApp.SetPieceStore(piecestore.NewMockPieceStore(ctrl))

	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().GetGlobalVirtualGroupByGvgID(gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(1)
	e.baseApp.SetGfSpClient(client)

	rTask := &gfsptask.GfSpReplicatePieceTask{
		Task: &gfsptask.GfSpTask{},
		ObjectInfo: &storagetypes.ObjectInfo{
			Id:          sdkmath.NewUint(1),
			PayloadSize: 100,
		},
		StorageParams: &storagetypes.Params{
			VersionedParams: storagetypes.VersionedParams{
				MaxSegmentSize:          16 * 1024 * 1024,
				RedundantDataChunkNum:   1,
				RedundantParityChunkNum: 1,
			},
		},
		SecondaryEndpoints: []string{"secondary-1", "secondary-2"},
	}

	err := e.handleReplicatePiece(context.Background(), rTask)
	assert.Error(t, err)
}

// replicateTask is the replicate of an object of two segments to the secondary SPs "sp-0" and "sp-1".
func replicateTask(redundancyType storagetypes.RedundancyType) *gfsptask.GfSpReplicatePieceTask {
	rTask := &gfsptask.GfSpReplicatePieceTask{}
	rTask.InitReplicatePieceTask(&storagetypes.ObjectInfo{
		Id: sdkmath.NewUint(9), PayloadSize: 20, RedundancyType: redundancyType, Checksums: [][]byte{{0}, {1}, {2}},
	}, &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{
		MaxSegmentSize: 16, RedundantDataChunkNum: 1, RedundantParityChunkNum: 1,
	}}, 1, 100, 3, false)
	rTask.GlobalVirtualGroupId = 7
	rTask.SecondaryEndpoints = []string{"sp-0", "sp-1"}
	return rTask
}

func replicateExecutor(t *testing.T) (*ExecuteModular, *piecestore.MockPieceStore, *gfspclient.MockGfSpClientAPI) {
	e := setup(t)
	ctrl := gomock.NewController(t)
	store, client := piecestore.NewMockPieceStore(ctrl), gfspclient.NewMockGfSpClientAPI(ctrl)
	e.baseApp.SetPieceOp(&gfsppieceop.GfSpPieceOp{})
	e.baseApp.SetPieceStore(store)
	e.baseApp.SetGfSpClient(client)
	client.EXPECT().GetGlobalVirtualGroupByGvgID(gomock.Any(), uint32(7)).
		Return(&virtual_types.GlobalVirtualGroup{Id: 7, SecondarySpIds: []uint32{1, 2}}, nil).AnyTimes()
	return e, store, client
}

func TestReplicateNamesTheSPThatFailed(t *testing.T) {
	for name, redundancyType := range map[string]storagetypes.RedundancyType{
		"ec": storagetypes.REDUNDANCY_EC_TYPE, "replica": storagetypes.REDUNDANCY_REPLICA_TYPE,
	} {
		t.Run(name, func(t *testing.T) {
			e, store, client := replicateExecutor(t)
			rTask := replicateTask(redundancyType)
			store.EXPECT().GetPiece(gomock.Any(), gomock.Any(), int64(0), int64(-1)).Return([]byte("0123456789abcdef"), nil)
			client.EXPECT().SignReceiveTask(gomock.Any(), gomock.Any()).Return([]byte("signature"), nil).Times(2)
			client.EXPECT().ReplicatePieceToSecondary(gomock.Any(), "sp-0", gomock.Any(), gomock.Any()).DoAndReturn(
				func(ctx context.Context, _ string, _ coretask.ReceivePieceTask, _ []byte) error {
					<-ctx.Done()
					return ctx.Err()
				}).MaxTimes(1)
			client.EXPECT().ReplicatePieceToSecondary(gomock.Any(), "sp-1", gomock.Any(), gomock.Any()).Return(mockErr).Times(int(RtyAttNum))

			assert.ErrorIs(t, e.handleReplicatePiece(t.Context(), rTask), mockErr)
			assert.Equal(t, int32(1), rTask.GetNotAvailableSpIdx())
			assert.Empty(t, rTask.GetSecondarySignatures())
		})
	}
}

// The shutdown of the executor ends the requests to both SPs.
func TestReplicateNamesNoSPWhenItIsStopped(t *testing.T) {
	e, store, client := replicateExecutor(t)
	rTask := replicateTask(storagetypes.REDUNDANCY_EC_TYPE)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	store.EXPECT().GetPiece(gomock.Any(), gomock.Any(), int64(0), int64(-1)).Return([]byte("0123456789abcdef"), nil)
	client.EXPECT().SignReceiveTask(gomock.Any(), gomock.Any()).Return([]byte("signature"), nil).Times(2)
	var sent sync.WaitGroup
	sent.Add(2)
	client.EXPECT().ReplicatePieceToSecondary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, _ string, _ coretask.ReceivePieceTask, _ []byte) error {
			sent.Done()
			<-ctx.Done()
			return ctx.Err()
		}).Times(2)
	go func() {
		sent.Wait()
		stop()
	}()

	assert.ErrorIs(t, e.handleReplicatePiece(ctx, rTask), context.Canceled)
	assert.Equal(t, int32(-1), rTask.GetNotAvailableSpIdx())
}

// An SP that takes the connection and doesn't answer gets one request.
func TestReplicateWaitsOnceForASilentSP(t *testing.T) {
	silent := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer silent.Close()
	_, timeoutErr := (&http.Client{Timeout: 20 * time.Millisecond}).Get(silent.URL)
	require.Error(t, timeoutErr)

	t.Run("piece", func(t *testing.T) {
		e, store, client := replicateExecutor(t)
		rTask := replicateTask(storagetypes.REDUNDANCY_EC_TYPE)
		store.EXPECT().GetPiece(gomock.Any(), gomock.Any(), int64(0), int64(-1)).Return([]byte("0123456789abcdef"), nil)
		client.EXPECT().SignReceiveTask(gomock.Any(), gomock.Any()).Return([]byte("signature"), nil).Times(2)
		client.EXPECT().ReplicatePieceToSecondary(gomock.Any(), "sp-0", gomock.Any(), gomock.Any()).Return(nil).MaxTimes(1)
		client.EXPECT().ReplicatePieceToSecondary(gomock.Any(), "sp-1", gomock.Any(), gomock.Any()).Return(timeoutErr).Times(1)

		assert.ErrorIs(t, e.handleReplicatePiece(t.Context(), rTask), timeoutErr)
		assert.Equal(t, int32(1), rTask.GetNotAvailableSpIdx())
	})
	t.Run("end", func(t *testing.T) {
		e, store, client := replicateExecutor(t)
		rTask := replicateTask(storagetypes.REDUNDANCY_EC_TYPE)
		store.EXPECT().GetPiece(gomock.Any(), gomock.Any(), int64(0), int64(-1)).Return([]byte("0123456789abcdef"), nil).Times(2)
		client.EXPECT().SignReceiveTask(gomock.Any(), gomock.Any()).Return([]byte("signature"), nil).Times(5)
		client.EXPECT().ReplicatePieceToSecondary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(4)
		client.EXPECT().DoneReplicatePieceToSecondary(gomock.Any(), "sp-0", gomock.Any()).Return(nil, timeoutErr).Times(1)

		assert.ErrorIs(t, e.handleReplicatePiece(t.Context(), rTask), timeoutErr)
		assert.Equal(t, int32(0), rTask.GetNotAvailableSpIdx())
	})
}

func TestReplicateNamesNoSPForAFailureOfItsOwn(t *testing.T) {
	cases := map[string]func(store *piecestore.MockPieceStore, client *gfspclient.MockGfSpClientAPI){
		"piece store": func(store *piecestore.MockPieceStore, _ *gfspclient.MockGfSpClientAPI) {
			store.EXPECT().GetPiece(gomock.Any(), gomock.Any(), int64(0), int64(-1)).Return(nil, mockErr)
		},
		"signer": func(store *piecestore.MockPieceStore, client *gfspclient.MockGfSpClientAPI) {
			store.EXPECT().GetPiece(gomock.Any(), gomock.Any(), int64(0), int64(-1)).Return([]byte("0123456789abcdef"), nil)
			client.EXPECT().SignReceiveTask(gomock.Any(), gomock.Any()).Return(nil, mockErr).Times(2)
		},
		"signer, after the last piece": func(store *piecestore.MockPieceStore, client *gfspclient.MockGfSpClientAPI) {
			store.EXPECT().GetPiece(gomock.Any(), gomock.Any(), int64(0), int64(-1)).Return([]byte("0123456789abcdef"), nil).Times(2)
			client.EXPECT().ReplicatePieceToSecondary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(4)
			client.EXPECT().SignReceiveTask(gomock.Any(), gomock.Any()).DoAndReturn(
				func(_ context.Context, task coretask.ReceivePieceTask) ([]byte, error) {
					if task.GetFinished() {
						return nil, mockErr
					}
					return []byte("signature"), nil
				}).Times(5)
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			e, store, client := replicateExecutor(t)
			rTask := replicateTask(storagetypes.REDUNDANCY_EC_TYPE)
			prepare(store, client)

			assert.ErrorIs(t, e.handleReplicatePiece(t.Context(), rTask), mockErr)
			assert.Equal(t, int32(-1), rTask.GetNotAvailableSpIdx())
		})
	}
}

func TestReplicateNamesTheSPThatDoesNotFinish(t *testing.T) {
	e, store, client := replicateExecutor(t)
	rTask := replicateTask(storagetypes.REDUNDANCY_EC_TYPE)
	key, signature := sealSignature(t, rTask)
	e.spMap = map[uint32]*sptypes.StorageProvider{1: {Id: 1, BlsKey: key}}
	store.EXPECT().GetPiece(gomock.Any(), gomock.Any(), int64(0), int64(-1)).Return([]byte("0123456789abcdef"), nil).Times(2)
	client.EXPECT().SignReceiveTask(gomock.Any(), gomock.Any()).Return([]byte("signature"), nil).Times(6)
	client.EXPECT().ReplicatePieceToSecondary(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(4)
	client.EXPECT().DoneReplicatePieceToSecondary(gomock.Any(), "sp-0", gomock.Any()).Return(signature, nil)
	client.EXPECT().DoneReplicatePieceToSecondary(gomock.Any(), "sp-1", gomock.Any()).Return(nil, mockErr).Times(int(RtyAttNum))

	assert.ErrorIs(t, e.handleReplicatePiece(t.Context(), rTask), mockErr)
	assert.Equal(t, int32(1), rTask.GetNotAvailableSpIdx())
}

func TestReplicateSendsEveryPieceAndKeepsTheSignatures(t *testing.T) {
	e, store, client := replicateExecutor(t)
	rTask := replicateTask(storagetypes.REDUNDANCY_REPLICA_TYPE)
	key, signature := sealSignature(t, rTask)
	e.spMap = map[uint32]*sptypes.StorageProvider{1: {Id: 1, BlsKey: key}, 2: {Id: 2, BlsKey: key}}
	first, last := []byte("0123456789abcdef"), []byte("0123")
	gomock.InOrder(
		store.EXPECT().GetPiece(gomock.Any(), gomock.Any(), int64(0), int64(-1)).Return(first, nil),
		store.EXPECT().GetPiece(gomock.Any(), gomock.Any(), int64(0), int64(-1)).Return(last, nil),
	)
	client.EXPECT().SignReceiveTask(gomock.Any(), gomock.Any()).Return([]byte("signature"), nil).Times(6)
	for _, sp := range rTask.SecondaryEndpoints {
		client.EXPECT().ReplicatePieceToSecondary(gomock.Any(), sp, gomock.Any(), first).Return(nil)
		client.EXPECT().ReplicatePieceToSecondary(gomock.Any(), sp, gomock.Any(), last).Return(nil)
		client.EXPECT().DoneReplicatePieceToSecondary(gomock.Any(), sp, gomock.Any()).Return(signature, nil)
	}

	require.NoError(t, e.handleReplicatePiece(t.Context(), rTask))
	assert.Equal(t, [][]byte{signature, signature}, rTask.GetSecondarySignatures())
	assert.Equal(t, int32(-1), rTask.GetNotAvailableSpIdx())
}

// sealSignature returns a new BLS key and its signature of the seal of the task's object.
func sealSignature(t *testing.T, rTask *gfsptask.GfSpReplicatePieceTask) (publicKey, signature []byte) {
	key, err := bls.GenerateBlsKey()
	require.NoError(t, err)
	msg := storagetypes.NewSecondarySpSealObjectSignDoc("", rTask.GlobalVirtualGroupId, rTask.ObjectInfo.Id,
		storagetypes.GenerateHash(rTask.ObjectInfo.GetChecksums())).GetBlsSignHash()
	signed, err := key.Sign(msg[:], votepool.DST)
	require.NoError(t, err)
	signature, err = signed.Marshal()
	require.NoError(t, err)
	return key.PublicKey().Marshal(), signature
}
