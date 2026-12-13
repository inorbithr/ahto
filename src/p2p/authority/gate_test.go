package authority

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/p2p"
)

// A voter the node no longer allows (a peer the log revoked, in its notice window, RFC 0051) is
// refused by every handler of the group with the real handlers registered: the lease, the
// co-sign and the authority stream. The same peer is answered by all three while it is allowed,
// so each refusal is the gate and not a handler that was never there.
func TestGateRefusesARevokedVoter(t *testing.T) {
	_, ms := cluster(t, 3, 3)
	lead := leader(t, ms...)
	fol := others(lead, ms)[0]
	NewGuardian(openRoot(t, t.TempDir()), "acme", guardians[0]).Serve(lead.ly)
	var open atomic.Bool
	open.Store(true)
	fid := fol.nd.ID()
	lead.ly.Gate(func(id peer.ID) bool { return id != fid || open.Load() })

	nonce := make([]byte, nonceLen)
	cosign := func() error { // a status frame answers; a reset is the refusal
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		s, err := fol.nd.Host().NewStream(ctx, lead.nd.ID(), p2p.Proto("acme", "cosign"))
		if err != nil {
			return err
		}
		defer func() { _ = s.Reset() }()
		_ = s.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := s.Write(p2p.AppendFrame(nil, []byte{cosignVersion, 0})); err != nil {
			return err
		}
		_, err = p2p.ReadFrame(s, maxCosign)
		return err
	}
	if _, err := fol.le.ask(lead.nd.ID(), nonce); err != nil {
		t.Fatalf("the lease answered no one while the peer was allowed: %v", err)
	}
	if err := cosign(); err != nil {
		t.Fatalf("the co-sign answered no one while the peer was allowed: %v", err)
	}

	open.Store(false) // the log revoked the peer; its connection is still open
	if _, err := fol.le.ask(lead.nd.ID(), nonce); err == nil {
		t.Fatal("the lease answered a peer the node no longer allows")
	}
	if err := cosign(); err == nil {
		t.Fatal("the co-sign answered a peer the node no longer allows")
	}
	if lead.ly.voter(fid) {
		t.Fatal("the layer still names the peer a voter")
	}
	// The authority stream: opened by the peer, reset by Accept before Raft reads a byte.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	s, err := fol.nd.Host().NewStream(ctx, lead.nd.ID(), p2p.Proto("acme", "authority"))
	if err == nil {
		defer func() { _ = s.Reset() }()
		_ = s.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = s.Write([]byte{0})
		if _, err := s.Read(make([]byte, 1)); err == nil {
			t.Fatal("the authority stream answered a peer the node no longer allows")
		}
	}
}
