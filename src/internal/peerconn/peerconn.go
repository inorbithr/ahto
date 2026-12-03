// Package peerconn wraps a libp2p stream so every read and write asks whether its peer may
// still use it, and resets the stream when not. The authority layer (is the peer a voter)
// and the members sync (does the policy still allow the peer) share it, so a change that
// removes a peer ends the streams it holds on their next use, not only the ones it opens.
package peerconn

import (
	"net"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
)

// Conn is a stream that asks allow about its remote peer before each read and write, and
// after each read, and resets itself when allow says no.
type Conn struct {
	network.Stream
	allow func(peer.ID) bool
}

// Wrap returns s checked by allow. allow runs on every read and write, so it must be cheap
// and safe to call from several goroutines; it may also act once on a denial (log, close).
func Wrap(s network.Stream, allow func(peer.ID) bool) *Conn { return &Conn{Stream: s, allow: allow} }

// ok resets the stream and returns false when its peer is no longer allowed.
func (c *Conn) ok() bool {
	if c.allow(c.Conn().RemotePeer()) {
		return true
	}
	_ = c.Reset()
	return false
}

// Read reads from the stream, or returns network.ErrReset when the peer is not allowed.
func (c *Conn) Read(b []byte) (int, error) {
	if !c.ok() {
		return 0, network.ErrReset
	}
	n, err := c.Stream.Read(b)
	if err == nil && !c.ok() {
		return 0, network.ErrReset
	}
	return n, err
}

// Write writes to the stream, or returns network.ErrReset when the peer is not allowed.
func (c *Conn) Write(b []byte) (int, error) {
	if !c.ok() {
		return 0, network.ErrReset
	}
	return c.Stream.Write(b)
}

// LocalAddr and RemoteAddr make Conn a net.Conn for Raft's transport; a stream that is not
// one has no address to give.
func (c *Conn) LocalAddr() net.Addr {
	if n, ok := c.Stream.(net.Conn); ok {
		return n.LocalAddr()
	}
	return nil
}

func (c *Conn) RemoteAddr() net.Addr {
	if n, ok := c.Stream.(net.Conn); ok {
		return n.RemoteAddr()
	}
	return nil
}
