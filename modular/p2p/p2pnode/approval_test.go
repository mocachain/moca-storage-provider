package p2pnode

import (
	"bytes"
	"context"
	"errors"
	"math"
	"testing"
	"time"

	sdkmath "cosmossdk.io/math"
	ggio "github.com/cosmos/gogoproto/io"
	"github.com/cosmos/gogoproto/proto"
	"github.com/ethereum/go-ethereum/crypto/secp256k1"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfsptask"
	"github.com/mocachain/moca-storage-provider/core/consensus"
	coretask "github.com/mocachain/moca-storage-provider/core/task"
	storagetypes "github.com/mocachain/moca/v2/x/storage/types"
)

const unknownSPAddress = "0x1000000000000000000000000000000000000001"

// newApprovalTask returns an approval task with the minimum fields GetSignBytes needs.
func newApprovalTask() *gfsptask.GfSpReplicatePieceApprovalTask {
	return &gfsptask.GfSpReplicatePieceApprovalTask{
		ObjectInfo:    &storagetypes.ObjectInfo{Id: sdkmath.NewUint(0)},
		StorageParams: &storagetypes.Params{VersionedParams: storagetypes.VersionedParams{MaxSegmentSize: 0}},
	}
}

// newApprovalProtocol returns an ApprovalProtocol whose peer whitelist holds knownSP.
func newApprovalProtocol(knownSP, operatorAddress string) *ApprovalProtocol {
	baseApp := &gfspapp.GfSpBaseApp{}
	baseApp.SetOperatorAddress(operatorAddress)
	peers := NewPeerProvider(nil)
	peers.UpdateSp([]string{knownSP})
	return &ApprovalProtocol{
		node:     &Node{baseApp: baseApp, peers: peers},
		response: make(map[uint64]chan coretask.ApprovalReplicatePieceTask),
	}
}

// receivedStream is the stream of a message that another peer has sent.
type receivedStream struct {
	network.Stream
	message bytes.Buffer
}

func newReceivedStream(t *testing.T, message proto.Message) *receivedStream {
	s := &receivedStream{}
	require.NoError(t, ggio.NewFullWriter(&s.message).WriteMsg(message))
	return s
}

func (s *receivedStream) Read(p []byte) (int, error)      { return s.message.Read(p) }
func (s *receivedStream) SetReadDeadline(time.Time) error { return nil }
func (s *receivedStream) Close() error                    { return nil }
func (s *receivedStream) Conn() network.Conn              { return receivedConn{} }

type receivedConn struct{ network.Conn }

func (receivedConn) LocalPeer() peer.ID  { return "local" }
func (receivedConn) RemotePeer() peer.ID { return "remote" }

func (receivedConn) RemoteMultiaddr() ma.Multiaddr {
	return ma.StringCast("/ip4/127.0.0.1/tcp/9933")
}

func TestApprovalHandlers_IgnoreInvalidObjectID(t *testing.T) {
	km, err := setupKM()
	require.NoError(t, err)
	protocol := newApprovalProtocol(km.GetAddr().String(), "0x2000000000000000000000000000000000000002")
	task := newApprovalTask()
	task.ObjectInfo.Id = sdkmath.NewUint(math.MaxUint64).AddUint64(1)
	task.SetAskSpOperatorAddress(km.GetAddr().String())
	task.SetApprovedSpOperatorAddress(km.GetAddr().String())
	signature, err := km.Sign(task.GetSignBytes())
	require.NoError(t, err)
	task.SetAskSignature(signature)
	task.SetApprovedSignature(signature)

	protocol.onGetApprovalRequest(newReceivedStream(t, task))
	protocol.onGetApprovalResponse(newReceivedStream(t, task))
}

func TestOnGetApprovalRequest_ExpiredHeightUsesChainParams(t *testing.T) {
	km, err := setupKM()
	require.NoError(t, err)
	protocol := newApprovalProtocol(km.GetAddr().String(), "0x2000000000000000000000000000000000000002")
	ctrl := gomock.NewController(t)
	chain := consensus.NewMockConsensus(ctrl)
	chain.EXPECT().CurrentHeight(gomock.Any()).Return(uint64(1000), nil)
	chain.EXPECT().QueryStorageParams(gomock.Any()).Return(
		&storagetypes.Params{VersionedParams: storagetypes.VersionedParams{RedundantDataChunkNum: 4}}, nil).MaxTimes(1)
	protocol.node.baseApp.SetConsensus(chain)
	var approvedHeight uint64
	client := gfspclient.NewMockGfSpClientAPI(ctrl)
	client.EXPECT().SignReplicatePieceApproval(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, task coretask.ApprovalReplicatePieceTask) ([]byte, error) {
			approvedHeight = task.GetExpiredHeight()
			return nil, errors.New("not signed")
		}).MaxTimes(1)
	protocol.node.baseApp.SetGfSpClient(client)

	task := newApprovalTask()
	task.ObjectInfo.PayloadSize = 5 * 8 * 5000 << 20
	task.StorageParams.VersionedParams.RedundantDataChunkNum = 9
	task.SetAskSpOperatorAddress(km.GetAddr().String())
	signature, err := km.Sign(task.GetSignBytes())
	require.NoError(t, err)
	task.SetAskSignature(signature)

	protocol.onGetApprovalRequest(newReceivedStream(t, task))
	assert.Equal(t, uint64(1000+5000+100), approvedHeight)
}

func TestNotifyApprovalResponse_DoesNotBlockWhenChannelFull(t *testing.T) {
	protocol := newApprovalProtocol("sp", "operator")
	ch, err := protocol.hangApprovalRequest(1)
	require.NoError(t, err)
	for i := 0; i < ResponseChannelSize; i++ {
		ch <- newApprovalTask()
	}

	resp := newApprovalTask()
	resp.ObjectInfo.Id = sdkmath.NewUint(1)

	done := make(chan error, 1)
	go func() { done <- protocol.notifyApprovalResponse(resp) }()

	select {
	case err := <-done:
		assert.ErrorIs(t, err, ErrApprovalResponseChannelFull)
	case <-time.After(2 * time.Second):
		t.Fatal("notifyApprovalResponse blocked instead of returning when the channel was full")
	}
}

func TestNotifyApprovalResponse_DeliversWhenChannelHasRoom(t *testing.T) {
	protocol := newApprovalProtocol("sp", "operator")
	ch, err := protocol.hangApprovalRequest(1)
	require.NoError(t, err)

	resp := newApprovalTask()
	resp.ObjectInfo.Id = sdkmath.NewUint(1)

	require.NoError(t, protocol.notifyApprovalResponse(resp))
	assert.Same(t, resp, <-ch)
}

func TestCheckApproval(t *testing.T) {
	km, err := setupKM()
	require.NoError(t, err)
	knownSP := km.GetAddr().String()
	noID := newApprovalTask()
	noID.ObjectInfo.Id = sdkmath.Uint{}
	largeID := newApprovalTask()
	largeID.ObjectInfo.Id = sdkmath.NewUint(math.MaxUint64).AddUint64(1)

	for _, tt := range []struct {
		name     string
		task     *gfsptask.GfSpReplicatePieceApprovalTask
		sender   string
		operator string
		unsigned bool
		wantErr  error
	}{
		{name: "signed by a known sp", task: newApprovalTask(), sender: knownSP},
		{name: "unknown sp", task: &gfsptask.GfSpReplicatePieceApprovalTask{}, sender: unknownSPAddress, wantErr: ErrApprovalUnknownSP},
		{name: "local sp", task: newApprovalTask(), sender: knownSP, operator: knownSP, wantErr: ErrApprovalSelfSP},
		{name: "no object info", task: &gfsptask.GfSpReplicatePieceApprovalTask{}, sender: knownSP, wantErr: ErrApprovalInvalidObjectID},
		{name: "no object id", task: noID, sender: knownSP, wantErr: ErrApprovalInvalidObjectID},
		{name: "object id over uint64", task: largeID, sender: knownSP, wantErr: ErrApprovalInvalidObjectID},
		{name: "no valid signature", task: newApprovalTask(), sender: knownSP, unsigned: true, wantErr: secp256k1.ErrRecoverFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			protocol := newApprovalProtocol(knownSP, tt.operator)
			signature := make([]byte, 65)
			if !tt.unsigned {
				signature, err = km.Sign(tt.task.GetSignBytes())
				require.NoError(t, err)
			}
			assert.ErrorIs(t, protocol.checkApproval(tt.task, tt.sender, signature), tt.wantErr)
		})
	}
}
