package p2p

import (
	"context"
	"crypto/ed25519"
	"encoding/binary"
	"errors"
	"io"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
)

// removalDomain is the SignDomain domain of a removal ack (RFC 0059, section 6).
const removalDomain = "ahto/removal-ack/v1\n"

// RemovalAckTimeout bounds one ack: the sender's dial and write, and the receiver's read.
const RemovalAckTimeout = 2 * time.Second

// removalBody is the signed part of an ack: the removal id and the head hash it was applied
// at, then three big-endian int64 (applied and cut as unix milliseconds on the peer's clock,
// and the peer's own milliseconds from the entry to the cut).
const removalBody = 32 + 32 + 3*8

// RemovalAck is what a node tells the authority once it has applied a removal: that it holds
// the entry, when its cut finished, and how long that took on its own clock, which has no
// skew in it. It is a receipt, so it is signed by the node key and written to no log: a log
// entry per peer per removal would grow the log by the size of the network.
type RemovalAck struct {
	ID        [32]byte // the removal: the SHA-256 of its entry
	Head      [32]byte // the head hash of the log the node applied it at
	AppliedMs int64    // unix milliseconds on the node's clock, when it held the entry
	CutMs     int64    // unix milliseconds on the node's clock, when its cut finished
	LocalMs   int64    // milliseconds from the node's first sight of the entry to the cut
}

func (a RemovalAck) body() []byte {
	b := make([]byte, 0, removalBody)
	b = append(append(b, a.ID[:]...), a.Head[:]...)
	b = binary.BigEndian.AppendUint64(b, uint64(a.AppliedMs))  //nolint:gosec // a time
	b = binary.BigEndian.AppendUint64(b, uint64(a.CutMs))      //nolint:gosec // a time
	return binary.BigEndian.AppendUint64(b, uint64(a.LocalMs)) //nolint:gosec // a duration
}

func parseAck(b []byte) RemovalAck {
	var a RemovalAck
	copy(a.ID[:], b[:32])
	copy(a.Head[:], b[32:64])
	a.AppliedMs = int64(binary.BigEndian.Uint64(b[64:])) //nolint:gosec // as body
	a.CutMs = int64(binary.BigEndian.Uint64(b[72:]))     //nolint:gosec // as body
	a.LocalMs = int64(binary.BigEndian.Uint64(b[80:]))   //nolint:gosec // as body
	return a
}

func (nd *Node) removalProto() protocol.ID { return Proto(nd.n.ID, "removal") }

// SendRemovalAck sends a, signed with the node key, to the authority peer to over a stream of
// its own (limitedProtocols names it, so a relayed connection carries it). It makes no
// retry: the receipt shows a peer whose ack did not arrive.
func (nd *Node) SendRemovalAck(ctx context.Context, to peer.ID, a RemovalAck) error {
	k, err := Ed25519(nd.h.Peerstore().PrivKey(nd.h.ID()))
	if err != nil {
		return err
	}
	body := a.body()
	sig, err := SignDomain(k, removalDomain, body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, RemovalAckTimeout)
	defer cancel()
	st, err := nd.h.NewStream(nd.streamCtx(ctx, "removal"), to, nd.removalProto())
	if err != nil {
		return err
	}
	defer func() { _ = st.Reset() }()
	_ = st.SetDeadline(time.Now().Add(RemovalAckTimeout))
	if _, err := st.Write(append(body, sig...)); err != nil || st.CloseWrite() != nil {
		return errors.Join(err, errors.New("p2p: the removal ack was not sent"))
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(st, 1)) // the authority's close: it has read the ack
	return nil
}

// OnRemovalAck makes the node take removal acks: f is called, once per ack, with the peer
// that sent it and what it said. An ack is dropped unless the log names its sender live and
// the sender's own key signed it. Call it once, on the node that keeps receipts.
func (nd *Node) OnRemovalAck(f func(peer.ID, RemovalAck)) {
	nd.h.SetStreamHandler(nd.removalProto(), func(st network.Stream) {
		defer func() { _ = st.Close() }()
		_ = st.SetReadDeadline(time.Now().Add(RemovalAckTimeout))
		var buf [removalBody + ed25519.SignatureSize]byte
		if _, err := io.ReadFull(st, buf[:]); err != nil {
			_ = st.Reset()
			return
		}
		from := st.Conn().RemotePeer()
		pub, ok := IDKey(from)
		if !ok || !nd.Allowed(from) || !VerifyDomain(TagEd25519([]byte(pub)), removalDomain, buf[:removalBody], buf[removalBody:]) {
			_ = st.Reset()
			return
		}
		f(from, parseAck(buf[:removalBody]))
	})
}
