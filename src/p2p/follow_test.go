package p2p

import (
	"testing"
	"time"
)

// A peer the v2 log names is decided by the log alone: a v2 revoke beats a live v1 admit
// and a bootstrap pin. A peer the log does not name, and a log that cannot decide, fall
// back to the older rules.
func TestPolicyFollowsV2(t *testing.T) {
	f, id, adm := admitted(t)
	key, _, l := testMeshCA(t)
	admit(t, l, key, id, "laptop")
	other := randomID(t)
	admit(t, l, key, other, "desk")
	self := randomID(t)
	n := Network{ID: "acme", Bootstrap: []string{"/ip4/127.0.0.1/tcp/1/p2p/" + id.String()}}

	p := NewPolicy(self, n, l)
	p.v2 = f.log
	if !p.Allowed(id) || !p.Allowed(other) {
		t.Fatalf("live in both %v, only in v1 %v; want true, true", p.Allowed(id), p.Allowed(other))
	}
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(id), hashOf(adm)}})
	if p.Allowed(id) {
		t.Error("a v2 revoke did not beat the v1 admit and the bootstrap pin")
	}
	if !NewPolicy(self, n, l).Allowed(id) {
		t.Error("without the v2 log the v1 admit decides")
	}
	if !p.Allowed(other) || p.Allowed(randomID(t)) {
		t.Error("a peer the v2 log does not name must fall back to the v1 log")
	}

	for name, s := range map[string]*Snapshot{"no snapshot": nil, "a blocked log": {blocked: true}} {
		if live, named := s.Admits(id); live || named {
			t.Errorf("%s: Admits = %v, %v; want false, false", name, live, named)
		}
	}
}

// A node that follows the v2 log closes an open connection the moment the log revokes the
// peer, without waiting for the next enforce tick, and refuses its redial.
func TestFollowRevokeCloses(t *testing.T) {
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeClient)
	b := keyFor(t, sb)
	keyFor(t, sa)
	a := start(t, sa, Network{ID: "acme"})
	f := newV2(t)
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	adm := f.add(t, f.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(b), []byte("laptop"), []byte("p1")}})
	a.Follow(f.log)

	nb := start(t, sb, Network{ID: "acme", Bootstrap: []string{addr(t, a, "tcp")}})
	if err := nb.Start(t.Context()); err != nil {
		t.Fatalf("a peer the v2 log admits did not get in: %v", err)
	}
	if !connected(a, b) {
		t.Fatalf("a sees %v", a.Peers())
	}

	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(b), hashOf(adm)}})
	deadline := time.Now().Add(EnforceEvery / 10)
	for connected(a, b) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if connected(a, b) {
		t.Fatal("a revoked peer stayed connected")
	}
	// The revoked side sees the close a moment later. Until it does, its Connect reuses the
	// dying connection and returns nil, so wait for it before the redial.
	for connected(nb, a.ID()) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := nb.Start(t.Context()); err == nil {
		t.Error("a revoked peer got back in")
	}
}
