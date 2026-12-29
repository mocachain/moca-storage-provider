package p2pnode

import (
	"context"
	"fmt"
	"time"

	ggio "github.com/cosmos/gogoproto/io"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/mocachain/moca-storage-provider/base/types/gfspp2p"
	"github.com/mocachain/moca-storage-provider/pkg/log"
)

const (
	PingProtocol = "/ping/0.0.1"
	PongProtocol = "/pong/0.0.1"
)

// checkSender checks that a ping or pong is from a known storage provider that has signed it
func (n *Node) checkSender(msg interface {
	GetSpOperatorAddress() string
	GetSignBytes() []byte
	GetSignature() []byte
},
) error {
	if !n.peers.checkSP(msg.GetSpOperatorAddress()) {
		return fmt.Errorf("sp %q is not in the sp list", msg.GetSpOperatorAddress())
	}
	return VerifySignature(msg.GetSpOperatorAddress(), msg.GetSignBytes(), msg.GetSignature())
}

// OnPing handles remote node ping request
func (n *Node) onPing(s network.Stream) {
	var (
		peerID = s.Conn().RemotePeer()
		err    error
	)
	defer func() {
		if err != nil {
			n.peers.DeletePeer(peerID)
			log.Warnw("failed to response ping", "peer_id", peerID, "error", err)
			return
		}
	}()
	ping := &gfspp2p.GfSpPing{}
	if err = s.SetReadDeadline(time.Now().Add(P2PStreamReadTimeout)); err != nil {
		log.Errorw("failed to set read deadline for ping stream", "error", err)
		s.Reset()
		return
	}
	if err = ggio.NewFullReader(s, MaxP2PMessageSize).ReadMsg(ping); err != nil {
		log.Errorw("failed to read ping msg from stream", "error", err)
		s.Reset()
		return
	}
	s.Close()

	// log.Debugf("%s received ping request from %s. Message: %s", s.Conn().LocalPeer(), s.Conn().RemotePeer(), ping.String())

	err = n.checkSender(ping)
	if err != nil {
		log.Warnw("failed to check ping msg sender", "local",
			s.Conn().LocalPeer(), "remote", s.Conn().RemotePeer(), "error", err)
		return
	}
	n.node.Peerstore().AddAddr(s.Conn().RemotePeer(), s.Conn().RemoteMultiaddr(), peerstore.PermanentAddrTTL)
	n.peers.AddPeer(peerID, ping.SpOperatorAddress, s.Conn().RemoteMultiaddr())

	pong := &gfspp2p.GfSpPong{}
	for _, pID := range n.node.Peerstore().PeersWithAddrs() {
		nodeInfo := &gfspp2p.GfSpNode{
			NodeId: pID.String(),
		}
		addrs := n.node.Peerstore().Addrs(pID)
		for _, addr := range addrs {
			nodeInfo.MultiAddr = append(nodeInfo.MultiAddr, addr.String())
		}
		pong.Nodes = append(pong.Nodes, nodeInfo)
		// log.Debugw("send node to remote", "node_id", pID.String(), "remote_node", s.Conn().RemotePeer())
	}
	// add self ant address
	if len(n.p2pAntAddress) > 0 {
		selfAntAddr, err := MakeMultiaddr(n.p2pAntAddress)
		if err != nil {
			log.Errorw("failed to parse self ant address",
				"ant_address", n.p2pAntAddress, "error", err)
		} else {
			nodeInfo := &gfspp2p.GfSpNode{
				NodeId:    n.node.ID().String(),
				MultiAddr: []string{selfAntAddr.String()},
			}
			pong.Nodes = append(pong.Nodes, nodeInfo)
		}
	}

	pong.SpOperatorAddress = n.baseApp.OperatorAddress()
	signature, err := n.baseApp.GfSpClient().SignP2PPongMsg(context.Background(), pong)
	if err != nil {
		log.Errorw("failed to sign pong msg", "local", s.Conn().LocalPeer(), "remote", s.Conn().RemotePeer(), "error", err)
		return
	}
	pong.Signature = signature
	err = n.sendToPeer(context.Background(), s.Conn().RemotePeer(), PongProtocol, pong)
}

// onPong handles remote node pong response
func (n *Node) onPong(s network.Stream) {
	var (
		peerID = s.Conn().RemotePeer()
		err    error
	)
	defer func() {
		if err != nil {
			n.peers.DeletePeer(peerID)
			log.Warnw("failed to receive pong", "peer_id", peerID, "error", err)
			return
		}
	}()
	pong := &gfspp2p.GfSpPong{}
	if err = s.SetReadDeadline(time.Now().Add(P2PStreamReadTimeout)); err != nil {
		log.Errorw("failed to set read deadline for pong stream", "error", err)
		s.Reset()
		return
	}
	if err = ggio.NewFullReader(s, MaxP2PMessageSize).ReadMsg(pong); err != nil {
		log.Errorw("failed to read pong msg from stream", "error", err)
		s.Reset()
		return
	}
	s.Close()

	// log.Debugf("%s received pong request from %s.", s.Conn().LocalPeer(), s.Conn().RemotePeer())

	err = n.checkSender(pong)
	if err != nil {
		log.Warnw("failed to check pong msg sender", "local", s.Conn().LocalPeer(), "remote", s.Conn().RemotePeer(), "error", err)
		return
	}
	n.peers.AddPeer(peerID, pong.SpOperatorAddress, s.Conn().RemoteMultiaddr())

	// pong.Nodes is third-party gossip: addresses the remote peer merely
	// claims to know about, not addresses we've directly verified over a
	// signed connection the way peerID's own address just was above. Store
	// them with a bounded TTL rather than peerstore.PermanentAddrTTL, so an
	// entry seeded by a malicious or buggy peer ages out instead of
	// accumulating in the peerstore forever.
	for _, node := range pong.Nodes {
		pID, err := peer.Decode(node.NodeId)
		if err != nil {
			continue
		}
		var addrs []ma.Multiaddr
		for _, maddr := range node.MultiAddr {
			addr, err := ma.NewMultiaddr(maddr)
			if err != nil {
				continue
			}
			addrs = append(addrs, addr)
		}
		n.node.Peerstore().AddAddrs(pID, addrs, peerstore.AddressTTL)
		// log.Debugw("receive node from remote", "remote_node", s.Conn().RemotePeer(), "node_id", pID)
	}
}
