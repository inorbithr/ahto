package p2p

import (
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/testwait"
)

// A node the v2 log removed stays removed when that log can no longer be read here, also when the
// v1 log still lists it live or the node is a pinned bootstrap peer.
func TestRemovedNodeStaysOutWhenLogIsBlocked(t *testing.T) {
	for _, how := range []string{"v1 member", "bootstrap pin"} {
		t.Run(how, func(t *testing.T) {
			allowNewestReader(t)
			f, id, adm := admitted(t)
			f.log.pretend(ReaderVersion-1, 0)
			key, _, l := testMeshCA(t)
			n := Network{ID: "acme"}
			if how == "v1 member" {
				admit(t, l, key, id, "laptop")
			} else {
				n.Bootstrap = []string{"/ip4/127.0.0.1/tcp/1/p2p/" + id.String()}
			}
			p := NewPolicy(randomID(t), n, l)
			p.v2 = f.log
			if !p.Allowed(id) {
				t.Fatal("control: a live node is refused")
			}
			f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(id), hashOf(adm)}})
			if p.Allowed(id) {
				t.Fatal("control: a removed node is allowed while the log is readable")
			}
			f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: ReaderVersion})
			if p.Allowed(id) {
				t.Error("the removed node is allowed again once the log needs a newer reader")
			}
			if p.Allowed(randomID(t)) {
				t.Error("control: a stranger is allowed")
			}
		})
	}
}

// The same with two real hosts: the removed node's redial.
func TestRemovedNodeRedialWhenLogIsBlocked(t *testing.T) {
	allowNewestReader(t)
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeClient)
	b := keyFor(t, sb)
	keyFor(t, sa)
	pin := []string{"/ip4/127.0.0.1/tcp/1/p2p/" + b.String()}
	a := start(t, sa, Network{ID: "acme", Bootstrap: pin})
	f := newV2(t)
	f.log.pretend(ReaderVersion-1, 0)
	f.add(t, f.admin, Draft{Kind: KindPerson, F: [][]byte{[]byte("p1"), []byte("Ada")}})
	adm := f.add(t, f.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(b), []byte("laptop"), []byte("p1")}})
	a.Follow(f.log)
	nb := start(t, sb, Network{ID: "acme", Bootstrap: []string{addr(t, a, "tcp")}})
	if err := nb.Start(t.Context()); err != nil {
		t.Fatalf("control: a live node did not get in: %v", err)
	}
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(b), hashOf(adm)}})
	testwait.Eventually(t, "cut", func() bool { return !connected(a, b) && !connected(nb, a.ID()) })
	if err := nb.Start(t.Context()); err == nil {
		t.Fatal("control: the removed node got back in while the log is readable")
	}
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: ReaderVersion})
	if err := nb.Start(t.Context()); err == nil && connected(a, b) {
		t.Error("the removed node reconnected once the log needs a newer reader")
	}
}

// The other reads of the same fallback: phone and circuit admission, repository shares, relay
// reservations. A node that was live when the log stopped being readable stays reachable.
func TestRemovedNodeRolesWhenLogIsBlocked(t *testing.T) {
	allowNewestReader(t)
	f, id, adm := admitted(t)
	f.log.pretend(ReaderVersion-1, 0)
	key, _, l := testMeshCA(t)
	admit(t, l, key, id, "laptop")
	kept := randomID(t)
	admit(t, l, key, kept, "kept")
	f.add(t, f.admin, Draft{Kind: KindAdmit, F: [][]byte{[]byte(kept), []byte("kept"), []byte("p1")}})
	p := NewPolicy(randomID(t), Network{ID: "acme"}, l)
	p.v2 = f.log
	f.add(t, f.admin, Draft{Kind: KindRevokeNode, F: [][]byte{[]byte(id), hashOf(adm)}})
	check := func(when string) {
		now := time.Now()
		for name, got := range map[string]bool{"liveMember": p.liveMember(id, now), "memberNode": p.memberNode(id, now), "allowReserve": p.allowReserve(id, now)} {
			if got {
				t.Errorf("%s: %s is true for the removed node", when, name)
			}
		}
		if !p.Allowed(kept) || !p.liveMember(kept, now) {
			t.Errorf("%s: control: the live node is refused", when)
		}
	}
	check("readable")
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: ReaderVersion})
	check("blocked")
}

// A node whose admission has run out stays out as well, also when its time comes after the log
// stopped being readable: the end was signed and read, and a later extension cannot be known.
func TestExpiredNodeStaysOutWhenLogIsBlocked(t *testing.T) {
	allowNewestReader(t)
	f, _, _ := admitted(t)
	f.log.pretend(ReaderVersion-1, 0)
	key, _, l := testMeshCA(t)
	over, open := randomID(t), randomID(t)
	for id, end := range map[peer.ID]time.Time{over: time.Now().Add(-time.Hour), open: time.Now().Add(time.Hour)} {
		admit(t, l, key, id, "laptop")
		f.add(t, f.admin, Draft{Kind: KindAdmit, Expires: uint64(end.Unix()), F: [][]byte{[]byte(id), []byte("laptop"), []byte("p1")}})
	}
	p := NewPolicy(randomID(t), Network{ID: "acme"}, l)
	p.v2 = f.log
	check := func(when string) {
		now := time.Now()
		if p.Allowed(over) || p.liveMember(over, now) || p.memberNode(over, now) || p.allowReserve(over, now) {
			t.Errorf("%s: the node whose time ran out is let in", when)
		}
		if !p.Allowed(open) || !p.liveMember(open, now) {
			t.Errorf("%s: control: the node whose time has not come is refused", when)
		}
	}
	check("readable")
	f.add(t, f.admin, Draft{Kind: KindMinReader, Arg: ReaderVersion})
	check("blocked")
	now := time.Now()
	if live, named := f.log.Snapshot().AdmitsAt(open, now); live || named {
		t.Errorf("blocked, before its end: live %v, named %v, want the older rules to decide", live, named)
	}
	if live, named := f.log.Snapshot().AdmitsAt(open, now.Add(2*time.Hour)); live || !named {
		t.Errorf("blocked, after its end: live %v, named %v, want refused by name", live, named)
	}
}

// BenchmarkPolicyAllowedV2 is the gater's question about one node, asked on every connection.
func BenchmarkPolicyAllowedV2(b *testing.B) {
	for _, how := range []string{"readable", "blocked"} {
		b.Run(how, func(b *testing.B) {
			allowNewestReader(b)
			f, id, _ := admitted(b)
			f.log.pretend(ReaderVersion-1, 0)
			key, _, l := testMeshCA(b)
			admit(b, l, key, id, "laptop")
			p := NewPolicy(randomID(b), Network{ID: "acme"}, l)
			p.v2 = f.log
			if how == "blocked" {
				f.add(b, f.admin, Draft{Kind: KindMinReader, Arg: ReaderVersion})
			}
			b.ReportAllocs()
			for b.Loop() {
				if !p.Allowed(id) {
					b.Fatal("a live node is refused")
				}
			}
		})
	}
}
