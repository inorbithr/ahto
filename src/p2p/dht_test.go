package p2p

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipfs/go-cid"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/peerstore"
	"github.com/libp2p/go-libp2p/core/routing"
	ma "github.com/multiformats/go-multiaddr"
	"github.com/rs/zerolog"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/testwait"
)

func inTable(nd *Node, id peer.ID) bool {
	return slices.Contains(nd.dht.RoutingTable().ListPeers(), id)
}

// Members find each other through the network's private DHT: C knows only the bootstrap
// node A and is never given B's address, yet finds B and connects to it directly.
func TestDHTFindsMembers(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb, sc := testSettings(t, ModeServer), testSettings(t, ModeServer), testSettings(t, ModeClient)
	a, b, c := keyFor(t, sa), keyFor(t, sb), keyFor(t, sc)
	admit(t, l, key, a, "bootstrap")
	admit(t, l, key, b, "server-b")
	admit(t, l, key, c, "laptop-c")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	onA := net
	onA.Bootstrap = []string{addr(t, na, "tcp")}

	// A lookup waits for a peer to ask: with an empty table there is none.
	done, cancel := context.WithCancel(t.Context())
	cancel()
	if na.awaitRouting(done) {
		t.Fatal("a found a peer to ask in an empty routing table")
	}
	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "a holds b in its routing table", func() bool { return inTable(na, b) })
	if !na.awaitRouting(done) {
		t.Fatal("a waits although b is in its routing table")
	}

	nc := start(t, sc, onA)
	if len(nc.h.Peerstore().Addrs(b)) != 0 {
		t.Fatal("c knew b's address before it asked")
	}
	if err := nc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := nc.Log().Len(); n != l.Len() {
		t.Fatalf("c holds %d entries when Start returns, want %d", n, l.Len())
	}
	// C joined with no log, so it learns B only from the fetched log, then finds and dials
	// B through the DHT on its own.
	testwait.Eventually(t, "c connects to b directly", func() bool { return connected(nc, b) })

	ctx := t.Context()
	var ai peer.AddrInfo
	testwait.Eventually(t, "c finds b through the dht", func() bool {
		var err error
		ai, err = nc.FindPeer(ctx, b)
		return err == nil && len(ai.Addrs) > 0
	})
	if ai.ID != b {
		t.Fatalf("found %s, want %s", ai.ID, b)
	}
	if nc.Self().Routing == 0 || na.Self().Routing == 0 {
		t.Errorf("routing tables: c %d, a %d", nc.Self().Routing, na.Self().Routing)
	}
	// A log update makes every node dial the members it lacks again: with C cut off from
	// B and B's address forgotten, a new admission on A brings C back to B through the DHT.
	// B may dial C the moment the link is cut, so the cut is repeated until it is seen to hold.
	testwait.Eventually(t, "c drops b", func() bool {
		_ = nc.h.Network().ClosePeer(b)
		nc.h.Peerstore().ClearAddrs(b)
		return !connected(nc, b)
	})
	admit(t, l, key, randomID(t), "laptop-d")
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	if _, err := na.ReloadLog(); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "c fetches the new entry", func() bool { return nc.Log().Len() == l.Len() })
	testwait.Eventually(t, "c dials b again", func() bool { return connected(nc, b) })

	// A member that moved before its peerstore address expired, and is still in C's
	// routing table: the dial to the stale address fails, the DHT lookup dials B there
	// too and leaves it out as unreachable, and A's answer tells C where B is now. B is
	// put back in the table each time, as a failed query takes it out, and the first
	// attempt with B apart must reach it. B forgets C's address
	// so it does not redial; if anything reconnects the two first, the case starts over.
	stale := ma.StringCast("/ip4/127.0.0.1/tcp/1")
	testwait.Eventually(t, "c reaches b through the dht after a stale address", func() bool {
		_ = nc.h.Network().ClosePeer(b)
		nb.h.Peerstore().ClearAddrs(nc.h.ID())
		nc.h.Peerstore().ClearAddrs(b)
		nc.h.Peerstore().AddAddr(b, stale, peerstore.TempAddrTTL)
		if _, err := nc.dht.RoutingTable().TryAddPeer(b, true, false); err != nil {
			t.Fatal(err)
		}
		if connected(nc, b) {
			return false
		}
		dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if err := nc.connect(dctx, peer.AddrInfo{ID: b}); err != nil {
			t.Fatalf("c does not reach b after a stale address: %v", err)
		}
		return true
	})

	// The DHT routes peers only: it stores no values and no provider records.
	if err := nc.dht.PutValue(ctx, "/ahto/x", []byte("v")); !errors.Is(err, routing.ErrNotSupported) {
		t.Errorf("PutValue = %v, want ErrNotSupported", err)
	}
}

// A stranger never enters the routing table, a revoked member leaves it, and a node of
// another network, though its keys are valid here, gets no DHT answer.
func TestDHTAdmission(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb, sx, so := testSettings(t, ModeServer), testSettings(t, ModeServer), testSettings(t, ModeServer), testSettings(t, ModeServer)
	a, b, x, o := keyFor(t, sa), keyFor(t, sb), keyFor(t, sx), keyFor(t, so)
	admit(t, l, key, a, "bootstrap")
	admit(t, l, key, b, "server-b")
	admit(t, l, key, o, "other-net")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	onA := net
	onA.Bootstrap = []string{addr(t, na, "tcp")}

	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "a holds b", func() bool { return inTable(na, b) })

	// X holds valid keys but is no member: A refuses it and the table stays without it.
	if err := start(t, sx, onA).Start(t.Context()); err == nil {
		t.Error("a stranger got in")
	}
	if inTable(na, x) {
		t.Error("a stranger is in the routing table")
	}

	// O is a member, but its DHT is another network's: it connects, yet shares no DHT
	// protocol with A, so nothing is exchanged either way.
	other := Network{ID: "other", KeyFile: "acme.key", Bootstrap: onA.Bootstrap, Peers: []Peer{{ID: a.String()}, {ID: b.String()}}}
	no := start(t, so, other)
	if err := no.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := no.FindPeer(t.Context(), b); err == nil {
		t.Error("a node of another network got a dht answer")
	}
	if no.RoutingTableSize() != 0 || inTable(na, o) {
		t.Errorf("tables mixed: other %d, a holds o %v", no.RoutingTableSize(), inTable(na, o))
	}
	for _, p := range na.Host().Mux().Protocols() {
		if strings.Contains(string(p), "/ahto/other/") {
			t.Errorf("a speaks %s", p)
		}
	}

	// Revoking B drops it from A's table, not only from its connections.
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: b.String()}); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	if _, err := na.ReloadLog(); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "b leaves a's routing table", func() bool { return !inTable(na, b) })
	time.Sleep(200 * time.Millisecond)
	if inTable(na, b) {
		t.Error("b came back into the routing table")
	}
}

// With dht: false the node starts no DHT: it speaks no DHT protocol and FindPeer says so.
func TestDHTOff(t *testing.T) {
	s := testSettings(t, ModeServer)
	s.DHT = off()
	keyFor(t, s)
	nd := start(t, s, Network{ID: "acme"})
	if nd.dht != nil || nd.RoutingTableSize() != 0 || nd.Self().Routing != 0 {
		t.Error("a dht is running")
	}
	if _, err := nd.FindPeer(t.Context(), randomID(t)); err == nil {
		t.Error("FindPeer worked with the dht off")
	}
	for _, p := range nd.Host().Mux().Protocols() {
		if strings.Contains(string(p), "kad") {
			t.Errorf("speaks %s", p)
		}
	}
	on := testSettings(t, ModeServer)
	if on.DHT == nil || !*on.DHT {
		t.Error("dht is not on by default")
	}
}

// More members fail than one run may try: every member is still tried within
// ceil(n/maxMemberDials) runs, a failing member waits longer after each failure up to the
// cap, and a member that stops being a candidate leaves the record.
func TestPickMembers(t *testing.T) {
	const n = 40
	cands := make([]Member, n)
	for i := range cands {
		cands[i] = Member{ID: randomID(t)}
	}
	tried := map[peer.ID]dialTry{}
	seen := map[peer.ID]int{}
	now := time.Unix(1_700_000_000, 0)
	runs := (n + maxMemberDials - 1) / maxMemberDials
	for range runs {
		picked := pickMembers(cands, tried, now)
		picked = picked[:min(len(picked), maxMemberDials)] // the dials a run makes when all fail
		if len(picked) != maxMemberDials {
			t.Fatalf("a run picked %d members, want %d", len(picked), maxMemberDials)
		}
		for _, m := range picked {
			seen[m.ID]++
			tried[m.ID] = tried[m.ID].failed(now)
		}
		now = now.Add(EnforceEvery)
	}
	if len(seen) != n {
		t.Fatalf("%d of %d members tried in %d runs; the first ones starve the rest", len(seen), n, runs)
	}

	// The wait doubles from memberRetryMin and stops at memberRetryMax.
	var d dialTry
	for i, want := range []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 10 * time.Minute, 10 * time.Minute} {
		if d = d.failed(now); d.wait != want || d.fails != i+1 {
			t.Fatalf("failure %d: wait %v fails %d, want %v %d", i+1, d.wait, d.fails, want, i+1)
		}
	}

	// A member inside its wait is not picked; once the wait has passed it is.
	one := []Member{cands[0]}
	tried = map[peer.ID]dialTry{cands[0].ID: d}
	if got := pickMembers(one, tried, now.Add(d.wait-time.Second)); len(got) != 0 {
		t.Fatalf("picked a member inside its wait: %v", got)
	}
	if got := pickMembers(one, tried, now.Add(d.wait)); len(got) != 1 {
		t.Fatalf("a member past its wait was not picked")
	}

	// A member no longer a candidate (reached, revoked, expired) leaves the record.
	tried[cands[1].ID] = d
	pickMembers(one, tried, now)
	if _, ok := tried[cands[1].ID]; ok || len(tried) != 1 {
		t.Fatalf("tried kept %d entries, want only the candidate's", len(tried))
	}
}

// The success line says how a member was reached: from an address the peerstore held, or
// through the DHT. Which side opens a connection is a race (the other member's dial loop,
// or kad-dht's own lookups), so the choice is tested here and not from a node's log.
func TestReachedMsg(t *testing.T) {
	if got := reachedMsg(true); got != "p2p: member reached" {
		t.Errorf("known address: %q", got)
	}
	if got := reachedMsg(false); got != "p2p: member found through the DHT" {
		t.Errorf("no known address: %q", got)
	}
}

// A run spends its dial budget on dials only. A member skipped because there is no peer to
// ask for its address uses none, so a reachable member listed after more than
// maxMemberDials such members is still dialed in the same run, without waiting for a
// routing table that cannot fill.
func TestDialBudgetSkipsUnroutable(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sb, sc := testSettings(t, ModeServer), testSettings(t, ModeServer)
	b, c := keyFor(t, sb), keyFor(t, sc)
	for i := range maxMemberDials + 4 {
		admit(t, l, key, randomID(t), fmt.Sprintf("a-offline-%02d", i))
	}
	admit(t, l, key, b, "z-server-b")
	admit(t, l, key, c, "server-c")
	net := Network{ID: "acme", CA: ca}
	for _, s := range []Settings{sb, sc} {
		if err := l.Save(s.LogPath(net)); err != nil {
			t.Fatal(err)
		}
	}
	nb, nc := start(t, sb, net), start(t, sc, net)
	ai, err := peer.AddrInfoFromString(addr(t, nb, "tcp"))
	if err != nil {
		t.Fatal(err)
	}
	nc.h.Peerstore().AddAddrs(b, ai.Addrs, peerstore.TempAddrTTL)
	nc.goDialMembers()
	testwait.Eventually(t, "c reaches b behind members it has nobody to ask about", func() bool { return connected(nc, b) })
}

// ADR 0016 and .ahto/security.vex.yaml say GO-2024-3218 (CVE-2023-26248, provider-record
// censorship) does not apply because the DHT keeps no provider or value records. That holds
// only while newDHT builds it with DisableProviders and DisableValues: without either, the
// DHT would answer these calls, and this test fails.
func TestDHTKeepsNoProviderOrValueRecords(t *testing.T) {
	key, ca, l := testMeshCA(t)
	s := testSettings(t, ModeServer)
	id := keyFor(t, s)
	admit(t, l, key, id, "server")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(s.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	nd := start(t, s, net)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := cid.Decode("bafkreigh2akiscaildcqabsyg3dfr6chu3fgpregiymsck7e7aqa4s52zy")
	if err != nil {
		t.Fatal(err)
	}
	if err := nd.dht.Provide(ctx, c, false); !errors.Is(err, routing.ErrNotSupported) {
		t.Errorf("Provide = %v, want routing.ErrNotSupported (DisableProviders is gone)", err)
	}
	if _, err := nd.dht.FindProviders(ctx, c); !errors.Is(err, routing.ErrNotSupported) {
		t.Errorf("FindProviders = %v, want routing.ErrNotSupported (DisableProviders is gone)", err)
	}
	if err := nd.dht.PutValue(ctx, "/v/key", []byte("x")); !errors.Is(err, routing.ErrNotSupported) {
		t.Errorf("PutValue = %v, want routing.ErrNotSupported (DisableValues is gone)", err)
	}
	if _, err := nd.dht.GetValue(ctx, "/v/key"); !errors.Is(err, routing.ErrNotSupported) {
		t.Errorf("GetValue = %v, want routing.ErrNotSupported (DisableValues is gone)", err)
	}
}

// An admitted phone (a client member) is not dialed: it announces no address and dials out.
// The skip is logged once at debug level. A desktop member with no way to be reached still
// gets "member not reached", so a real unreachable member is not hidden.
func TestDialSkipsClientMember(t *testing.T) {
	key, ca, l := testMeshCA(t)
	s := testSettings(t, ModeServer)
	self, phone, desktop := keyFor(t, s), randomID(t), randomID(t)
	admit(t, l, key, self, "server")
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: phone.String(), Name: "phone", Roles: []string{RoleMember, RoleClient}}); err != nil {
		t.Fatal(err)
	}
	admit(t, l, key, desktop, "desktop")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(s.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	nd := start(t, s, net)
	// The expire tick runs the dial loop too, which reads lg and owns tried and skipped: take its
	// place, so that no run of its own overlaps the ones below, and forget what an earlier run noted.
	testwait.Eventually(t, "the test takes the dial loop's place", func() bool { return nd.dialing.CompareAndSwap(false, true) })
	nd.tried, nd.skipped = nil, nil
	var buf bytes.Buffer
	nd.lg = zerolog.New(&buf).Level(zerolog.DebugLevel)
	nd.setDialOK(func(ma.Multiaddr) bool { return true }) // a refused loopback port stands for an unreachable address
	dead := mas(t, "/ip4/127.0.0.1/tcp/1")
	nd.h.Peerstore().AddAddrs(phone, dead, peerstore.TempAddrTTL)
	nd.h.Peerstore().AddAddrs(desktop, dead, peerstore.TempAddrTTL)
	nd.dialMembers(context.Background())
	nd.tried = nil // a second round, with the retry wait over
	nd.dialMembers(context.Background())
	var notReached, skipped []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		switch m["message"] {
		case "p2p: member not reached":
			notReached = append(notReached, m)
		case "p2p: member not dialed: a client member dials out":
			skipped = append(skipped, m)
		}
	}
	if len(notReached) != 2 || notReached[0]["name"] != "desktop" || notReached[0]["level"] != "info" {
		t.Errorf("not reached lines = %v, want the desktop twice, the first at info", notReached)
	}
	if len(skipped) != 1 || skipped[0]["name"] != "phone" || skipped[0]["level"] != "debug" {
		t.Errorf("skip lines = %v, want one debug line for the phone", skipped)
	}
	if _, tried := nd.tried[phone]; tried {
		t.Error("the phone was dialed")
	}
}

// AdmitMember gives a phone's request the client role, and leaves other devices alone.
func TestWithClientRole(t *testing.T) {
	in := &p2pv1.AdmitMemberRequest{Network: "acme", PeerId: "p"}
	got := withClientRole(in)
	if !slices.Equal(got.GetRoles(), []string{RoleMember, RoleClient}) || len(in.GetRoles()) != 0 {
		t.Errorf("roles = %v (request %v), want member and client, request untouched", got.GetRoles(), in.GetRoles())
	}
	in.Roles = []string{RoleRelay}
	if got := withClientRole(in); !slices.Equal(got.GetRoles(), []string{RoleRelay, RoleClient}) {
		t.Errorf("roles = %v", got.GetRoles())
	}
	in.Roles = []string{RoleClient}
	if withClientRole(in) != in {
		t.Error("a request with the client role was copied")
	}
}

// Two connects to one member never run at once: the second waits for the first, no longer than its
// own context, and a connect to another member does not wait.
func TestOneConnectPerMember(t *testing.T) {
	nd, a, b := &Node{}, randomID(t), randomID(t)
	release, err := nd.holdDial(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	other, err := nd.holdDial(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	other()
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := nd.holdDial(ended, a); !errors.Is(err, context.Canceled) {
		t.Fatalf("a second connect to a member that is being dialed: %v", err)
	}
	var running, ran atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			release, err := nd.holdDial(t.Context(), a)
			if err != nil {
				t.Error(err)
				return
			}
			if running.Add(1) != 1 {
				t.Error("two connects to one member at once")
			}
			runtime.Gosched()
			running.Add(-1)
			ran.Add(1)
			release()
		})
	}
	release()
	wg.Wait()
	if ran.Load() != 8 || len(nd.dials) != 0 {
		t.Errorf("%d of 8 ran, %d are left", ran.Load(), len(nd.dials))
	}
}
