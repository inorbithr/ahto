package p2p

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"

	"github.com/inorbithr/ahto/src/p2p/paircode"
	"github.com/inorbithr/ahto/src/testwait"
)

// slotConn is the part of a network.Conn the pairing table reads: a peer, a direction, whether
// it is a relayed connection, and the address it came from.
type slotConn struct {
	network.Conn
	id      peer.ID
	limited bool
	remote  ma.Multiaddr
	closed  atomic.Bool
}

func (c *slotConn) RemotePeer() peer.ID           { return c.id }
func (c *slotConn) RemoteMultiaddr() ma.Multiaddr { return c.remote }
func (c *slotConn) Close() error                  { c.closed.Store(true); return nil }
func (c *slotConn) IsClosed() bool                { return c.closed.Load() }
func (c *slotConn) Stat() network.ConnStats {
	return network.ConnStats{Stats: network.Stats{Direction: network.DirInbound, Limited: c.limited}}
}

func newSlotConn(t *testing.T, remote string, limited bool) *slotConn {
	t.Helper()
	c := &slotConn{id: randomID(t), limited: limited}
	if remote != "" {
		c.remote = ma.StringCast(remote)
	}
	return c
}

// A full table gives a slot to a newcomer only from a connection that opened no join stream and
// held its slot for PairingMinHold: a stranger cannot keep the slots against the device that is
// about to join, and a connection that is joining keeps its own.
func TestPairingNewcomerTakesAnIdleSlot(t *testing.T) {
	p := newPairing("acme")
	var clock atomic.Int64
	base := time.Now()
	p.now = func() time.Time { return base.Add(time.Duration(clock.Load())) }
	defer p.close()
	var held []*slotConn
	for i := range MaxPairingConns {
		c := newSlotConn(t, "/ip4/10.0.0."+string(rune('1'+i))+"/tcp/1", false)
		clock.Add(int64(10 * time.Millisecond)) // each one a little younger than the last
		if !p.register(c) {
			t.Fatalf("connection %d was refused", i)
		}
		held = append(held, c)
	}
	late := newSlotConn(t, "/ip4/10.0.1.1/tcp/1", false)
	if p.register(late) {
		t.Fatal("a newcomer took a slot from connections that are not a second old")
	}
	clock.Add(int64(PairingMinHold))
	if !p.register(late) {
		t.Fatal("a newcomer was refused with every slot held by an idle stranger past the hold time")
	}
	if !held[0].closed.Load() || held[1].closed.Load() {
		t.Errorf("the oldest idle connection should go, and only it: closed0=%v closed1=%v", held[0].closed.Load(), held[1].closed.Load())
	}
	if n := p.conns.Load(); n != MaxPairingConns {
		t.Errorf("%d pairing connections, want %d", n, MaxPairingConns)
	}
	// Every connection is joining: none may be taken.
	for _, c := range held[1:] {
		p.lookup(c.id).joining.Store(true)
	}
	p.lookup(late.id).joining.Store(true)
	clock.Add(int64(time.Hour))
	if p.register(newSlotConn(t, "/ip4/10.0.1.2/tcp/1", false)) {
		t.Error("a newcomer took the slot of a connection that is joining")
	}
}

// One source (one IP) holds one slot of an invite: a different peer from it is refused and the
// first request stays listed, so a device behind the same NAT is not knocked out. The same peer
// re-sending replaces its own request. Other sources are listed up to the cap of 3.
func TestPairingOneRequestPerSource(t *testing.T) {
	p := newPairing("acme")
	far := time.Now().Add(time.Hour)
	req := func(id peer.ID, ip string) JoinRequest {
		r := JoinRequest{Peer: id, InviteID: iid(1), Expires: far}
		if ip != "" {
			r.setSource(ipKey(ma.StringCast("/ip4/"+ip+"/tcp/1"), new([16]byte)))
		}
		return r
	}
	first, second := randomID(t), randomID(t)
	if !p.add(req(first, "203.0.113.9")) {
		t.Fatal("the first request was refused")
	}
	if p.add(req(second, "203.0.113.9")) {
		t.Fatal("a different peer from the same source was listed")
	}
	if rs, _, _ := p.list(nil); len(rs) != 1 || rs[0].Peer != first {
		t.Fatalf("the first request is not the one listed: %d listed", len(rs))
	}
	for range 5 {
		if !p.add(req(first, "203.0.113.9")) {
			t.Fatal("the same peer re-sending was refused")
		}
	}
	if rs, _, _ := p.list(nil); len(rs) != 1 || rs[0].Peer != first {
		t.Fatalf("%d requests listed after the re-sends, want the one of the first peer", len(rs))
	}
	if !p.add(req(second, "198.51.100.1")) {
		t.Fatal("a different peer from a different source was refused")
	}
	if !p.add(req(randomID(t), "198.51.100.2")) {
		t.Fatal("a third source was refused")
	}
	if p.add(req(randomID(t), "198.51.100.3")) {
		t.Error("a fourth source got a slot")
	}
	// A request under another invite is its own count.
	r := req(randomID(t), "203.0.113.9")
	r.InviteID = iid(2)
	if !p.add(r) {
		t.Error("the same source under another invite was refused")
	}
	// Relayed connections have no source: they are held to the per-peer rule and the cap of 3.
	q := newPairing("acme")
	id := randomID(t)
	for range 3 {
		if !q.add(req(id, "")) {
			t.Fatal("the same relayed peer re-sending was refused")
		}
	}
	if rs, _, _ := q.list(nil); len(rs) != 1 {
		t.Fatalf("%d requests listed for one relayed peer, want 1", len(rs))
	}
	for i := 1; i < MaxJoinPerInvite; i++ {
		if !q.add(req(randomID(t), "")) {
			t.Fatalf("relayed request %d refused", i)
		}
	}
	if q.add(req(randomID(t), "")) {
		t.Error("a fourth relayed request got a slot")
	}
}

// A relayed (limited) connection has no source of its own: its remote address is the relay's.
func TestPairSourceOfRelayedConnection(t *testing.T) {
	var buf [16]byte
	direct := newSlotConn(t, "/ip4/203.0.113.9/tcp/4001", false)
	if k := pairSource(direct, &buf); len(k) != 4 {
		t.Errorf("a direct connection's source %v, want its 4 byte IP", k)
	}
	relayed := newSlotConn(t, "/ip4/203.0.113.9/tcp/4001/p2p/"+randomID(t).String()+"/p2p-circuit", true)
	if k := pairSource(relayed, &buf); k != nil {
		t.Errorf("a relayed connection's source %v, want none (the relay's IP is not the peer's)", k)
	}
}

// A stranger that arrives over a relayed connection is a pairing connection like any other:
// the gater registers it, it holds a slot with no source, and a newcomer takes its slot when it
// idles past the hold time.
func TestGaterRegistersARelayedStranger(t *testing.T) {
	r := newPairRig(t)
	r.live(t, iid(1), time.Minute)
	g := r.admin.g
	c := newSlotConn(t, "/ip4/203.0.113.9/tcp/4001/p2p/"+randomID(t).String()+"/p2p-circuit", true)
	if !g.InterceptSecured(network.DirInbound, c.id, nil) {
		t.Fatal("the secured gate refused a relayed stranger while an invite is live")
	}
	if ok, _ := g.InterceptUpgraded(c); !ok || r.admin.pair.lookup(c.id) == nil {
		t.Fatal("the relayed stranger is not a pairing connection")
	}
	// The scope refuses everything but join and identify for it, as for a direct one.
	pc := r.admin.pair.lookup(c.id)
	sc := &pairingScope{pc: pc, join: r.admin.pair.join}
	if err := sc.SetProtocol("/ahto/acme/members/1"); err == nil {
		t.Error("a relayed pairing peer opened a protocol other than join and identify")
	}
}

// A forwarder: a stranger that relays the phone's whole first message over its own connection.
// The proof of the answer key names the phone's peer id, so the admin, which sees the
// forwarder's, refuses it and lists nothing; the phone's own join then works.
func TestJoinRefusesAForwardedFirstMessage(t *testing.T) {
	r := newPairRig(t) // r.joiner is the forwarder
	id := iid(5)
	text := r.live(t, id, time.Minute)
	phone := randomID(t)
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	skey, proof, err := signingProof(k, r.admin.n.ID, []byte(phone), id) // what the phone signed
	if err != nil {
		t.Fatal(err)
	}
	nj, _ := paircode.NewNonce()
	commit, _ := paircode.Commit(nj)
	first := AppendFrame(nil, []byte(text))
	first = AppendFrame(first, []byte("Ada's phone"))
	first = AppendFrame(first, []byte{1})
	first = AppendFrame(first, commit[:])
	first = AppendFrame(first, skey)
	first = AppendFrame(first, proof)
	r.skew.Add(int64(JoinPeerInterval + time.Second))
	r.connect(t)
	st, err := r.joiner.h.NewStream(t.Context(), r.admin.ID(), r.admin.pair.join)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Reset() }()
	if _, err := st.Write(AppendFrame(nil, first)); err != nil {
		t.Fatal(err)
	}
	if _, err := readAnswer(st, paircode.NonceLen); err == nil || !strings.Contains(err.Error(), ReasonSigningProofInvalid) {
		t.Fatalf("the forwarded message: %v, want %s", err, ReasonSigningProofInvalid)
	}
	if rs, _, _ := r.admin.JoinRequests(); len(rs) != 0 {
		t.Fatalf("%d requests listed from a forwarder", len(rs))
	}
	testwait.Eventually(t, "the forwarder's pairing connection ends", func() bool { return r.admin.pair.conns.Load() == 0 })
	r.key = k // the phone's own join (here from the same test node, as its own peer) is listed
	if _, err := r.announce(t, text, id); err != nil {
		t.Fatalf("the device's own join after the forwarder: %v", err)
	}
	if rs, _, _ := r.admin.JoinRequests(); len(rs) != 1 {
		t.Errorf("%d requests, want 1", len(rs))
	}
}

// countConn counts the Close calls the pairing table makes.
type countConn struct {
	slotConn
	closes atomic.Int32
}

func (c *countConn) Close() error { c.closes.Add(1); return nil }

// A pairing connection closes once, whichever of finish (the join exchange, the timers),
// replacement by a newcomer and the table's close reach it, and however often and concurrently.
func TestPairingConnClosesOnce(t *testing.T) {
	p := newPairing("acme")
	c := &countConn{slotConn: slotConn{id: randomID(t)}}
	if !p.register(c) {
		t.Fatal("register refused")
	}
	pc := p.lookup(c.id)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(3)
		go func() { defer wg.Done(); p.finish(pc) }()
		go func() { defer wg.Done(); p.finish(pc) }()
		go func() { defer wg.Done(); p.close() }()
	}
	wg.Wait()
	p.finish(pc)
	if n := c.closes.Load(); n != 1 {
		t.Fatalf("the connection was closed %d times, want 1", n)
	}
}

// slotConns is the number of live connections the slot holds.
func (p *pairing) slotConns(pc *pairConn) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return pc.n
}

// One peer's connections share its slot: the second is held beside the first, whatever its age
// (the joiner's dial ends with two), a third is refused, none is refused or replaced for being
// young, and a closed one leaves at once. The table's cap counts slots, not connections.
func TestPairingOneSlotHoldsTwoConnections(t *testing.T) {
	p := newPairing("acme")
	defer p.close()
	a := newSlotConn(t, "/ip4/10.0.0.1/tcp/1", false)
	b := &slotConn{id: a.id, remote: a.remote}
	c := &slotConn{id: a.id, remote: a.remote}
	if !p.register(a) || !p.register(b) {
		t.Fatal("a peer's two connections were not both held")
	}
	if p.register(c) {
		t.Fatal("a third connection of one peer was held")
	}
	if n := p.conns.Load(); n != 1 {
		t.Fatalf("%d slots, want 1", n)
	}
	if a.closed.Load() || b.closed.Load() {
		t.Fatal("a held connection was closed by the second")
	}
	pc := p.lookup(a.id)
	p.gone(a)
	if p.lookup(a.id) != pc || p.slotConns(pc) != 1 {
		t.Fatal("the slot did not stay with its live connection")
	}
	pc.joining.Store(true)
	if p.register(c) {
		t.Fatal("a connection joined a slot with a join in flight")
	}
	p.gone(b)
	if p.lookup(a.id) != nil || p.conns.Load() != 0 {
		t.Fatal("a slot with no live connection stayed")
	}
	if !p.register(c) {
		t.Fatal("the peer's slot was not free after its connections closed")
	}
}

// sumConns is the count of live connections the table holds, summed over its slots.
func (p *pairing) sumConns() (n int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, pc := range p.peers {
		n += pc.n
	}
	if n != p.liveConns {
		panic("liveConns differs from the slots")
	}
	return n
}

// The table holds at most MaxPairingConns live connections, a second connection of a known peer
// counted: with every slot young the second is refused (not 2x), and past the hold time it takes
// the oldest other idle slot, so the total stays at the cap.
func TestPairingCapsLiveConnections(t *testing.T) {
	p := newPairing("acme")
	var clock atomic.Int64
	base := time.Now()
	p.now = func() time.Time { return base.Add(time.Duration(clock.Load())) }
	defer p.close()
	var first []*slotConn
	for i := range MaxPairingConns {
		clock.Add(int64(time.Millisecond))
		c := newSlotConn(t, "/ip4/10.0.2.1/tcp/1", false)
		if !p.register(c) {
			t.Fatalf("peer %d was refused", i)
		}
		first = append(first, c)
	}
	second := func(i int) *slotConn { return &slotConn{id: first[i].id} }
	if p.register(second(3)) {
		t.Fatal("a known peer's second connection was held with every slot young and the cap reached")
	}
	if n := p.sumConns(); n != MaxPairingConns {
		t.Fatalf("%d live connections, want %d", n, MaxPairingConns)
	}
	clock.Add(int64(PairingMinHold))
	s3 := second(3)
	if !p.register(s3) {
		t.Fatal("a known peer's second connection was refused with idle slots to take")
	}
	if !first[0].closed.Load() || p.lookup(first[0].id) != nil {
		t.Error("the oldest idle slot should go for the second connection")
	}
	if n := p.sumConns(); n != MaxPairingConns {
		t.Fatalf("%d live connections after the second, want %d", n, MaxPairingConns)
	}
	if p.slotConns(p.lookup(first[3].id)) != 2 {
		t.Error("the second connection is not in its peer's slot")
	}
	// Every other slot joining: the cap holds the second out.
	for _, c := range first[1:] {
		if pc := p.lookup(c.id); pc != nil {
			pc.joining.Store(true)
		}
	}
	if p.register(second(5)) {
		t.Error("a second connection took a slot that is joining")
	}
	if n := p.sumConns(); n > MaxPairingConns {
		t.Errorf("%d live connections, over the cap", n)
	}
}

// A dead or half-open entry does not refuse the connection of a peer that dials again: a slot of
// closed connections, or one idle past the hold time with two connections, is replaced by a new
// slot, while a live slot with a join in flight, or two young live connections, refuses a third.
func TestPairingReplacesADeadOrIdleSlot(t *testing.T) {
	p := newPairing("acme")
	var clock atomic.Int64
	base := time.Now()
	p.now = func() time.Time { return base.Add(time.Duration(clock.Load())) }
	defer p.close()
	a := newSlotConn(t, "/ip4/10.0.4.1/tcp/1", false)
	b, c := &slotConn{id: a.id}, &slotConn{id: a.id}
	if !p.register(a) || !p.register(b) {
		t.Fatal("two connections were not held")
	}
	if p.register(c) {
		t.Fatal("a third connection replaced two young live ones")
	}
	// Both closed, gone not yet called: the entry is dead.
	a.closed.Store(true)
	b.closed.Store(true)
	if !p.register(c) {
		t.Fatal("a dead entry refused the peer's new connection")
	}
	if pc := p.lookup(a.id); pc == nil || p.slotConns(pc) != 1 || !pc.has(c) {
		t.Fatal("the new connection is not alone in a fresh slot")
	}
	// Two live connections, no join, past the hold time: half-open, replaced.
	d, e := &slotConn{id: a.id}, &slotConn{id: a.id}
	if !p.register(d) || p.register(e) {
		t.Fatal("the slot should hold two and refuse a third while young")
	}
	clock.Add(int64(PairingMinHold))
	if !p.register(e) {
		t.Fatal("an idle slot past the hold time refused a new connection")
	}
	if !c.closed.Load() || !d.closed.Load() {
		t.Error("the replaced slot's connections should close")
	}
	if n := p.sumConns(); n != 1 {
		t.Errorf("%d live connections after the replacement, want 1", n)
	}
	// A join in flight on a live connection keeps its slot, however old.
	p.lookup(a.id).joining.Store(true)
	clock.Add(int64(time.Hour))
	if p.register(&slotConn{id: a.id}) {
		t.Error("a slot with a join in flight and a live connection was replaced")
	}
	// A join in flight on a closed connection does not.
	e.closed.Store(true)
	if !p.register(&slotConn{id: a.id}) {
		t.Error("a joining slot whose connection closed refused the peer")
	}
}

// keep closes the slot's other connections only when the connection the join opened on is in
// the slot: one that left already closes nothing.
func TestPairingKeepNeedsMembership(t *testing.T) {
	p := newPairing("acme")
	defer p.close()
	a := newSlotConn(t, "/ip4/10.0.5.1/tcp/1", false)
	b, stray := &slotConn{id: a.id}, &slotConn{id: a.id}
	if !p.register(a) || !p.register(b) {
		t.Fatal("two connections were not held")
	}
	pc := p.lookup(a.id)
	p.keep(pc, stray)
	if a.closed.Load() || b.closed.Load() {
		t.Fatal("keep closed the slot's connections for a connection that is not in it")
	}
	p.keep(pc, a)
	if a.closed.Load() || !b.closed.Load() {
		t.Errorf("keep(a): closed a=%v b=%v, want only b", a.closed.Load(), b.closed.Load())
	}
}

// BenchmarkPairingRegister is the cost of the gater's accept path into the pairing table: a
// stranger's first connection ("new": register then finish, which includes its two timers), and
// a second connection of the same peer ("second": held beside the first now, refused before).
func BenchmarkPairingRegister(b *testing.B) {
	p := newPairing("acme")
	defer p.close()
	id := randomID(b)
	b.Run("new", func(b *testing.B) {
		c := &slotConn{id: id}
		b.ReportAllocs()
		for b.Loop() {
			if !p.register(c) {
				b.Fatal("refused")
			}
			p.finish(p.lookup(id))
		}
	})
	b.Run("second", func(b *testing.B) {
		c := &slotConn{id: id}
		if !p.register(c) {
			b.Fatal("refused")
		}
		d := &slotConn{id: id}
		b.ReportAllocs()
		for b.Loop() {
			p.register(d)
			p.gone(d)
		}
		p.finish(p.lookup(id))
	})
}

// BenchmarkPairingGone is the Disconnected notification's cost while slots exist: "miss" is a
// connection of a peer with no slot (every ordinary disconnect while an invite is live), "hit" a
// slot's second connection closing (register and gone, the slot stays).
func BenchmarkPairingGone(b *testing.B) {
	p := newPairing("acme")
	defer p.close()
	id := randomID(b)
	if !p.register(&slotConn{id: id}) {
		b.Fatal("refused")
	}
	b.Run("miss", func(b *testing.B) {
		c := &slotConn{id: randomID(b)}
		b.ReportAllocs()
		for b.Loop() {
			p.gone(c)
		}
	})
	b.Run("miss-parallel", func(b *testing.B) {
		c := &slotConn{id: randomID(b)}
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				p.gone(c)
			}
		})
	})
	b.Run("hit", func(b *testing.B) {
		d := &slotConn{id: id}
		b.ReportAllocs()
		for b.Loop() {
			p.register(d)
			p.gone(d)
		}
	})
}
