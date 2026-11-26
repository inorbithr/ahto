package authority

import (
	"context"
	"net"
	"time"

	"github.com/0x19/ahto/src/p2p"
	"github.com/hashicorp/raft"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/net/gostream"
)

// Layer is Raft's stream layer over libp2p, for raft.NewNetworkTransport: a stream on the
// authority protocol is a connection and a peer ID is a server address. Only voters get one.
type Layer struct {
	net.Listener
	h       host.Host
	network string
	voter   func(peer.ID) bool
}

// Listen opens the layer on h. voter says whether a peer is in the group's voter set; it is
// the one place that decides who may speak for the group, here and on the lease protocol.
func Listen(h host.Host, network string, voter func(peer.ID) bool) (*Layer, error) {
	ln, err := gostream.Listen(h, p2p.Proto(network, "authority"))
	if err != nil {
		return nil, err
	}
	return &Layer{Listener: ln, h: h, network: network, voter: voter}, nil
}

// Voters is a voter func over a fixed set of peers.
func Voters(ids ...peer.ID) func(peer.ID) bool {
	set := make(map[peer.ID]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return func(id peer.ID) bool { return set[id] }
}

// Accept returns the next stream from a voter and resets every other one.
func (l *Layer) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if s, ok := c.(network.Stream); ok && l.voter(s.Conn().RemotePeer()) {
			return c, nil
		} else if ok {
			_ = s.Reset()
		}
	}
}

// Dial opens a stream to the peer whose ID is address.
func (l *Layer) Dial(address raft.ServerAddress, timeout time.Duration) (net.Conn, error) {
	id, err := peer.Decode(string(address))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return gostream.Dial(ctx, l.h, id, p2p.Proto(l.network, "authority"))
}
