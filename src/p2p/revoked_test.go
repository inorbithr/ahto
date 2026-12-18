package p2p

import (
	"encoding/json"
	"io"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/testwait"
)

// revokeKid revokes the phone (m.kid) in the log of n and runs the enforcement, as an admin's
// publish does, and returns when it did.
func revokeKid(t *testing.T, m *relayMesh, n *Node) (Entry, time.Time) {
	t.Helper()
	e, err := n.Log().Add(m.key, Entry{Action: ActRevoke, Peer: m.kid.ID().String()})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	n.changed("")
	return e, at
}

func TestRevokedPhoneLearnsAndVerifies(t *testing.T) {
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	got := make(chan Entry, 2)
	r.kid.OnRevoked(func(e Entry) { got <- e })

	want, at := revokeKid(t, r.relayMesh, r.relay)
	var e Entry
	select {
	case e = <-got:
	case <-time.After(5 * time.Second):
		t.Fatal("the revoked phone was not told")
	}
	took := time.Since(at)
	t.Logf("a revoked phone learned in %v (bound %v)", took, RevokedNoticeTimeout)
	if took > RevokedNoticeTimeout {
		t.Fatalf("learned after %v, over the bound %v", took, RevokedNoticeTimeout)
	}
	if e.hash() != want.hash() {
		t.Fatal("the phone got another entry than the revoke")
	}
	// The phone's log never held the revoke; it verifies against its CA alone.
	if _, ok := r.kid.Log().Member(r.kid.ID()); !ok {
		t.Fatal("the phone's own log lost its admission")
	}
	if err := r.kid.Log().VerifyRevoked(e, r.kid.ID()); err != nil {
		t.Fatalf("the phone cannot verify the entry: %v", err)
	}
	wantReset(t, s, "the phone stream")
	testwait.Eventually(t, "the connection closed", func() bool {
		return r.relay.h.Network().Connectedness(r.kid.ID()) != network.Connected
	})
	if _, err := r.dial(t, r.kid, 0); err == nil {
		t.Fatal("a revoked phone reconnected")
	}
}

// A node that does not speak the protocol is closed at once: the notice adds no delay for it.
func TestRevokedPeerWithoutHandlerIsClosedAtOnce(t *testing.T) {
	r := newPhoneRig(t)
	r.mustDial(t, 0)
	_, at := revokeKid(t, r.relayMesh, r.relay)
	testwait.Eventually(t, "closed", func() bool {
		return r.relay.h.Network().Connectedness(r.kid.ID()) != network.Connected
	})
	if d := time.Since(at); d > time.Second {
		t.Fatalf("a peer with no handler was closed after %v", d)
	}
}

// The notice is one entry that verifies: a stranger, a member, a forged or a replayed entry
// does nothing to a node.
func TestRevokedNoticeRefusesWhatIsNotASignedRevoke(t *testing.T) {
	r := newPhoneRig(t)
	got := make(chan Entry, 4)
	r.kid.OnRevoked(func(e Entry) { got <- e })
	good, err := r.relay.Log().Add(r.key, Entry{Action: ActRevoke, Peer: r.kid.ID().String()})
	if err != nil {
		t.Fatal(err)
	}
	other := good
	other.Peer = r.mem.ID().String() // a revoke of someone else, validly signed
	forged := good
	forged.Sig = append([]byte(nil), good.Sig...)
	forged.Sig[0] ^= 1
	admit := good
	admit.Action = ActAdmit
	wrongNet := good
	wrongNet.Network = "other"
	// Signed by a key that is not the CA: the stranger's own key.
	selfSigned := good
	selfSigned.Signer = FormatCA(r.outsdPub(t))
	for name, e := range map[string]Entry{"other peer": other, "forged": forged, "not a revoke": admit, "wrong network": wrongNet, "stranger's key": selfSigned} {
		if err := r.sendNotice(t, r.relay, r.kid.ID(), e); err != nil { // a member holding the connection
			t.Fatalf("%s: %v", name, err)
		}
	}
	// A stranger (pinned, no log entry) sends the Mac a revoke of the Mac signed with its own key.
	gotMac := make(chan Entry, 1)
	r.relay.OnRevoked(func(e Entry) { gotMac <- e })
	own := Entry{Index: 99, Network: "acme", Time: time.Now().UTC(), Action: ActRevoke, Peer: r.relay.ID().String(), Signer: selfSigned.Signer}
	if err := r.outsd.h.Connect(t.Context(), r.mac); err != nil {
		t.Fatal(err)
	}
	if err := r.sendNotice(t, r.outsd, r.relay.ID(), own); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gotMac:
		t.Fatal("a stranger's notice was taken")
	case <-time.After(300 * time.Millisecond):
	}
	select {
	case <-got:
		t.Fatal("a notice that is no signed revoke of the phone was taken")
	case <-time.After(300 * time.Millisecond):
	}
	// Too big: the read stops at the limit.
	st, err := r.outsd.h.NewStream(t.Context(), r.relay.ID(), r.relay.revokedProto())
	if err == nil {
		_ = st.SetDeadline(time.Now().Add(2 * time.Second))
		_, _ = st.Write(append([]byte(`{"x":"`), make([]byte, 64<<10)...))
		_ = st.Reset()
	}
	// The good one lands.
	if err := r.sendNotice(t, r.relay, r.kid.ID(), good); err != nil {
		t.Fatal(err)
	}
	select {
	case <-got:
	case <-time.After(3 * time.Second):
		t.Fatal("the signed revoke was not taken")
	}
	// A replay after the phone was admitted again does not count.
	if _, err := r.relay.Log().Add(r.key, Entry{Action: ActAdmit, Peer: r.kid.ID().String(), Roles: []string{RoleMember, RoleClient}}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.kid.Log().Merge(r.relay.Log().Since(r.kid.Log().Len())); err != nil {
		t.Fatal(err)
	}
	if err := r.kid.Log().VerifyRevoked(good, r.kid.ID()); err == nil {
		t.Fatal("a replayed revoke of a phone that was admitted again was taken")
	}
}

func (m *relayMesh) outsdPub(t *testing.T) []byte {
	t.Helper()
	pub, err := m.outsd.h.Peerstore().PubKey(m.outsd.ID()).Raw()
	if err != nil {
		t.Fatal(err)
	}
	return pub
}

func (r *phoneRig) sendNotice(t *testing.T, from *Node, to peer.ID, e Entry) error {
	t.Helper()
	ctx, cancel := ctxTimeout(t, 3*time.Second)
	defer cancel()
	st, err := from.h.NewStream(ctx, to, from.revokedProto())
	if err != nil {
		return err
	}
	defer func() { _ = st.Reset() }()
	_ = st.SetDeadline(time.Now().Add(3 * time.Second))
	if err := json.NewEncoder(st).Encode(e); err != nil {
		return err
	}
	_ = st.CloseWrite()
	_, _ = io.Copy(io.Discard, st)
	return nil
}

// While the notice is out (the peer holds it, as far as the node can tell) the peer gets
// nothing else: no membership log, no phone stream, and the window ends at the bound.
func TestRevokedWindowOpensNothingElse(t *testing.T) {
	r := newPhoneRig(t)
	s := r.mustDial(t, 0)
	mustRecv(t, s)
	if n := len(r.hub.Phones()); n != 1 {
		t.Fatalf("the hub holds %d phone streams before the revoke, want 1", n)
	}
	held := make(chan struct{})
	r.kid.h.SetStreamHandler(r.relay.revokedProto(), func(st network.Stream) { <-held; _ = st.Reset() }) // takes it and never answers
	t.Cleanup(func() { close(held) })

	_, at := revokeKid(t, r.relayMesh, r.relay)
	testwait.Eventually(t, "the notice is out", func() bool { _, busy := r.relay.telling.Load(r.kid.ID()); return busy })

	// Still connected: the window is open. Everything else is refused.
	if r.relay.h.Network().Connectedness(r.kid.ID()) != network.Connected {
		t.Fatal("closed before the notice")
	}
	if _, _, err := r.kid.Sync(t.Context(), r.relay.ID()); err == nil {
		t.Fatal("a revoked peer synced the log in the window")
	}
	if n := r.relay.Log().Len(); n == r.kid.Log().Len() {
		t.Fatalf("the revoked phone holds the whole log (%d entries)", n)
	}
	if _, ok := r.relay.Log().revokeEntry(r.outsd.ID()); ok {
		t.Fatal("a stranger has a revoke entry, so it would be told")
	}
	if _, err := r.dial(t, r.kid, 0); err == nil {
		t.Fatal("a revoked peer opened the phone stream in the window")
	}
	// The authority group's lease, co-sign and raft handlers are not registered in this rig: their
	// refusal of a node the policy no longer allows is proven with the real handlers in
	// authority.TestGateRefusesARevokedVoter.
	// The window closes at the bound, not when the peer says so.
	testwait.Eventually(t, "the window closed", func() bool {
		return r.relay.h.Network().Connectedness(r.kid.ID()) != network.Connected
	})
	d := time.Since(at)
	t.Logf("the window lasted %v (bound %v)", d, RevokedNoticeTimeout)
	if d < RevokedNoticeTimeout-200*time.Millisecond || d > RevokedNoticeTimeout+2*time.Second {
		t.Fatalf("the window lasted %v, bound %v", d, RevokedNoticeTimeout)
	}
	// The node's own side of the open phone stream: the hub drops it with the connection. What the
	// peer sees is not asserted: a peer that holds the notice stream unread (as this one does) is
	// not told of the close by the transport for about 28 s on macOS, so a wait on its Recv
	// measures the operating system, not the node (issue 1795, study 0094).
	testwait.Eventually(t, "the hub dropped the phone stream", func() bool { return len(r.hub.Phones()) == 0 })
	testwait.Eventually(t, "the notice is no longer in flight", func() bool { _, busy := r.relay.telling.Load(r.kid.ID()); return !busy })
	if _, err := r.dial(t, r.kid, 0); err == nil {
		t.Fatal("a revoked peer reconnected after the window")
	}
}

// Over a relay circuit: the phone reaches the NAT node only through the relay, and the NAT
// node's cut reaches it on the circuit (a limited connection), within the same bound.
func TestRevokedPhoneLearnsOverTheRelay(t *testing.T) {
	m := newRelayMesh(t, nil)
	testwait.Eventually(t, "nat holds a reservation", m.reserved)
	if err := m.kid.h.Connect(t.Context(), m.circuit(t)); err != nil {
		t.Fatal(err)
	}
	got := make(chan Entry, 1)
	m.kid.OnRevoked(func(e Entry) { got <- e })
	conns := m.kid.h.Network().ConnsToPeer(m.nat.ID())
	if len(conns) == 0 || !conns[0].Stat().Limited {
		t.Fatal("the phone is not on a circuit to the node")
	}
	_, at := revokeKid(t, m, m.nat)
	select {
	case e := <-got:
		t.Logf("a revoked phone learned over the relay in %v", time.Since(at))
		if m.kid.Log().VerifyRevoked(e, m.kid.ID()) != nil {
			t.Fatal("not verifiable")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the revoked phone was not told over the relay")
	}
}

// A sync cannot start inside the notice window: goSync checks it in the goroutine that starts
// the sync, under the lock that marks the window. A window marked after goSync was called but
// before its goroutine ran is seen; a check made in the caller would miss it.
func TestRevokedWindowOpenedAfterGoSyncStopsTheSync(t *testing.T) {
	r := newPhoneRig(t)
	r.mustDial(t, 0)
	var syncs atomic.Int32
	r.kid.h.SetStreamHandler(Proto("acme", "members"), func(st network.Stream) { syncs.Add(1); _ = st.Reset() })

	r.relay.mu.Lock() // the goroutine goSync starts cannot pass its check until the window is marked
	r.relay.goSync(r.kid.ID())
	r.relay.telling.Store(r.kid.ID(), struct{}{})
	r.relay.mu.Unlock()
	time.Sleep(300 * time.Millisecond)
	if n := syncs.Load(); n != 0 {
		t.Fatalf("a sync was started inside the notice window (%d)", n)
	}
	r.relay.telling.Delete(r.kid.ID())
	r.relay.goSync(r.kid.ID())
	testwait.Eventually(t, "a sync outside the window", func() bool { return syncs.Load() > 0 })
}

// Twenty phones revoked at once: half take the notice, half hold it until the bound. The
// notices, their streams and goroutines are all gone about two seconds later.
func TestRevokedManyPhonesLeaveNothingBehind(t *testing.T) {
	const n = 20
	m := newRelayMeshN(t, nil, n)
	held := make(chan struct{})
	t.Cleanup(func() { close(held) })
	for i, c := range m.crowd {
		if i%2 == 0 {
			c.OnRevoked(func(Entry) {})
			continue
		}
		c.h.SetStreamHandler(m.relay.revokedProto(), func(st network.Stream) { <-held; _ = st.Reset() })
	}
	testwait.Eventually(t, "every phone is connected", func() bool {
		for _, c := range m.crowd {
			if m.relay.h.Network().Connectedness(c.ID()) != network.Connected {
				return false
			}
		}
		return true
	})
	settle := func() int {
		runtime.GC()
		time.Sleep(200 * time.Millisecond)
		return runtime.NumGoroutine()
	}
	base := settle()
	for _, c := range m.crowd {
		if _, err := m.relay.Log().Add(m.key, Entry{Action: ActRevoke, Peer: c.ID().String()}); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now()
	m.relay.changed("")
	testwait.Eventually(t, "every revoked phone is cut", func() bool {
		for _, c := range m.crowd {
			if m.relay.h.Network().Connectedness(c.ID()) == network.Connected {
				return false
			}
		}
		return true
	})
	testwait.Eventually(t, "no notice in flight", func() bool {
		for _, c := range m.crowd {
			if m.relay.tellingNow(c.ID()) {
				return false
			}
		}
		return true
	})
	took := time.Since(at)
	var after int
	testwait.Eventually(t, "goroutines back to the baseline", func() bool { after = settle(); return after <= base+3 })
	t.Logf("%d phones revoked at once: all cut and told in %v, goroutines %d before, %d after", n, took, base, after)
	if took > RevokedNoticeTimeout+3*time.Second {
		t.Fatalf("took %v, bound %v", took, RevokedNoticeTimeout)
	}
}
