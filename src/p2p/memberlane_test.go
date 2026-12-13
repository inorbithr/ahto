package p2p

import (
	"crypto/rand"
	"fmt"
	"testing"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	ma "github.com/multiformats/go-multiaddr"
)

func laneRM(t *testing.T) *memberLane { return laneRMn(t, defaultLaneSources) }

func laneRMn(t *testing.T, max int) *memberLane {
	rm, err := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(rcmgr.DefaultLimits.AutoScale()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rm.Close() })
	return newMemberLane(rcmgr.GetAllowlist(rm), max)
}

func lanePeer(t *testing.T) peer.ID {
	t.Helper()
	k, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// laneID is a distinct member for index i; the lane never parses an ID, so a string will do.
func laneID(i int) peer.ID { return peer.ID(fmt.Sprintf("member-%d", i)) }

// A live member's source address is allowlisted (IPv4 per address, IPv6 per /64, a v4-mapped
// IPv6 address as IPv4), a neighbour's is not, and the table never holds more than its bound.
func TestMemberLane(t *testing.T) {
	l := laneRM(t)
	self := lanePeer(t)
	for _, c := range []struct {
		learn, in, out string
	}{
		{"/ip4/203.0.113.7/udp/4100/quic-v1", "/ip4/203.0.113.7/udp/55555/quic-v1", "/ip4/203.0.113.8/udp/4100/quic-v1"},
		{"/ip4/198.51.100.2/tcp/4100", "/ip4/198.51.100.2/tcp/1", "/ip4/198.51.100.3/tcp/4100"},
		{"/ip6/2001:db8:1:2:aaaa::1/udp/4100/quic-v1", "/ip6/2001:db8:1:2:bbbb::9/udp/7/quic-v1", "/ip6/2001:db8:1:3::1/udp/4100/quic-v1"},
	} {
		l.learn(ma.StringCast(c.learn), self)
		if !l.al.Allowed(ma.StringCast(c.in)) {
			t.Errorf("%s: a source next to a learned member address is not in the lane", c.in)
		}
		if l.al.Allowed(ma.StringCast(c.out)) {
			t.Errorf("%s: an unrelated source is in the lane", c.out)
		}
	}
	if l.size() != 3 {
		t.Errorf("lane holds %d sources, want 3", l.size())
	}
	l.learn(ma.StringCast("/ip4/203.0.113.7/udp/9/quic-v1"), self)
	if l.size() != 3 {
		t.Errorf("a source seen twice is held twice: %d", l.size())
	}
	l.learn(ma.StringCast("/ip4/1.2.3.4/p2p-circuit"), self) // not IP based
	l.learn(ma.StringCast("/ip4/127.0.0.1/tcp/1"), self)     // loopback is never limited
	if l.size() != 3 {
		t.Errorf("lane holds %d sources after a loopback one, want 3", l.size())
	}
	for i := range 2 * defaultLaneSources { // one member per address: the per-member cap is not the bound here
		l.learn(ma.StringCast(fmt.Sprintf("/ip4/10.%d.%d.1/udp/1/quic-v1", i>>8, i&255)), laneID(i))
	}
	if l.size() != defaultLaneSources {
		t.Errorf("lane holds %d sources, want the bound %d", l.size(), defaultLaneSources)
	}
	if !l.al.Allowed(ma.StringCast("/ip4/10.7.207.1/udp/1/quic-v1")) {
		t.Error("the newest source was evicted")
	}
	if l.al.Allowed(ma.StringCast("/ip4/10.0.0.1/udp/1/quic-v1")) {
		t.Error("an evicted source is still in the lane")
	}
}

func laneAllowed(l *memberLane, ip string) bool {
	return l.al.Allowed(ma.StringCast("/ip4/" + ip + "/udp/1/quic-v1"))
}

// A member seen again moves to the front: with a full table, the address not seen for longest goes,
// not the one learned first.
func TestMemberLaneEvictsLeastRecentlySeen(t *testing.T) {
	l, id := laneRMn(t, 3), lanePeer(t)
	for _, ip := range []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"} {
		l.learn(ma.StringCast("/ip4/"+ip+"/udp/1/quic-v1"), id)
	}
	l.learn(ma.StringCast("/ip4/192.0.2.1/udp/2/quic-v1"), id) // the long-term member is active again
	l.learn(ma.StringCast("/ip4/192.0.2.4/udp/1/quic-v1"), id)
	if !laneAllowed(l, "192.0.2.1") || laneAllowed(l, "192.0.2.2") || !laneAllowed(l, "192.0.2.4") || l.size() != 3 {
		t.Errorf("1:%v 2:%v 4:%v size %d, want 1 and 4 kept, 2 evicted", laneAllowed(l, "192.0.2.1"), laneAllowed(l, "192.0.2.2"), laneAllowed(l, "192.0.2.4"), l.size())
	}
}

// Under churn (many one-time sources) an active member's address stays while it keeps being seen.
func TestMemberLaneEvictionUnderChurn(t *testing.T) {
	l, active := laneRMn(t, 16), lanePeer(t)
	for i := range 500 {
		l.learn(ma.StringCast("/ip4/192.0.2.200/udp/1/quic-v1"), active)
		l.learn(ma.StringCast(fmt.Sprintf("/ip4/10.1.%d.%d/udp/1/quic-v1", i>>8, i&255)), laneID(i))
	}
	if !laneAllowed(l, "192.0.2.200") {
		t.Error("an active member's address was evicted by churn")
	}
	if l.size() != 16 {
		t.Errorf("size %d, want the bound 16", l.size())
	}
}

// A revoked member's address leaves the lane; an address another member still uses stays; a
// member's disconnect alone removes nothing (prune only asks whether the log allows it).
func TestMemberLaneRevoke(t *testing.T) {
	l, a, b := laneRM(t), lanePeer(t), lanePeer(t)
	l.learn(ma.StringCast("/ip4/192.0.2.1/udp/1/quic-v1"), a)
	l.learn(ma.StringCast("/ip4/192.0.2.2/udp/1/quic-v1"), a)
	l.learn(ma.StringCast("/ip4/192.0.2.2/udp/1/quic-v1"), b) // a shared NAT
	l.prune(func(id peer.ID) bool { return true })
	if l.size() != 2 {
		t.Fatalf("size %d after a prune that allows all, want 2", l.size())
	}
	l.prune(func(id peer.ID) bool { return id != a })
	if laneAllowed(l, "192.0.2.1") || !laneAllowed(l, "192.0.2.2") || l.size() != 1 {
		t.Errorf("after revoking a: .1 %v .2 %v size %d, want .1 gone and the shared .2 kept", laneAllowed(l, "192.0.2.1"), laneAllowed(l, "192.0.2.2"), l.size())
	}
	l.prune(func(id peer.ID) bool { return false })
	if laneAllowed(l, "192.0.2.2") || l.size() != 0 {
		t.Error("the last member's revoke left its address")
	}
}

// After a restart the lane is empty: no source is protected until a member connects again. A node
// with the lane off has none at all.
func TestMemberLaneRestartAndOff(t *testing.T) {
	l := laneRM(t)
	if l.size() != 0 || laneAllowed(l, "192.0.2.1") {
		t.Error("a new lane holds addresses")
	}
	if newMemberLane(nil, -1) != nil || newMemberLane(nil, 0) != nil {
		t.Error("a lane below one source is not off")
	}
}

// The lane's own pool is bounded by laneLimits, not by the number of sources: when the general
// pool is full, a lane source gets the allowlist pool, a stranger on a lane address shares it, and
// when that is exhausted too the next connection is refused (a stranger elsewhere never got in).
func TestMemberLanePoolExhaustion(t *testing.T) {
	const peers = 4
	cfg := laneLimits(peers)
	cfg.System.ConnsInbound, cfg.Transient.ConnsInbound = 2, 2
	rm, err := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(cfg.Build(rcmgr.DefaultLimits.AutoScale())))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rm.Close() })
	l := newMemberLane(rcmgr.GetAllowlist(rm), 8)
	open := func(ip string) error {
		s, err := rm.OpenConnection(network.DirInbound, true, ma.StringCast("/ip4/"+ip+"/udp/1/quic-v1"))
		if err == nil {
			t.Cleanup(s.Done)
		}
		return err
	}
	for i := range 2 {
		if err := open(fmt.Sprintf("198.51.100.%d", i+1)); err != nil {
			t.Fatalf("stranger %d refused before the pool was full: %v", i, err)
		}
	}
	if open("198.51.100.9") == nil {
		t.Fatal("a third stranger got in a full pool")
	}
	l.learn(ma.StringCast("/ip4/192.0.2.50/udp/1/quic-v1"), lanePeer(t))
	if err := open("192.0.2.50"); err != nil { // the member
		t.Fatalf("a lane source was refused while the general pool was full: %v", err)
	}
	if err := open("192.0.2.50"); err != nil { // a stranger behind the same NAT: shares the lane
		t.Fatalf("a stranger on a lane address: %v", err)
	}
	if open("198.51.100.9") == nil {
		t.Error("a stranger off the lane got in")
	}
	var refused int
	for range 8 { // many connections from lane sources are cut at the pool, not unbounded
		if open("192.0.2.50") != nil {
			refused++
		}
	}
	if refused == 0 {
		t.Error("the lane's pool never ran out")
	}
}

// A hot path benchmark: the gater's check on a connection from an address the lane knows.
func BenchmarkMemberLaneLearnKnown(b *testing.B) {
	rm, _ := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(rcmgr.DefaultLimits.AutoScale()))
	b.Cleanup(func() { _ = rm.Close() })
	l := newMemberLane(rcmgr.GetAllowlist(rm), defaultLaneSources)
	k, _, _ := crypto.GenerateEd25519Key(rand.Reader)
	id, _ := peer.IDFromPrivateKey(k)
	a := ma.StringCast("/ip4/203.0.113.7/udp/4100/quic-v1")
	l.learn(a, id)
	b.ReportAllocs()
	for b.Loop() {
		l.learn(a, id)
	}
}

// The go-libp2p allowlist read that runs for every new inbound connection, with the lane full.
func BenchmarkAllowlistAllowed1024(b *testing.B) {
	rm, _ := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(rcmgr.DefaultLimits.AutoScale()))
	b.Cleanup(func() { _ = rm.Close() })
	l := newMemberLane(rcmgr.GetAllowlist(rm), defaultLaneSources)
	for i := range defaultLaneSources {
		l.learn(ma.StringCast(fmt.Sprintf("/ip4/10.%d.%d.1/udp/1/quic-v1", i>>8, i&255)), laneID(i))
	}
	hit := ma.StringCast("/ip4/10.2.100.1/udp/9/quic-v1")
	miss := ma.StringCast("/ip4/198.51.100.1/udp/9/quic-v1")
	b.Run("hit", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			l.al.Allowed(hit)
		}
	})
	b.Run("miss", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			l.al.Allowed(miss)
		}
	})
}

// The gater's hook for an inbound connection from an allowed peer, the path the lane sits on:
// with the lane on (a known address) and with it off (what the hook cost before the lane).
func BenchmarkGaterInterceptUpgraded(b *testing.B) {
	k, _, _ := crypto.GenerateEd25519Key(rand.Reader)
	id, _ := peer.IDFromPrivateKey(k)
	g := &gater{pair: newPairing("n")}
	g.policy.Store(NewPolicy(id, Network{ID: "n", Peers: []Peer{{ID: id.String()}}}, nil))
	c := &benchConn{id: id, addr: ma.StringCast("/ip4/203.0.113.9/udp/4100/quic-v1")} // built once: the fake adds no allocation
	b.Run("lane_off", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			g.InterceptUpgraded(c)
		}
	})
	rm, _ := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(rcmgr.DefaultLimits.AutoScale()))
	b.Cleanup(func() { _ = rm.Close() })
	g.lane = newMemberLane(rcmgr.GetAllowlist(rm), defaultLaneSources)
	b.Run("lane_on_known_address", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			g.InterceptUpgraded(c)
		}
	})
}

// benchConn is a conn whose address is parsed once, unlike upgradedConn's.
type benchConn struct {
	network.Conn
	id   peer.ID
	addr ma.Multiaddr
}

func (c *benchConn) RemotePeer() peer.ID           { return c.id }
func (c *benchConn) RemoteMultiaddr() ma.Multiaddr { return c.addr }
func (c *benchConn) Stat() network.ConnStats {
	return network.ConnStats{Stats: network.Stats{Direction: network.DirInbound}}
}

// One member rotating through many addresses keeps at most laneAddrsPerMember of them, its own
// oldest going first, and another member's entry in a full table survives.
func TestMemberLanePerMemberCap(t *testing.T) {
	l, rotator, other := laneRMn(t, 16), lanePeer(t), lanePeer(t)
	l.learn(ma.StringCast("/ip4/192.0.2.99/udp/1/quic-v1"), other)
	for i := range 500 {
		l.learn(ma.StringCast(fmt.Sprintf("/ip6/2001:db8:%x::1/udp/1/quic-v1", i+1)), rotator)
	}
	if !laneAllowed(l, "192.0.2.99") {
		t.Error("another member's address was pushed out by one member's rotation")
	}
	if got := l.size(); got != laneAddrsPerMember+1 {
		t.Errorf("size %d, want %d (the rotator's cap plus the other member)", got, laneAddrsPerMember+1)
	}
	if !l.al.Allowed(ma.StringCast("/ip6/2001:db8:1f4::1/udp/1/quic-v1")) { // i+1 = 500
		t.Error("the rotator's newest address is not in the lane")
	}
	if l.al.Allowed(ma.StringCast("/ip6/2001:db8:1::1/udp/1/quic-v1")) {
		t.Error("the rotator's oldest address is still in the lane")
	}
}

// A learn whose caller checked the policy before a prune cannot put a revoked member back: the
// lane asks again under its lock.
func TestMemberLaneLearnAfterRevoke(t *testing.T) {
	l, a := laneRM(t), lanePeer(t)
	revoked := false
	l.allowed = func(peer.ID) bool { return !revoked }
	l.learn(ma.StringCast("/ip4/192.0.2.1/udp/1/quic-v1"), a)
	revoked = true
	l.prune(func(peer.ID) bool { return false })
	l.learn(ma.StringCast("/ip4/192.0.2.2/udp/1/quic-v1"), a) // the stale caller, after the prune
	l.learn(ma.StringCast("/ip4/192.0.2.1/udp/1/quic-v1"), a)
	if l.size() != 0 || laneAllowed(l, "192.0.2.1") || laneAllowed(l, "192.0.2.2") {
		t.Errorf("a revoked member's address came back: size %d", l.size())
	}
}

// enforce prunes the lane: a node whose log no longer allows a member drops that member's address.
func TestMemberLaneEnforcePrunes(t *testing.T) {
	m := lanePeer(t)
	n := Network{ID: "acme", KeyFile: "acme.key", Peers: []Peer{{ID: m.String()}}}
	s := testSettings(t, ModeServer)
	keyFor(t, s)
	nd := start(t, s, n)
	if nd.g.lane == nil {
		t.Fatal("the node has no lane by default")
	}
	nd.g.lane.learn(ma.StringCast("/ip4/192.0.2.1/udp/1/quic-v1"), m)
	if nd.enforce(); !laneAllowed(nd.g.lane, "192.0.2.1") {
		t.Fatal("enforce dropped a current member's address")
	}
	nd.g.policy.Store(NewPolicy(nd.ID(), Network{ID: "acme"}, nil)) // the member is revoked
	nd.enforce()
	if laneAllowed(nd.g.lane, "192.0.2.1") || nd.g.lane.size() != 0 {
		t.Error("enforce left a revoked member's address in the lane")
	}
	nd.g.lane.learn(ma.StringCast("/ip4/192.0.2.2/udp/1/quic-v1"), m) // a late learn, through the node's own check
	if nd.g.lane.size() != 0 {
		t.Error("a revoked member was learned after enforce")
	}
}

// The new-address path at a full table: an add, the per-member scan and one eviction (the scan
// of 1024 entries), each op a new source from a new member. A lane has no counterpart on main.
func BenchmarkMemberLaneLearnNewEvict1024(b *testing.B) {
	rm, _ := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(rcmgr.DefaultLimits.AutoScale()))
	b.Cleanup(func() { _ = rm.Close() })
	l := newMemberLane(rcmgr.GetAllowlist(rm), defaultLaneSources)
	addrs := make([]ma.Multiaddr, 1<<16)
	ids := make([]peer.ID, len(addrs))
	for i := range addrs {
		addrs[i] = ma.StringCast(fmt.Sprintf("/ip4/10.%d.%d.%d/udp/1/quic-v1", i>>16, (i>>8)&255, i&255))
		ids[i] = laneID(i)
	}
	for i := range defaultLaneSources {
		l.learn(addrs[i], ids[i])
	}
	b.ReportAllocs()
	i := defaultLaneSources
	for b.Loop() {
		l.learn(addrs[i%len(addrs)], ids[i%len(addrs)])
		i++
	}
}
