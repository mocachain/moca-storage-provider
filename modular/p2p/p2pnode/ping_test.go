package p2pnode

import (
	"errors"
	"testing"

	"github.com/libp2p/go-libp2p"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mocachain/moca-storage-provider/base/gfspapp"
	"github.com/mocachain/moca-storage-provider/base/gfspclient"
	"github.com/mocachain/moca-storage-provider/base/types/gfspp2p"
)

func TestPingPong_OnlyWithKnownSP(t *testing.T) {
	km, err := setupKM()
	require.NoError(t, err)
	sender := km.GetAddr().String()
	ping := &gfspp2p.GfSpPing{SpOperatorAddress: sender}
	ping.Signature, err = km.Sign(ping.GetSignBytes())
	require.NoError(t, err)
	pong := &gfspp2p.GfSpPong{SpOperatorAddress: sender}
	pong.Signature, err = km.Sign(pong.GetSignBytes())
	require.NoError(t, err)

	for _, tt := range []struct {
		name    string
		spList  []string
		answers int
	}{
		{name: "known sp", spList: []string{sender}, answers: 1},
		{name: "unknown sp", spList: []string{unknownSPAddress}},
		{name: "sp list not loaded yet"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			host, err := libp2p.New(libp2p.NoListenAddrs)
			require.NoError(t, err)
			defer host.Close()
			client := gfspclient.NewMockGfSpClientAPI(gomock.NewController(t))
			client.EXPECT().SignP2PPongMsg(gomock.Any(), gomock.Any()).Return(nil, errors.New("not signed")).Times(tt.answers)
			baseApp := &gfspapp.GfSpBaseApp{}
			baseApp.SetGfSpClient(client)
			n := &Node{baseApp: baseApp, node: host, peers: NewPeerProvider(host.Peerstore())}
			n.peers.UpdateSp(tt.spList)

			n.onPing(newReceivedStream(t, ping))
			assert.Len(t, host.Peerstore().Addrs("remote"), tt.answers)
			assert.Len(t, n.peers.peers, tt.answers)

			n.peers = NewPeerProvider(host.Peerstore())
			n.peers.UpdateSp(tt.spList)
			n.onPong(newReceivedStream(t, pong))
			assert.Len(t, n.peers.peers, tt.answers)
		})
	}
}
