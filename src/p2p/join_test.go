package p2p

import (
	"context"
	"crypto"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	lcrypto "github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	"github.com/libp2p/go-libp2p/p2p/protocol/identify"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/p2p/paircode"
	"github.com/inorbithr/ahto/src/testwait"
)

// fakeOpen reads an invite of the form "<id>|<unix expiry>|<state>": state "bad" does not
// verify. The real signature check is tested with the invite package in join_invite_test.go.
func fakeOpen(text, _ string, now time.Time) (InviteInfo, error) {
	f := strings.Split(text, "|")
	if len(f) != 3 {
		return InviteInfo{}, errors.New("unreadable")
	}
	exp, _ := strconv.ParseInt(f[1], 10, 64)
	info := InviteInfo{ID: f[0], Network: "acme", Expires: time.Unix(exp, 0)}
	switch {
	case f[2] == "bad":
		return info, errors.New("signature")
	case !now.Before(info.Expires):
		return info, errors.New("expired")
	}
	return info, nil
}

func inviteText(id string, exp time.Time, state string) string {
	return id + "|" + strconv.FormatInt(exp.Unix(), 10) + "|" + state
}

// iid is an invite id of the shape NewInviteID makes, numbered.
func iid(i int) string {
	b := []byte(strings.Repeat("A", 26))
	for k := 25; i > 0; k-- {
		b[k] = 'A' + byte(i%26) //nolint:gosec // i%26 fits
		i /= 26
	}
	return string(b)
}

type pairRig struct {
	skew   atomic.Int64  // ns the admin's join limits' clock is ahead; announce moves it past the per-peer interval
	hold   bool          // announce does not move the clock
	name   string        // the joiner's name in announce, "Ada's phone" when empty
	key    crypto.Signer // the joiner's answer key, nil for none
	admin  *Node
	srv    *Server
	joiner *Node
	ca     string
	sj     Settings // the joiner's settings and network, for a second node under the same identity
	sa     Settings // the admin's settings, and the CA key its log is signed with
	cakey  lcrypto.PrivKey
	jn     Network
}

// newPairRig is an admin that holds a CA key file and serves join, and a stranger node that
// can dial it.
func newPairRig(t *testing.T) *pairRig {
	t.Helper()
	key, ca, l := testMeshCA(t)
	sa, sj := testSettings(t, ModeServer), testSettings(t, ModeServer)
	sa.Limits.MaxConnsPerIP, sj.Limits.MaxConnsPerIP = 64, 64
	keyFor(t, sa)
	keyFor(t, sj)
	net := Network{ID: "acme", CA: ca}
	admit(t, l, key, randomID(t), "other")
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sa.CAKeyPath(net), []byte("not a key"), 0o600); err != nil { // only its existence says this node is the admin
		t.Fatal(err)
	}
	admin := start(t, sa, net)
	srv := NewServer([]*Node{admin}, nil).WithOps(Ops{
		OpenInvite:  fakeOpen,
		RevokedPath: func(id string) string { return filepath.Join(sa.Dir, id+".revoked") },
	})
	// The joiner lists the admin so its own gater lets it dial. Its DHT is off: the DHT dials
	// the bootstrap peers on its own schedule, and such a dial replaces a pairing connection
	// (the admin keeps one per peer), resetting the stream of an Announce in flight.
	sj.DHT = off()
	jn := net
	jn.Bootstrap = []string{addr(t, admin, "tcp")}
	joiner := start(t, sj, jn)
	r := &pairRig{admin: admin, srv: srv, joiner: joiner, ca: ca, sj: sj, jn: jn, sa: sa, cakey: key}
	admin.pair.lim.now = func() time.Time { return time.Now().Add(time.Duration(r.skew.Load())) }
	return r
}

// connReport says what both peers hold toward each other (transport, direction, age, open) and
// the admin's pairing table, so a failed attempt names its cause: a refusal at the admin's gater
// shows as the joiner's connection gone while the table holds another one.
func (r *pairRig) connReport() string {
	var b strings.Builder
	list := func(name string, h host.Host, to peer.ID) {
		cs := h.Network().ConnsToPeer(to)
		fmt.Fprintf(&b, "%s holds %d connections:", name, len(cs))
		for _, c := range cs {
			fmt.Fprintf(&b, " [%s %s age %s closed=%v]", c.RemoteMultiaddr(), c.Stat().Direction, time.Since(c.Stat().Opened).Round(time.Millisecond), c.IsClosed())
		}
		b.WriteByte('\n')
	}
	list("joiner", r.joiner.h, r.admin.ID())
	list("admin", r.admin.h, r.joiner.ID())
	if pc := r.admin.pair.lookup(r.joiner.ID()); pc != nil {
		fmt.Fprintf(&b, "admin pairing entry: %d conns held %s joining=%v; table size %d, live invites %d\n",
			r.admin.pair.slotConns(pc), r.admin.pair.now().Sub(pc.since).Round(time.Millisecond), pc.joining.Load(), r.admin.pair.conns.Load(), r.admin.pair.live.Load())
	} else {
		fmt.Fprintf(&b, "admin pairing entry: none; table size %d, live invites %d\n", r.admin.pair.conns.Load(), r.admin.pair.live.Load())
	}
	return b.String()
}

func (r *pairRig) live(t *testing.T, id string, ttl time.Duration) string {
	t.Helper()
	exp := time.Now().Add(ttl).Truncate(time.Second).Add(time.Second)
	r.admin.pair.addInvite(id, exp)
	return inviteText(id, exp, "ok")
}

func (r *pairRig) connect(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := r.joiner.h.Connect(ctx, peer.AddrInfo{ID: r.admin.ID(), Addrs: r.admin.h.Addrs()}); err != nil {
		t.Fatal(err)
	}
}

// settle waits until the admin's handler has finished and the pairing connection is gone: it
// closes the connection when the exchange ends, and the next attempt dials anew. What the
// handler wrote to the admin is then safe to read or replace from the test.
func (r *pairRig) settle(t *testing.T) {
	t.Helper()
	testwait.Eventually(t, "the last pairing connection is gone", func() bool {
		return r.admin.pair.conns.Load() == 0 && !connected(r.admin, r.joiner.ID()) &&
			r.joiner.h.Network().Connectedness(r.admin.ID()) != network.Connected
	})
}

func (r *pairRig) announce(t *testing.T, text, id string) (JoinResult, error) {
	t.Helper()
	if !r.hold {
		r.skew.Add(int64(JoinPeerInterval + time.Second)) // the abuse limits are not what these tests are about
	}
	r.settle(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := r.joiner.h.Connect(ctx, peer.AddrInfo{ID: r.admin.ID(), Addrs: r.admin.h.Addrs()}); err != nil {
		return JoinResult{}, err
	}
	name := r.name
	if name == "" {
		name = "Ada's phone"
	}
	return r.joiner.Announce(ctx, r.admin.ID(), text, id, name, 1, r.key)
}

// With no live invite a stranger is refused at the gater as before: no pairing connection,
// and its stream never opens.
func TestPairingGateClosedWithoutInvite(t *testing.T) {
	r := newPairRig(t)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	_ = r.joiner.h.Connect(ctx, peer.AddrInfo{ID: r.admin.ID(), Addrs: r.admin.h.Addrs()})
	if _, err := r.joiner.Announce(ctx, r.admin.ID(), "x", iid(1), "n", 1, nil); err == nil {
		t.Fatal("a stranger announced with no live invite")
	}
	testwait.Eventually(t, "the admin holds no connection to the stranger", func() bool { return !connected(r.admin, r.joiner.ID()) })
	if r.admin.pair.conns.Load() != 0 {
		t.Error("a pairing connection exists with no live invite")
	}
}

// A pairing peer can open join and identify and nothing else: every other protocol the host
// registers is reset.
func TestPairingPeerReachesOnlyJoinAndIdentify(t *testing.T) {
	r := newPairRig(t)
	r.live(t, iid(1), time.Minute)
	r.connect(t)
	protos := r.admin.h.Mux().Protocols()
	if len(protos) < 5 {
		t.Fatalf("the host registers %d protocols", len(protos))
	}
	for _, p := range protos {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		st, err := r.joiner.h.NewStream(ctx, r.admin.ID(), p)
		allowed := p == r.admin.pair.join || p == identify.ID
		if err != nil {
			cancel()
			if allowed {
				t.Errorf("%s: %v", p, err)
			}
			continue
		}
		_ = st.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		_, rerr := st.Read(make([]byte, 1))
		var ne interface{ Timeout() bool }
		timedOut := errors.As(rerr, &ne) && ne.Timeout()
		switch {
		case p == identify.ID && rerr != nil && !timedOut:
			t.Errorf("identify: %v", rerr)
		case p == r.admin.pair.join && !timedOut:
			t.Errorf("join: %v, want it open and waiting", rerr)
		case !allowed && (rerr == nil || timedOut):
			t.Errorf("%s was served to a pairing peer (read: %v)", p, rerr)
		}
		_ = st.Reset()
		cancel()
		if p == r.admin.pair.join { // one join stream per connection: the next test opens it anew
			r.connect(t)
		}
	}
}

// A full exchange gives the same six digits on both sides, and the request lists the name,
// kind, peer and invite as the joiner said them.
func TestPairingExchangeSameCode(t *testing.T) {
	r := newPairRig(t)
	id := iid(7)
	text := r.live(t, id, time.Minute)
	res, err := r.announce(t, text, id)
	if err != nil {
		t.Fatal(err)
	}
	rs, _, _ := r.admin.JoinRequests()
	if len(rs) != 1 {
		t.Fatalf("%d requests", len(rs))
	}
	got := rs[0]
	if got.Code != res.Code || len(got.Code) != paircode.Digits {
		t.Errorf("admin code %q, joiner code %q", got.Code, res.Code)
	}
	if got.Peer != r.joiner.ID() || got.Name != "Ada's phone" || got.Kind != 1 || got.InviteID != id {
		t.Errorf("request %+v", got)
	}
	if got.Expires.Sub(got.Received) > JoinRequestLife || !got.Expires.After(got.Received) {
		t.Errorf("expires %v after %v", got.Expires, got.Received)
	}
	testwait.Eventually(t, "the admin closes the pairing connection", func() bool { return r.admin.pair.conns.Load() == 0 })
}

// rawFirst is a first message by hand, for the tests that bend the protocol.
func rawFirst(invite, name string, nj []byte) []byte {
	commit, _ := paircode.Commit(nj)
	first := AppendFrame(nil, []byte(invite))
	first = AppendFrame(first, []byte(name))
	first = AppendFrame(first, []byte{1})
	first = AppendFrame(first, commit[:])
	first = AppendFrame(first, nil) // no answer key
	first = AppendFrame(first, nil)
	return AppendFrame(nil, first)
}

// A joiner that reveals another Nj than it committed to is refused, and nothing is listed.
func TestPairingWrongNjFails(t *testing.T) {
	r := newPairRig(t)
	id := iid(2)
	text := r.live(t, id, time.Minute)
	r.connect(t)
	st, err := r.joiner.h.NewStream(t.Context(), r.admin.ID(), r.admin.pair.join)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Reset() }()
	nj, _ := paircode.NewNonce()
	if _, err := st.Write(rawFirst(text, "n", nj)); err != nil {
		t.Fatal(err)
	}
	if _, err := readAnswer(st, paircode.NonceLen); err != nil {
		t.Fatal(err)
	}
	other, _ := paircode.NewNonce()
	if _, err := st.Write(AppendFrame(nil, other)); err != nil {
		t.Fatal(err)
	}
	_, err = readAnswer(st, 0)
	if err == nil || !strings.Contains(err.Error(), ReasonCommitMismatch) {
		t.Fatalf("answer: %v, want %s", err, ReasonCommitMismatch)
	}
	if rs, _, _ := r.admin.JoinRequests(); len(rs) != 0 {
		t.Errorf("%d requests listed", len(rs))
	}
}

// secondConn dials the admin from a second node that holds the joiner's key, the way a bootstrap
// dial, a simultaneous dial or an app retry reaches the admin with a second connection of the
// same peer. (A forced dial from the joiner's own host does not: libp2p reuses the connection
// it holds.) It waits until the admin holds two connections to the peer.
func (r *pairRig) secondConn(t *testing.T) *Node {
	t.Helper()
	two := start(t, r.sj, r.jn)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := two.h.Connect(ctx, peer.AddrInfo{ID: r.admin.ID(), Addrs: r.admin.h.Addrs()}); err != nil {
		t.Fatal(err)
	}
	return two
}

// A second connection of the same peer while a join is in flight is refused and closed: the
// join on the first connection gets its answer. (Before the fix the second replaced the first
// and the joiner's stream was reset.)
func TestPairingSecondConnectionKeepsJoinInFlight(t *testing.T) {
	r := newPairRig(t)
	id := iid(8)
	text := r.live(t, id, time.Minute)
	r.connect(t)
	first := r.admin.pair.lookup(r.joiner.ID())
	if first == nil {
		t.Fatal("no pairing connection")
	}
	st, err := r.joiner.h.NewStream(t.Context(), r.admin.ID(), r.admin.pair.join)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Reset() }()
	nj, _ := paircode.NewNonce()
	if _, err := st.Write(rawFirst(text, "n", nj)); err != nil {
		t.Fatal(err)
	}
	if _, err := readAnswer(st, paircode.NonceLen); err != nil { // the join is in flight: the admin awaits the reveal
		t.Fatal(err)
	}
	two := r.secondConn(t)
	testwait.Eventually(t, "the admin closes the second connection", func() bool {
		return two.h.Network().Connectedness(r.admin.ID()) != network.Connected
	})
	if got := r.admin.pair.lookup(r.joiner.ID()); got != first {
		t.Fatal("the second connection replaced the one with a join in flight")
	}
	if _, err := st.Write(AppendFrame(nil, nj)); err != nil {
		t.Fatal(err)
	}
	if _, err := readAnswer(st, 0); err != nil {
		t.Fatalf("the join in flight lost its answer: %v", err)
	}
}

// A joiner's dial can end with two connections (QUIC and TCP) and the stream opens on either:
// the admin holds both under the peer's one slot, the join on either completes, and the other
// connection is closed once the join stream is open. (Before, the second was refused while the
// first was younger than PairingMinHold, and when the first was the one the joiner dropped, the
// joiner's own stream failed with "connection failed": main's TestPairingSoak flake.)
func TestPairingHoldsBothConnectionsUntilJoinOpens(t *testing.T) {
	for _, viaSecond := range []bool{false, true} {
		t.Run(map[bool]string{false: "first", true: "second"}[viaSecond], func(t *testing.T) {
			r := newPairRig(t)
			id := iid(7)
			text := r.live(t, id, time.Minute)
			r.connect(t)
			two := r.secondConn(t)
			pc := r.admin.pair.lookup(r.joiner.ID())
			if pc == nil {
				t.Fatal("no pairing connection")
			}
			if n := r.admin.pair.slotConns(pc); n != 2 {
				t.Fatalf("the slot holds %d connections, want both", n)
			}
			use, other := r.joiner, two
			if viaSecond {
				use, other = two, r.joiner
			}
			st, err := use.h.NewStream(t.Context(), r.admin.ID(), r.admin.pair.join)
			if err != nil {
				t.Fatalf("the stream on a held connection failed: %v", err)
			}
			defer func() { _ = st.Reset() }()
			nj, _ := paircode.NewNonce()
			if _, err := st.Write(rawFirst(text, "n", nj)); err != nil {
				t.Fatal(err)
			}
			if _, err := readAnswer(st, paircode.NonceLen); err != nil { // the join is in flight
				t.Fatal(err)
			}
			testwait.Eventually(t, "the admin closes the other connection", func() bool {
				return other.h.Network().Connectedness(r.admin.ID()) != network.Connected
			})
			// The slot drops a connection on the network's Disconnected notice, which can land
			// after the peer sees the close: wait for the count to settle instead of reading it once.
			testwait.Eventually(t, "the slot holds only the join's connection", func() bool {
				return r.admin.pair.slotConns(pc) == 1
			})
			if _, err := st.Write(AppendFrame(nil, nj)); err != nil {
				t.Fatal(err)
			}
			if _, err := readAnswer(st, 0); err != nil {
				t.Fatalf("the join lost its answer: %v", err)
			}
		})
	}
}

// A closed connection leaves the slot at once: the slot of a peer whose only connection closed
// is gone without waiting for its timer, and a connection that closes beside a live one leaves
// the live one in the slot. A third live connection of one peer is refused.
func TestPairingClosedConnectionLeavesSlotAtOnce(t *testing.T) {
	r := newPairRig(t)
	r.live(t, iid(9), time.Minute)
	r.connect(t)
	two := r.secondConn(t)
	pc := r.admin.pair.lookup(r.joiner.ID())
	if pc == nil || r.admin.pair.slotConns(pc) != 2 {
		t.Fatal("the slot does not hold both connections")
	}
	_ = two.h.Network().ClosePeer(r.admin.ID())
	testwait.Eventually(t, "one connection leaves the slot", func() bool { return r.admin.pair.slotConns(pc) == 1 })
	if r.admin.pair.lookup(r.joiner.ID()) != pc {
		t.Fatal("the slot went with one of its connections")
	}
	_ = r.joiner.h.Network().ClosePeer(r.admin.ID())
	testwait.Eventually(t, "the slot is gone", func() bool {
		return r.admin.pair.lookup(r.joiner.ID()) == nil && r.admin.pair.conns.Load() == 0
	})
}

// A joiner whose dial ended with two connections drops one; the admin may have kept that one and
// refused the other. The kept connection is closed but holds the slot for PairingMinHold, so the joiner's
// dial is refused: Announce dials once more after that and succeeds (before the fix it failed with
// "connection failed": the flake of TestPairingSoak).
func TestPairingClosedYoungConnectionDoesNotBlockRedial(t *testing.T) {
	r := newPairRig(t)
	id := iid(11)
	text := r.live(t, id, time.Minute)
	r.connect(t)
	if r.admin.pair.lookup(r.joiner.ID()) == nil {
		t.Fatal("no pairing connection")
	}
	_ = r.joiner.h.Network().ClosePeer(r.admin.ID())
	testwait.Eventually(t, "the admin sees the connection closed", func() bool { return !connected(r.admin, r.joiner.ID()) })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := r.joiner.Announce(ctx, r.admin.ID(), text, id, "Ada's phone", 1, r.key); err != nil {
		t.Fatalf("the announce after a dropped young connection failed: %v", err)
	}
}

// A revoked invite and an expired one are refused, and a bad signature is unknown.
func TestPairingRefusesRevokedAndExpiredInvites(t *testing.T) {
	r := newPairRig(t)
	a, b, c := iid(3), iid(4), iid(5)
	ta := r.live(t, a, time.Minute)
	tb := r.live(t, b, time.Minute)
	exp := time.Now().Add(-time.Minute)
	tc := inviteText(c, exp, "ok")
	r.admin.pair.addInvite(iid(9), time.Now().Add(time.Minute)) // keeps the gate open
	if _, err := r.srv.RevokeInvite(t.Context(), &p2pv1.RevokeInviteRequest{Network: "acme", InviteId: a}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, text, id, reason string }{
		{"revoked", ta, a, ReasonInviteRevoked},
		{"expired", tc, c, ReasonInviteExpired},
		{"bad signature", inviteText(b, time.Now().Add(time.Minute), "bad"), b, ReasonInviteUnknown},
	} {
		_, err := r.announce(t, tc.text, tc.id)
		if err == nil || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: %v, want %s", tc.name, err, tc.reason)
		}
	}
	if _, err := r.announce(t, tb, b); err != nil {
		t.Errorf("a live invite: %v", err)
	}
}

// RevokeInvite drops the invite's waiting requests and closes the gate when it was the only
// live invite; a peer the log admits loses its request.
func TestPairingRevokeAndAdmitClearRequests(t *testing.T) {
	r := newPairRig(t)
	id := iid(6)
	text := r.live(t, id, time.Minute)
	if _, err := r.announce(t, text, id); err != nil {
		t.Fatal(err)
	}
	res, err := r.srv.RevokeInvite(t.Context(), &p2pv1.RevokeInviteRequest{Network: "acme", InviteId: id})
	if err != nil || res.GetPendingDropped() != 1 {
		t.Fatalf("revoke: %v dropped %d", err, res.GetPendingDropped())
	}
	if r.admin.pair.open() {
		t.Error("the gate stays open after the only live invite was revoked")
	}
	id2 := iid(8)
	text2 := r.live(t, id2, time.Minute)
	if _, err := r.announce(t, text2, id2); err != nil {
		t.Fatal(err)
	}
	// The admin admits the joiner: the entry reaches the node by ReloadLog, as AdmitMember does.
	if rs, _, _ := r.admin.JoinRequests(); len(rs) != 1 {
		t.Fatalf("%d requests before the admit", len(rs))
	}
	r.admin.pair.settle(func(p peer.ID) bool { return p == r.joiner.ID() })
	if rs, _, _ := r.admin.JoinRequests(); len(rs) != 0 {
		t.Errorf("%d requests after the admit", len(rs))
	}
}

// A pairing connection survives the node's enforce: it is not a member and has its own 30 seconds.
func TestPairingConnectionSurvivesEnforce(t *testing.T) {
	r := newPairRig(t)
	r.live(t, iid(1), time.Minute)
	r.connect(t)
	if r.admin.pair.lookup(r.joiner.ID()) == nil {
		t.Fatal("no pairing connection")
	}
	r.admin.enforce()
	if !connected(r.admin, r.joiner.ID()) {
		t.Error("enforce closed the pairing connection")
	}
}

// At most MaxPairingConns pairing connections: the ninth is refused.
func TestPairingNinthConnectionRefused(t *testing.T) {
	r := newPairRig(t) // its own stranger node may hold one of the slots: the cap is on all of them
	r.live(t, iid(1), time.Minute)
	var hosts []host.Host
	for range MaxPairingConns + 1 {
		h, err := libp2p.New(libp2p.NoListenAddrs, libp2p.Transport(tcp.NewTCPTransport), libp2p.Security(noise.ID, noise.New))
		if err != nil {
			t.Fatal(err)
		}
		hosts = append(hosts, h)
		_ = h.Connect(t.Context(), peer.AddrInfo{ID: r.admin.ID(), Addrs: r.admin.h.Addrs()})
	}
	testwait.Eventually(t, "the pairing slots fill", func() bool { return r.admin.pair.conns.Load() == MaxPairingConns })
	time.Sleep(300 * time.Millisecond)
	if n := r.admin.pair.conns.Load(); n != MaxPairingConns {
		t.Errorf("%d pairing connections, want %d", n, MaxPairingConns)
	}
	in := 0
	for _, h := range hosts {
		if connected(r.admin, h.ID()) {
			in++
		}
		_ = h.Close()
	}
	if in >= len(hosts) {
		t.Errorf("all %d hosts stayed connected", in)
	}
}

// A first message longer than 64 KiB is refused: the handler reads no more than that.
func TestPairingReadLimit(t *testing.T) {
	r := newPairRig(t)
	r.live(t, iid(1), time.Minute)
	r.connect(t)
	st, err := r.joiner.h.NewStream(t.Context(), r.admin.ID(), r.admin.pair.join)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Reset() }()
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], JoinReadLimit+1)
	_, _ = st.Write(h[:])
	_, _ = st.Write(make([]byte, 1024))
	_ = st.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := st.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("read: %v, want the stream reset", err)
	}
	testwait.Eventually(t, "the pairing connection closes", func() bool { return r.admin.pair.conns.Load() == 0 })
	// And a frame of exactly the limit that never completes is cut by the read limit and deadline, not held.
}

// A pairing connection that sends no first message is closed after 5 seconds.
func TestPairingFirstMessageTimeout(t *testing.T) {
	t.Parallel()
	r := newPairRig(t)
	r.live(t, iid(1), time.Minute)
	r.connect(t)
	if r.admin.pair.conns.Load() < 1 {
		t.Fatal("no pairing connection")
	}
	start := time.Now()
	testwait.Eventually(t, "the admin closes a silent pairing connection", func() bool { return r.admin.pair.conns.Load() == 0 })
	if d := time.Since(start); d < PairingFirstMessage-time.Second || d > PairingFirstMessage+3*time.Second {
		t.Errorf("closed after %v, want about %v", d, PairingFirstMessage)
	}
}

// The requests list: capped at 16 (the oldest evicted for a new invite, else refused) and each
// goes at its invite's expiry or after 10 minutes.
func TestJoinRequestCapAndExpiry(t *testing.T) {
	p := newPairing("acme")
	clock := time.Unix(1_800_000_000, 0)
	p.now = func() time.Time { return clock }
	far := clock.Add(24 * time.Hour)
	for i := range MaxJoinRequests {
		if !p.add(JoinRequest{Peer: randomID(t), InviteID: iid(i), Expires: far}) {
			t.Fatalf("request %d refused", i)
		}
	}
	// A new invite evicts the oldest.
	first, _, _ := p.list(nil)
	if !p.add(JoinRequest{Peer: randomID(t), InviteID: iid(100), Expires: far}) {
		t.Fatal("a request of a new invite was refused at the cap")
	}
	rs, _, _ := p.list(nil)
	if len(rs) != MaxJoinRequests || rs[0].InviteID != first[1].InviteID {
		t.Errorf("%d requests, oldest %s", len(rs), rs[0].InviteID)
	}
	// Another request under a listed invite is refused.
	if p.add(JoinRequest{Peer: randomID(t), InviteID: iid(100), Expires: far}) {
		t.Error("a second request of a listed invite was taken at the cap")
	}
	clock = clock.Add(JoinRequestLife - time.Second)
	if rs, _, _ := p.list(nil); len(rs) != MaxJoinRequests {
		t.Errorf("%d requests before 10 minutes", len(rs))
	}
	clock = clock.Add(2 * time.Second)
	if rs, _, _ := p.list(nil); len(rs) != 0 {
		t.Errorf("%d requests after 10 minutes", len(rs))
	}
	// An invite that expires sooner takes its request with it.
	p.add(JoinRequest{Peer: randomID(t), InviteID: iid(1), Expires: clock.Add(time.Minute)})
	clock = clock.Add(2 * time.Minute)
	if rs, _, _ := p.list(nil); len(rs) != 0 {
		t.Errorf("%d requests after the invite's expiry", len(rs))
	}
}

// The live invite count clears at expiry and at revoke.
func TestLiveInviteCount(t *testing.T) {
	p := newPairing("acme")
	p.addInvite("a", time.Now().Add(time.Hour))
	p.addInvite("b", time.Now().Add(150*time.Millisecond))
	if p.live.Load() != 2 {
		t.Fatalf("live %d", p.live.Load())
	}
	testwait.Eventually(t, "b expires", func() bool { return p.live.Load() == 1 })
	p.revokeInvite("a")
	if p.open() {
		t.Error("open after the last invite was revoked")
	}
	p.close()
}

type fakeWatch struct {
	grpc.ServerStream
	ctx  context.Context
	sent chan []*p2pv1.JoinRequest
}

func (f *fakeWatch) Context() context.Context { return f.ctx }
func (f *fakeWatch) Send(m *p2pv1.WatchJoinRequestsResponse) error {
	f.sent <- m.GetRequests()
	return nil
}
func (f *fakeWatch) SetHeader(metadata.MD) error  { return nil }
func (f *fakeWatch) SendHeader(metadata.MD) error { return nil }
func (f *fakeWatch) SetTrailer(metadata.MD)       {}

// WatchJoinRequests sends the whole list first, then the whole list at each change.
func TestWatchJoinRequests(t *testing.T) {
	r := newPairRig(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := &fakeWatch{ctx: ctx, sent: make(chan []*p2pv1.JoinRequest, 8)}
	done := make(chan error, 1)
	go func() { done <- r.srv.WatchJoinRequests(&p2pv1.WatchJoinRequestsRequest{Network: "acme"}, w) }()
	next := func() []*p2pv1.JoinRequest {
		select {
		case m := <-w.sent:
			return m
		case <-time.After(5 * time.Second):
			t.Fatal("no message")
			return nil
		}
	}
	if m := next(); len(m) != 0 {
		t.Fatalf("first message has %d requests", len(m))
	}
	id := iid(1)
	text := r.live(t, id, time.Minute)
	res, err := r.announce(t, text, id)
	if err != nil {
		t.Fatal(err)
	}
	m := next()
	if len(m) != 1 || m[0].GetCompareCode() != res.Code || m[0].GetPeerId() != r.joiner.ID().String() {
		t.Fatalf("after the announce: %v", m)
	}
	r.admin.pair.revokeInvite(id)
	if m := next(); len(m) != 0 {
		t.Fatalf("after the revoke: %d requests", len(m))
	}
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestValidJoinName(t *testing.T) {
	for name, ok := range map[string]bool{
		"Ada's phone": true, "": true, "Zoë": true, "日本語": true,
		"Zoë":                  false, // not NFC
		"a\u202eb":              false, // bidi override (Cf)
		"a\x00b":                false, // control
		"a\nb":                  false,
		"\u200bzero":            false, // zero width space (Cf)
		strings.Repeat("a", 65): false,
		strings.Repeat("a", 64): true,
		"\xff":                  false,
	} {
		if ValidJoinName(name) != ok {
			t.Errorf("ValidJoinName(%q) = %v", name, !ok)
		}
	}
}

// Many pairing attempts leave no goroutines behind and a flat heap: each attempt makes a pairing
// connection, an exchange and a closed connection; the list stays at its cap.
func TestPairingSoak(t *testing.T) {
	r := newPairRig(t)
	r.joiner.pair.redial = 0 // a joiner without the retry of #1663 (a phone library built before it) must pass too
	attempt := func(i int) {
		id := iid(i)
		text := r.live(t, id, time.Minute)
		if _, err := r.announce(t, text, id); err != nil {
			t.Fatalf("attempt %d: %v\n%s", i, err, r.connReport())
		}
		r.admin.pair.revokeInvite(id)
	}
	for i := range 20 { // warm up: connections, pools
		attempt(i)
	}
	settle := func() (int, uint64) {
		var ms runtime.MemStats
		for range 5 {
			runtime.GC()
			time.Sleep(50 * time.Millisecond)
		}
		runtime.ReadMemStats(&ms)
		return runtime.NumGoroutine(), ms.HeapAlloc
	}
	g0, h0 := settle()
	n := 300
	if testing.Short() {
		n = 60
	}
	for i := range n {
		attempt(100 + i)
	}
	testwait.Eventually(t, "pairing connections close", func() bool { return r.admin.pair.conns.Load() == 0 })
	// A refused stranger's QUIC handshake can still be waiting for the client certificate on the
	// listening side (a conn run loop, its send queue, the handshake and its accept goroutine, four
	// goroutines each). libp2p ends it by its handshake idle timeout, so the goroutines come back to
	// the baseline within that bound, not at once. The wait is bounded (testwait.Eventually, 10s).
	// The path that leaves one is the joiner's dial with both a QUIC and a TCP address known: the
	// transport that loses the race is cancelled (study 0096).
	testwait.Eventually(t, "goroutines back to baseline", func() bool { return settledGoroutines() <= g0+5 })
	g1, h1 := settle()
	t.Logf("goroutines %d -> %d, heap %d KiB -> %d KiB after %d attempts", g0, g1, h0>>10, h1>>10, n)
	if g1 > g0+5 {
		t.Errorf("goroutines %d -> %d", g0, g1)
	}
	if h1 > h0+4<<20 {
		t.Errorf("heap %d -> %d bytes", h0, h1)
	}
}

// compile-time: the wrapper is a resource manager and the scope a stream scope.
var (
	_ network.ResourceManager       = pairingRM{}
	_ network.StreamManagementScope = (*pairingScope)(nil)
)

// BenchmarkPairingStreamOpen is the cost the resource manager wrapper adds to each inbound
// stream open, for a member peer: "main" is the manager alone (what main does), "idle" the
// wrapper with no pairing connection (one atomic load), "busy" with a pairing connection held
// elsewhere (a read-locked map lookup).
func BenchmarkPairingStreamOpen(b *testing.B) {
	rm, err := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(rcmgr.InfiniteLimits))
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = rm.Close() }()
	member := randomID(b)
	p := newPairing("acme")
	w := pairingRM{ResourceManager: rm, p: p}
	for name, open := range map[string]func() (network.StreamManagementScope, error){
		"main": func() (network.StreamManagementScope, error) { return rm.OpenStream(member, network.DirInbound) },
		"idle": func() (network.StreamManagementScope, error) { return w.OpenStream(member, network.DirInbound) },
		"busy": func() (network.StreamManagementScope, error) {
			if p.conns.Load() == 0 {
				p.peers[randomID(b)] = &pairConn{}
				p.conns.Store(1)
			}
			return w.OpenStream(member, network.DirInbound)
		},
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				s, err := open()
				if err != nil {
					b.Fatal(err)
				}
				s.Done()
			}
		})
	}
}

// BenchmarkGaterSecured is InterceptSecured for a member and for a refused stranger: "main" is a
// gater with no pairing state (what main does), "idle" with the state and no live invite, "live"
// with a live invite (a stranger is let in).
func BenchmarkGaterSecured(b *testing.B) {
	self, member, stranger := randomID(b), randomID(b), randomID(b)
	key, ca, l := testMeshCA(b)
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: member.String(), Name: "m"}); err != nil {
		b.Fatal(err)
	}
	_ = ca
	pol := NewPolicy(self, Network{ID: "acme"}, l)
	for _, mode := range []string{"main", "idle", "live"} {
		g := &gater{}
		if mode != "main" {
			g.pair = newPairing("acme")
		}
		if mode == "live" {
			g.pair.addInvite("x", time.Now().Add(time.Hour))
		}
		g.policy.Store(pol)
		for who, id := range map[string]peer.ID{"member": member, "stranger": stranger} {
			b.Run(mode+"/"+who, func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					g.InterceptSecured(network.DirInbound, id, nil)
				}
			})
		}
	}
}
