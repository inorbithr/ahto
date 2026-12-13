package p2p

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
)

// RevokedNoticeTimeout bounds a revoked notice (RFC 0051, "A revoked peer learns why"): the node
// waits this long for the peer to take it before it closes the connection, and a node that
// receives one reads for this long.
const RevokedNoticeTimeout = 2 * time.Second

// revokedNoticeLimit is the most bytes of a notice either side reads: one entry is about 400.
const revokedNoticeLimit = 4 << 10

// ErrNotRevoked is a notice that is not a CA-signed revoke of the receiving node.
var ErrNotRevoked = errors.New("p2p: not a signed revoke of this node")

// revokeEntry is the entry that revoked id, when the log says id is revoked and holds that entry.
func (l *Log) revokeEntry(id peer.ID) (Entry, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	m, ok := l.members[id]
	if !ok || !m.Revoked || m.Since >= uint64(len(l.entries)) {
		return Entry{}, false
	}
	return l.entries[m.Since], true
}

// VerifyRevoked says whether e is a revoke of self that this log's CA, or an admin key this log
// holds, signed. The entry stands alone: it is checked against the keys, not the chain, since
// the receiver is behind by definition. An entry older than the receiver's own latest
// admission does not count, so a replayed old revoke cannot undo a later admit.
func (l *Log) VerifyRevoked(e Entry, self peer.ID) error {
	l.mu.RLock()
	defer l.mu.RUnlock()
	switch {
	case e.Action != ActRevoke || e.Network != l.network || e.Peer != self.String():
		return ErrNotRevoked
	case e.Signer != l.ca && !l.admins[e.Signer].now():
		return fmt.Errorf("%w: the signer is not the CA or an admin this log knows", ErrNotRevoked)
	}
	if m, ok := l.members[self]; ok && !m.Revoked && m.Since >= e.Index {
		return fmt.Errorf("%w: the log admitted this node after it", ErrNotRevoked)
	}
	if err := e.verify(); err != nil {
		return fmt.Errorf("%w: %w", ErrNotRevoked, err)
	}
	return nil
}

// revokedProto is the stream protocol of a revoked notice.
func (nd *Node) revokedProto() protocol.ID { return Proto(nd.n.ID, "revoked") }

// tellRevoked is cutIfDenied's way to close a peer the log revoked: it sends the revoke entry on
// the connection the peer already has, waits at most RevokedNoticeTimeout for the peer to take
// it, then closes. It opens no connection and reads nothing from the peer but its close. It
// reports false when it cannot (no entry, node closing), so the caller closes at once. A peer
// that does not speak the protocol answers at once, so the close is not delayed.
func (nd *Node) tellRevoked(id peer.ID) bool {
	if nd.log == nil {
		return false
	}
	e, ok := nd.log.revokeEntry(id)
	if !ok {
		return false
	}
	nd.mu.Lock()
	_, busy := nd.telling.LoadOrStore(id, struct{}{})
	nd.mu.Unlock()
	if busy {
		return true // one notice per peer; it closes the peer
	}
	if !nd.goHeld(func() {
		defer nd.telling.Delete(id)
		nd.sendRevoked(id, e)
		_ = nd.h.Network().ClosePeer(id)
	}) {
		nd.telling.Delete(id)
		return false
	}
	return true
}

func (nd *Node) sendRevoked(id peer.ID, e Entry) {
	ctx, cancel := context.WithTimeout(nd.ctx, RevokedNoticeTimeout)
	defer cancel()
	// No dial: the peer is connected, and the gater would refuse a new connection. A relayed
	// connection is limited, which a phone's often is (streamCtx, limitedProtocols).
	ctx = network.WithNoDial(nd.streamCtx(ctx, "revoked"), "ahto revoked notice")
	st, err := nd.h.NewStream(ctx, id, nd.revokedProto())
	if err != nil {
		return
	}
	defer func() { _ = st.Reset() }()
	_ = st.SetDeadline(time.Now().Add(RevokedNoticeTimeout))
	if json.NewEncoder(st).Encode(e) != nil || st.CloseWrite() != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(st, 1)) // the peer's close: it has read the entry
}

// OnRevoked makes the node take revoked notices: f is called, once per verified notice, with
// the entry that revoked this node. A notice that does not verify against this node's log is
// dropped; so is one that arrives while another is being checked. Call it once, before the
// node can be cut; a phone's session does so at start.
func (nd *Node) OnRevoked(f func(Entry)) {
	if nd.log == nil {
		return
	}
	var busy atomic.Bool
	nd.h.SetStreamHandler(nd.revokedProto(), func(st network.Stream) {
		defer func() { _ = st.Close() }()
		if !busy.CompareAndSwap(false, true) {
			_ = st.Reset()
			return
		}
		defer busy.Store(false)
		_ = st.SetReadDeadline(time.Now().Add(RevokedNoticeTimeout))
		var e Entry
		if json.NewDecoder(io.LimitReader(st, revokedNoticeLimit)).Decode(&e) != nil {
			_ = st.Reset()
			return
		}
		if nd.log.VerifyRevoked(e, nd.h.ID()) != nil {
			_ = st.Reset()
			return
		}
		f(e)
	})
}
