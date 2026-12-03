package authority

import (
	"context"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/hashicorp/raft"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/net/gostream"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
)

// Layer is Raft's stream layer over libp2p, for raft.NewNetworkTransport: a stream on the
// authority protocol is a connection and a peer ID is a server address. Only voters get one.
type Layer struct {
	net.Listener
	h       host.Host
	network string
	log     *p2p.LogV2
	boot    []peer.ID
}

// Listen opens the layer on h for the group whose log is log. boot is the voter set until
// the log holds an epoch certificate, the same list Raft is bootstrapped with.
func Listen(h host.Host, network string, log *p2p.LogV2, boot ...peer.ID) (*Layer, error) {
	ln, err := gostream.Listen(h, p2p.Proto(network, "authority"))
	if err != nil {
		return nil, err
	}
	return &Layer{Listener: ln, h: h, network: network, log: log, boot: boot}, nil
}

// voter reports whether id is in the group's voter set: a key of the current epoch
// certificate, read through the log's snapshot pointer, or a bootstrap voter before the
// first. It is the one place that decides who may speak for the group, here and on the
// lease protocol, and it allocates nothing.
func (l *Layer) voter(id peer.ID) bool { return l.holds(l.log.Snapshot().Cert(), id) }

// holds reports whether id is a voter under c.
func (l *Layer) holds(c p2p.Cert, id peer.ID) bool { return named(c, l.boot, id) }

// named reports whether id is a voter under c, or one of boot before the first certificate.
func named(c p2p.Cert, boot []peer.ID, id peer.ID) bool {
	if c.Epoch > 0 {
		return c.Holds(id)
	}
	return slices.Contains(boot, id)
}

// cut resets every authority stream of a peer that is no longer a voter, so a certificate
// that removes a voter ends the streams it holds, not only the ones it opens next.
func (l *Layer) cut() {
	p := p2p.Proto(l.network, "authority")
	for _, c := range l.h.Network().Conns() {
		if l.voter(c.RemotePeer()) {
			continue
		}
		for _, s := range c.GetStreams() {
			if s.Protocol() == p {
				_ = s.Reset()
			}
		}
	}
}

// Accept returns the next stream from a voter and resets every other one.
func (l *Layer) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if s, ok := c.(network.Stream); ok && l.voter(s.Conn().RemotePeer()) {
			return &voterConn{Conn: c, s: s, l: l}, nil
		} else if ok {
			_ = s.Reset()
		}
	}
}

// redial forgets the swarm's dial backoff for the voter id, so the next stream really dials.
// One failed dial (two voters that dial each other at once can fail the TLS handshake) would
// otherwise bar every stream to that voter for 5 s, and up to 5 min after more failures, while
// its Raft retries, the lease and the co-sign all give up at once. A voter is dialed no faster
// than the retries of those callers: Raft backs off, the lease retries every L/16.
func (l *Layer) redial(id peer.ID) {
	if s, ok := l.h.Network().(interface{ Backoff() *swarm.DialBackoff }); ok {
		s.Backoff().Clear(id)
	}
}

// Dial opens a stream to the voter whose ID is address.
func (l *Layer) Dial(address raft.ServerAddress, timeout time.Duration) (net.Conn, error) {
	id, err := peer.Decode(string(address))
	if err != nil {
		return nil, err
	}
	if !l.voter(id) {
		return nil, fmt.Errorf("authority: %s is not a voter", id)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	l.redial(id)
	c, err := gostream.Dial(ctx, l.h, id, p2p.Proto(l.network, "authority"))
	if err != nil {
		return nil, err
	}
	s, ok := c.(network.Stream)
	if !ok {
		return c, nil
	}
	return &voterConn{Conn: c, s: s, l: l}, nil
}

// voterConn is an authority stream that asks the layer on every read and write whether its
// peer is still a voter, and resets itself when it is not. A certificate that removes a voter
// then ends the streams it holds on their next use, without waiting for the lease's cut.
type voterConn struct {
	net.Conn
	s network.Stream
	l *Layer
}

// ok resets the stream and returns false when its peer is no longer a voter.
func (c *voterConn) ok() bool {
	if c.l.voter(c.s.Conn().RemotePeer()) {
		return true
	}
	_ = c.s.Reset()
	return false
}

func (c *voterConn) Read(b []byte) (int, error) {
	if !c.ok() {
		return 0, network.ErrReset
	}
	n, err := c.Conn.Read(b)
	if err == nil && !c.ok() {
		return 0, network.ErrReset
	}
	return n, err
}

func (c *voterConn) Write(b []byte) (int, error) {
	if !c.ok() {
		return 0, network.ErrReset
	}
	return c.Conn.Write(b)
}
