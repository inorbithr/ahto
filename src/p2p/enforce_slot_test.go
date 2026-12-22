package p2p

import (
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/testwait"
)

// allowOnlyPeers makes the admin's policy allow exactly the given peer ids and nobody else.
// It drives the admit/expire transition without waiting on a real clock.
func allowOnlyPeers(nd *Node, ids ...string) {
	peers := make([]Peer, len(ids))
	for i, id := range ids {
		peers[i] = Peer{ID: id}
	}
	nd.g.policy.Store(NewPolicy(nd.ID(), Network{ID: "acme", Peers: peers}, nil))
}

// Control: a peer the policy no longer allows loses its connection when enforce runs, as
// long as it holds no pairing slot.
func TestDeniedMemberConnectionClosedByEnforce(t *testing.T) {
	r := newPairRig(t)
	jid := r.joiner.ID()

	allowOnlyPeers(r.admin, jid.String()) // the joiner is a live member
	r.connect(t)
	testwait.Eventually(t, "the admin holds the member connection", func() bool {
		return connected(r.admin, jid)
	})
	if r.admin.pair.lookup(jid) != nil {
		t.Fatal("the member connection registered as pairing")
	}

	allowOnlyPeers(r.admin) // the admission ends: the policy denies the joiner
	r.admin.enforce()
	testwait.Eventually(t, "enforce closes the denied member", func() bool {
		return !connected(r.admin, jid)
	})
}

// A pairing slot covers only its own connection: when a peer's admission has ended, enforce
// closes the peer's member connection and leaves the slot's connection to the slot.
func TestEnforceKeepsOnlyThePairingSlotsConnection(t *testing.T) {
	r := newPairRig(t)
	jid := r.joiner.ID()

	// 1. The joiner is a live member and opens a member connection (A).
	allowOnlyPeers(r.admin, jid.String())
	r.connect(t)
	testwait.Eventually(t, "the admin holds the member connection", func() bool {
		return connected(r.admin, jid)
	})
	if r.admin.pair.lookup(jid) != nil {
		t.Fatal("the member connection registered as pairing")
	}
	// Let the connection's own event run while the policy still allows the peer.
	time.Sleep(500 * time.Millisecond)
	a := r.admin.h.Network().ConnsToPeer(jid)
	if len(a) != 1 {
		t.Fatalf("want one member connection to settle, got %d", len(a))
	}
	connA := a[0] // the old member connection

	// 2. The admission ends: the policy denies the joiner.
	allowOnlyPeers(r.admin)

	// 3. A live invite is out and a second connection of the same identity arrives: it is
	//    let in as a pairing slot (connection B).
	r.live(t, iid(1), time.Minute)
	r.secondConn(t)
	testwait.Eventually(t, "the second connection registers as a pairing slot", func() bool {
		return r.admin.pair.lookup(jid) != nil
	})
	testwait.Eventually(t, "the admin holds two connections to the peer", func() bool {
		return len(r.admin.h.Network().ConnsToPeer(jid)) == 2
	})

	// 4. enforce closes the member connection (A); the slot's connection stays open.
	r.admin.enforce()
	left := r.admin.h.Network().ConnsToPeer(jid)
	if len(left) != 1 || left[0] == connA || !connA.IsClosed() {
		t.Fatalf("want only the slot's connection left, got %d open, member connection closed: %v", len(left), connA.IsClosed())
	}
	if r.admin.pair.lookup(jid) == nil {
		t.Fatal("the pairing slot ended with the member connection")
	}
}
