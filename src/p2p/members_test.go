package p2p

import (
	"crypto/rand"
	stdtls "crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/pnet"
	"github.com/libp2p/go-libp2p/p2p/security/noise"
	tls "github.com/libp2p/go-libp2p/p2p/security/tls"
	"github.com/libp2p/go-libp2p/p2p/transport/tcp"

	"github.com/inorbithr/ahto/src/internal/testcert"
	"github.com/inorbithr/ahto/src/testwait"
)

// testMeshCA is a CA key in its own directory and a log that holds only its genesis.
func testMeshCA(t testing.TB) (crypto.PrivKey, string, *Log) {
	t.Helper()
	key, _, err := LoadKey(filepath.Join(t.TempDir(), "acme.ca.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	ca, err := PublicCA(key)
	if err != nil {
		t.Fatal(err)
	}
	l := NewLog("acme", nil)
	if _, err := l.Add(key, Entry{Action: ActGenesis, Key: ca}); err != nil {
		t.Fatal(err)
	}
	return key, ca, l
}

func admit(t testing.TB, l *Log, key crypto.PrivKey, id peer.ID, name string) Entry {
	t.Helper()
	e, err := l.Add(key, Entry{Action: ActAdmit, Peer: id.String(), Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func randomID(t testing.TB) peer.ID {
	t.Helper()
	_, pub, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// A fork is classified by each branch's own admin timeline: an entry that chains on
// another branch, signed by a key this log names, is a fork even where this log took the
// delegation back. A validly signed entry of a key this log never named, on
// another branch, is a bad entry.
func TestLogForkUsesOwnBranchTimeline(t *testing.T) {
	key, _, l := testMeshCA(t)
	other := NewLog("acme", nil)
	if _, err := other.Merge(l.Since(0)[:1]); err != nil {
		t.Fatal(err)
	}
	dkey, _, err := LoadKey(filepath.Join(t.TempDir(), "d.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	dpub, _ := PublicCA(dkey)
	admit(t, l, key, randomID(t), "a")
	admit(t, l, key, randomID(t), "b")
	if _, err := l.Add(key, Entry{Action: ActDelegate, Key: dpub}); err != nil {
		t.Fatal(err)
	}
	// This log took the delegation back since: dkey is known to it, an admin no longer.
	if _, err := l.Add(key, Entry{Action: ActUndelegate, Key: dpub}); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Add(key, Entry{Action: ActDelegate, Key: dpub}); err != nil {
		t.Fatal(err)
	}
	theirs := admit(t, other, dkey, randomID(t), "c")
	// It chains on entries this log does not hold, so alone it says nothing: the sync
	// walks back to the entry where the branches part (TestSyncFindsHiddenFork).
	if _, err := l.Append(theirs); !errors.Is(err, ErrDiverged) {
		t.Errorf("an entry of a delegate on another branch: %v, want %v", err, ErrDiverged)
	}
	// The entry where the branches part chains on ours, and our own timeline calls it.
	if _, err := l.Append(other.Since(0)[1]); !errors.Is(err, ErrFork) {
		t.Errorf("the entry where the branches part: %v, want %v", err, ErrFork)
	}
	// A stranger: its own log, its own CA, a valid signature, never named in ours.
	skey, _, sl := testMeshCA(t)
	admit(t, sl, skey, randomID(t), "s")
	if _, err := l.Append(sl.Since(0)[0]); !errors.Is(err, ErrBadEntry) {
		t.Errorf("a stranger's genesis: %v, want %v", err, ErrBadEntry)
	}
	if _, err := l.Append(admit(t, sl, skey, randomID(t), "t")); !errors.Is(err, ErrDiverged) {
		t.Errorf("an unknown key's entry on another branch: %v, want %v", err, ErrDiverged)
	}
}

// A fork below the entry a longer peer sends first is not hidden. The peer sends from our
// last index, whose signer is a key only its branch delegated; the sync walks back to the
// entry where the branches part and calls it, whatever the peer's version.
func TestSyncFindsHiddenFork(t *testing.T) {
	key, ca, base := testMeshCA(t)
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeServer)
	a, b := keyFor(t, sa), keyFor(t, sb)
	admit(t, base, key, a, "bootstrap-1")
	admit(t, base, key, b, "server-b")
	dkey, _, err := LoadKey(filepath.Join(t.TempDir(), "d.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	dpub, _ := PublicCA(dkey)
	branch := func() *Log {
		l := NewLog("acme", nil)
		if _, err := l.Merge(base.Since(0)); err != nil {
			t.Fatal(err)
		}
		return l
	}
	// a's branch: the CA delegates dkey, which admits two peers. b's branch: the CA admits
	// two peers itself, so the first entry a sends (index 4) is dkey's, which b never saw.
	la, lb := branch(), branch()
	if _, err := la.Add(key, Entry{Action: ActDelegate, Key: dpub}); err != nil {
		t.Fatal(err)
	}
	admit(t, la, dkey, randomID(t), "x")
	admit(t, la, dkey, randomID(t), "y")
	admit(t, lb, key, randomID(t), "p")
	admit(t, lb, key, randomID(t), "q")
	net := Network{ID: "acme", CA: ca}
	if err := la.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	if err := lb.Save(sb.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	onA := net
	onA.Bootstrap = []string{addr(t, na, "quic-v1")}
	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "a sees b", func() bool { return connected(na, b) })
	// A walk already in flight for a peer takes every further trigger: a diverged sync
	// opens no second walk, so a peer cannot make us open streams by repeating it.
	testwait.Eventually(t, "no walk of b's own in flight", func() bool {
		_, busy := nb.walking.LoadOrStore(na.ID(), struct{}{})
		return !busy
	})
	for i := 0; i < 3; i++ {
		if _, _, err := nb.Sync(t.Context(), na.ID()); err != nil {
			t.Fatalf("a diverged sync while a walk is in flight, try %d: %v, want it dropped (nil)", i, err)
		}
	}
	nb.walking.Delete(na.ID())
	if _, _, err := nb.Sync(t.Context(), na.ID()); !errors.Is(err, ErrFork) {
		t.Fatalf("b syncing with a, whose branch parts from b's below the entry a sends first: %v, want %v", err, ErrFork)
	}
	if _, busy := nb.walking.Load(na.ID()); busy {
		t.Fatal("the walk left its mark behind")
	}
}

// The log takes only the next entry, signed by the CA, on the right chain: a forged
// signature, a wrong prev, a gap, a stranger's key and a second history are each
// refused, and a log survives a save and a load.
func TestLog(t *testing.T) {
	key, ca, l := testMeshCA(t)
	b, c := randomID(t), randomID(t)
	e1 := admit(t, l, key, b, "laptop-1")

	if ok, err := l.Append(e1); ok || err != nil {
		t.Errorf("the same entry again: %v %v", ok, err)
	}
	forged := e1
	forged.Name = "someone else"
	if _, err := l.Append(forged); !errors.Is(err, ErrBadEntry) {
		t.Errorf("a changed entry: %v", err)
	}
	// A second log of the same CA with another history forks at entry 1.
	l2 := NewLog("acme", nil)
	if _, err := l2.Merge(l.Since(0)[:1]); err != nil {
		t.Fatal(err)
	}
	other := admit(t, l2, key, c, "laptop-2")
	if _, err := l.Append(other); !errors.Is(err, ErrFork) {
		t.Errorf("a second history: %v", err)
	}
	admit(t, l2, key, b, "laptop-1")
	e3 := admit(t, l2, key, b, "laptop-1b")
	if _, err := l.Append(e3); !errors.Is(err, ErrGap) {
		t.Errorf("a skipped index: %v", err)
	}
	// Signed by the CA, but chained to another genesis.
	l3 := NewLog("acme", nil)
	if _, err := l3.Add(key, Entry{Action: ActGenesis, Key: ca, Time: time.Now().Add(-time.Hour).UTC()}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Append(admit(t, l3, key, c, "x")); !errors.Is(err, ErrDiverged) {
		t.Errorf("an entry from another chain: %v", err)
	}
	wrongPrev := admit(t, l3, key, c, "y")
	wrongPrev.Index = 2
	if _, err := l.Append(wrongPrev); !errors.Is(err, ErrBadEntry) {
		t.Errorf("a wrong prev: %v", err)
	}
	stranger, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(stranger, Entry{Action: ActAdmit, Peer: c.String()}); !errors.Is(err, ErrBadEntry) {
		t.Errorf("a stranger's key: %v", err)
	}
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: c.String(), Roles: []string{"root"}}); !errors.Is(err, ErrBadEntry) {
		t.Errorf("an unknown role: %v", err)
	}

	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: b.String()}); err != nil {
		t.Fatal(err)
	}
	if m, ok := l.Member(b); !ok || m.Live(time.Now()) || m.Name != "laptop-1" {
		t.Errorf("revoked member %+v %v", m, ok)
	}
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: c.String(), Expires: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if m, _ := l.Member(c); m.Live(time.Now()) || !m.Has(RoleMember) {
		t.Errorf("expired member %+v", m)
	}

	path := filepath.Join(t.TempDir(), "acme.members")
	if err := l.Save(path); err != nil {
		t.Fatal(err)
	}
	pub, err := ParseCA(ca)
	if err != nil {
		t.Fatal(err)
	}
	back, err := LoadLog(path, "acme", pub, "")
	if err != nil || back.Fingerprint() != l.Fingerprint() || back.Len() != l.Len() {
		t.Errorf("load: %v %d/%d", err, back.Len(), l.Len())
	}
	otherPub, err := ParseCA(FormatCA(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLog(path, "acme", otherPub, ""); err == nil {
		t.Error("a log of another CA loaded")
	}
}

// A log pinned to a fingerprint takes the genesis that hashes to it and refuses a second
// genesis the same CA key signed, whether it is merged or loaded from a file. This is the
// FingerprintPinned invariant of atlas/specs/InviteJoin.tla (issue #363).
func TestLogPinsTheGenesis(t *testing.T) {
	key, ca, real := testMeshCA(t)
	pub, err := ParseCA(ca)
	if err != nil {
		t.Fatal(err)
	}
	other := NewLog("acme", nil)
	if _, err := other.Add(key, Entry{Action: ActGenesis, Key: ca, Time: time.Now().UTC().Add(time.Hour).Truncate(time.Second)}); err != nil {
		t.Fatal(err)
	}
	twin := other.Since(0)
	if twin[0].hash() == real.Fingerprint() {
		t.Fatal("no second genesis to test with")
	}

	pinned := NewLog("acme", pub)
	pinned.Pin(real.Fingerprint())
	if _, err := pinned.Merge(twin); !errors.Is(err, ErrBadEntry) {
		t.Errorf("a second genesis of the CA key into a pinned log: %v", err)
	}
	if pinned.Len() != 0 {
		t.Errorf("a refused genesis left %d entries", pinned.Len())
	}
	if _, err := pinned.Merge(real.Since(0)); err != nil {
		t.Errorf("the pinned genesis: %v", err)
	}

	// The same through a file: no pin takes either, a pin only its own.
	path := filepath.Join(t.TempDir(), "acme.members")
	if err := other.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLog(path, "acme", pub, ""); err != nil {
		t.Errorf("an unpinned load of a genesis the CA signed: %v", err)
	}
	if _, err := LoadLog(path, "acme", pub, real.Fingerprint()); err == nil {
		t.Error("a pinned load took a genesis the fingerprint does not name")
	}
}

// A key the CA delegated signs admits until the CA undelegates it; it never delegates
// itself; a node that replays the chain agrees at every step. This is the SignedByAdmin
// invariant of atlas/specs/MembershipLog.tla (RFC 0036).
func TestDelegatedKeySigns(t *testing.T) {
	key, _, l := testMeshCA(t)
	admin, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	adminKey, err := PublicCA(admin)
	if err != nil {
		t.Fatal(err)
	}
	b, c := randomID(t), randomID(t)

	if _, err := l.Add(admin, Entry{Action: ActAdmit, Peer: b.String()}); !errors.Is(err, ErrBadEntry) {
		t.Errorf("an admit before the delegation: %v", err)
	}
	if _, err := l.Add(key, Entry{Action: ActDelegate, Key: adminKey}); err != nil {
		t.Fatal(err)
	}
	admit(t, l, admin, b, "laptop-1")
	other, err := PublicCA(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(admin, Entry{Action: ActDelegate, Key: other}); !errors.Is(err, ErrBadEntry) {
		t.Errorf("a delegated key delegating: %v", err)
	}
	if _, err := l.Add(key, Entry{Action: ActUndelegate, Key: adminKey}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(admin, Entry{Action: ActRevoke, Peer: b.String()}); !errors.Is(err, ErrBadEntry) {
		t.Errorf("a revoke after the undelegation: %v", err)
	}
	admit(t, l, key, c, "laptop-2")

	replay := NewLog("acme", nil)
	if n, err := replay.Merge(l.Since(0)); err != nil || uint64(n) != l.Len() {
		t.Fatalf("replay: %d of %d, %v", n, l.Len(), err)
	}
	if replay.Fingerprint() != l.Fingerprint() {
		t.Error("the replayed log differs")
	}
	if m, ok := replay.Member(b); !ok || !m.Live(time.Now()) {
		t.Errorf("the delegated admit after replay: %+v %v", m, ok)
	}
}

// A members network: a node that holds only the CA and a bootstrap pin fetches the log
// and gets in; a stranger and an expired member are refused; an entry the admin adds on
// the bootstrap node spreads A to B to C; a revoked member is cut off; an admin node
// publishes entries to the bootstrap node.
func TestMembers(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb, sc := testSettings(t, ModeServer), testSettings(t, ModeServer), testSettings(t, ModeClient)
	sd, se, sx := testSettings(t, ModeClient), testSettings(t, ModeClient), testSettings(t, ModeClient)
	a, b, c, d, e, x := keyFor(t, sa), keyFor(t, sb), keyFor(t, sc), keyFor(t, sd), keyFor(t, se), keyFor(t, sx)
	admit(t, l, key, a, "bootstrap-1")
	admit(t, l, key, b, "server-b")
	admit(t, l, key, c, "laptop-c")
	admit(t, l, key, x, "admin")
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: e.String(), Name: "gone", Expires: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatal(err)
	}
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)

	// B has no log, only the CA and A: it fetches the log from A.
	onA := net
	onA.Bootstrap = []string{addr(t, na, "quic-v1")}
	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := nb.Log().Len(); n != l.Len() { // Start returns once the log is traded
		t.Fatalf("b holds %d entries when Start returns, want %d", n, l.Len())
	}
	if nb.Log().Fingerprint() != l.Fingerprint() {
		t.Errorf("fingerprint %s, want %s", nb.Log().Fingerprint(), l.Fingerprint())
	}
	// B takes entries in memory as they arrive and saves the file after the sync ends,
	// so the file is awaited too, not read the moment the count matches.
	testwait.Eventually(t, "b saves the log", func() bool {
		on, err := ReadEntries(sb.LogPath(net))
		return err == nil && uint64(len(on)) == l.Len()
	})

	// C knows only B; B admits it from the log it fetched.
	onB := net
	onB.Bootstrap = []string{addr(t, nb, "tcp")}
	nc := start(t, sc, onB)
	if err := nc.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if n := nc.Log().Len(); n != l.Len() { // Start returns once the log is traded
		t.Fatalf("c holds %d entries when Start returns, want %d", n, l.Len())
	}

	// D is no member, E's membership ran out: A refuses both.
	for _, s := range []Settings{sd, se} {
		nd := start(t, s, onA)
		if err := nd.Start(t.Context()); err == nil {
			t.Errorf("%s got in", keyFor(t, s))
		}
		if n := nd.Log().Len(); n != 0 {
			t.Errorf("%s holds %d entries of a log it was refused", keyFor(t, s), n)
		}
	}
	if connected(na, d) || connected(na, e) {
		t.Error("a kept a refused peer")
	}

	// The admin adds an entry to A's log file and reloads A: it reaches C through B.
	newcomer := randomID(t)
	admit(t, l, key, newcomer, "newcomer")
	adminSave(t, na, l, sa.LogPath(net))
	testwait.Eventually(t, "the entry reaches c", func() bool { return nc.Log().Len() == l.Len() })

	// Revoking B cuts it off A at once.
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: b.String()}); err != nil {
		t.Fatal(err)
	}
	adminSave(t, na, l, sa.LogPath(net))
	testwait.Eventually(t, "a cuts b off", func() bool { return !connected(na, b) })

	// The admin node, a member, publishes a new entry to A.
	adminLog := NewLog("acme", nil)
	if _, err := adminLog.Merge(l.Since(0)); err != nil {
		t.Fatal(err)
	}
	admit(t, adminLog, key, randomID(t), "late")
	if err := adminLog.Save(sx.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	nx := start(t, sx, onA)
	ai, err := peer.AddrInfoFromString(onA.Bootstrap[0])
	if err != nil {
		t.Fatal(err)
	}
	if errs := nx.Publish(t.Context(), []peer.AddrInfo{*ai}); errs[0] != nil {
		t.Fatalf("publish: %v", errs[0])
	}
	if na.Log().Len() != adminLog.Len() {
		t.Errorf("a has %d entries after publish, want %d", na.Log().Len(), adminLog.Len())
	}
	if on, err := ReadEntries(sa.LogPath(net)); err != nil || uint64(len(on)) != adminLog.Len() {
		t.Errorf("a's log file has %d entries: %v", len(on), err)
	}
}

// writePSK gives every node's directory the same acme.psk.
type resetStream struct {
	network.Stream
	reset bool
}

func (s *resetStream) Reset() error { s.reset = true; return nil }

// A sync that arrives as the node closes is reset, not answered, so nothing is saved
// after Close returns.
func TestNoSyncAfterClose(t *testing.T) {
	s := testSettings(t, ModeClient)
	keyFor(t, s)
	_, ca, _ := testMeshCA(t)
	nd := start(t, s, Network{ID: "acme", CA: ca})
	if err := nd.Close(); err != nil {
		t.Fatal(err)
	}
	st := &resetStream{}
	nd.handleSync(st)
	if !st.reset {
		t.Error("a closed node answered a sync")
	}
}

func writePSK(t *testing.T, ss ...Settings) {
	t.Helper()
	psk := "/key/swarm/psk/1.0.0/\n/base16/\n" + hex.EncodeToString(make([]byte, 32)) + "\n"
	for _, s := range ss {
		if err := os.WriteFile(filepath.Join(s.Dir, "acme.psk"), []byte(psk), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// Nodes that hold the same psk connect over TCP; a node without it cannot, even when
// the peer list lets it in.
func TestPSK(t *testing.T) {
	sa, sb, sc := testSettings(t, ModeServer), testSettings(t, ModeClient), testSettings(t, ModeClient)
	b, c := keyFor(t, sb), keyFor(t, sc)
	keyFor(t, sa)
	writePSK(t, sa, sb)
	sa.Listen = []string{"/ip4/127.0.0.1/tcp/0"}
	na := start(t, sa, Network{ID: "acme", PSKFile: "acme.psk", Peers: []Peer{{ID: b.String()}, {ID: c.String()}}})
	boot := []string{addr(t, na, "tcp")}
	nb := start(t, sb, Network{ID: "acme", PSKFile: "acme.psk", Bootstrap: boot})
	if err := nb.Start(t.Context()); err != nil {
		t.Errorf("same psk: %v", err)
	}
	// The link is TLS 1.3 (offered before Noise). libp2p does not expose the TLS state,
	// so the key exchange is not observed here: TestTLSKeyExchange pins what Go negotiates
	// for the config go-libp2p builds (MinVersion TLS 1.3, no CurvePreferences,
	// p2p/security/tls/crypto.go), the hybrid X25519MLKEM768.
	if cs := nb.Host().Network().ConnsToPeer(na.ID()); len(cs) == 0 || cs[0].ConnState().Security != tls.ID {
		t.Errorf("security over the psk link: %v, want %s", cs, tls.ID)
	}
	if err := start(t, sc, Network{ID: "acme", Bootstrap: boot}).Start(t.Context()); err == nil {
		t.Error("no psk got in")
	}
	if _, err := LoadPSK(filepath.Join(sc.Dir, "missing.psk")); err == nil || !strings.Contains(err.Error(), "psk") {
		t.Errorf("a missing psk: %v", err)
	}
}

// A stored "ed25519:<base64>" value parses to the same bytes and formats back unchanged.
func TestCAStringRoundTrip(t *testing.T) {
	const stored = "ed25519:AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	pub, err := ParseCA(stored)
	if err != nil {
		t.Fatal(err)
	}
	if pub[1] != 1 || pub[31] != 31 || FormatCA(pub) != stored {
		t.Fatalf("round trip gave %q", FormatCA(pub))
	}
}

// With a membership log the log alone decides: a peers entry says where to dial, it does
// not let anyone in. Without a log the peers list is the allow list.
func TestPolicyLogDecides(t *testing.T) {
	key, _, l := testMeshCA(t)
	live, revoked, unlisted := keyFor(t, testSettings(t, ModeClient)), keyFor(t, testSettings(t, ModeClient)), keyFor(t, testSettings(t, ModeClient))
	admit(t, l, key, live, "live")
	admit(t, l, key, revoked, "revoked")
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: revoked.String()}); err != nil {
		t.Fatal(err)
	}
	n := Network{ID: "acme", Peers: []Peer{{ID: live.String()}, {ID: revoked.String()}}}
	self := keyFor(t, testSettings(t, ModeClient))

	p := NewPolicy(self, n, l)
	if !p.Allowed(live) || p.Allowed(revoked) {
		t.Errorf("live %v, revoked %v; want true, false", p.Allowed(live), p.Allowed(revoked))
	}
	if p.Allowed(unlisted) {
		t.Error("a peer the log does not name got in")
	}
	n.Peers = nil
	if !NewPolicy(self, n, l).Allowed(live) {
		t.Error("a live member needs no peers entry")
	}
	off := Network{ID: "acme", Peers: []Peer{{ID: live.String(), Enabled: off()}}}
	if NewPolicy(self, off, l).Allowed(live) {
		t.Error("a disabled peer got in")
	}

	n.Peers = []Peer{{ID: revoked.String()}}
	if !NewPolicy(self, n, nil).Allowed(revoked) {
		t.Error("without a log the peers list is the allow list")
	}
}

// Go's default key exchange for a TLS 1.3 config with no CurvePreferences, the shape
// go-libp2p's TLS transport uses, is the post-quantum hybrid X25519MLKEM768
// (go.dev/issue/67061). A GODEBUG or a Go change that drops it fails here.
func TestTLSKeyExchange(t *testing.T) {
	cert := testcert.Leaf(t, nil, testcert.Options{}).TLS()
	sc, cc := net.Pipe()
	t.Cleanup(func() { _ = sc.Close(); _ = cc.Close() })
	go func() {
		_ = stdtls.Server(sc, &stdtls.Config{MinVersion: stdtls.VersionTLS13, Certificates: []stdtls.Certificate{cert}}).HandshakeContext(t.Context())
	}()
	c := stdtls.Client(cc, &stdtls.Config{MinVersion: stdtls.VersionTLS13, InsecureSkipVerify: true})
	if err := c.HandshakeContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := c.ConnectionState().CurveID; got != stdtls.X25519MLKEM768 {
		t.Errorf("key exchange %v, want X25519MLKEM768", got)
	}
}

// BenchmarkHandshake is the cost to set up one connection (dial, pnet, security, yamux)
// with Noise and with TLS, over the psk, on loopback.
func BenchmarkHandshake(b *testing.B) {
	psk, err := pnet.DecodeV1PSK(strings.NewReader("/key/swarm/psk/1.0.0/\n/base16/\n" + hex.EncodeToString(make([]byte, 32)) + "\n"))
	if err != nil {
		b.Fatal(err)
	}
	for name, sec := range map[string]libp2p.Option{
		"noise": libp2p.Security(noise.ID, noise.New),
		"tls":   libp2p.Security(tls.ID, tls.New),
	} {
		b.Run(name, func(b *testing.B) {
			opts := []libp2p.Option{libp2p.Transport(tcp.NewTCPTransport), sec, libp2p.PrivateNetwork(psk), libp2p.NoListenAddrs}
			srv, err := libp2p.New(append(opts, libp2p.ListenAddrStrings("/ip4/127.0.0.1/tcp/0"))...)
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = srv.Close() }()
			cli, err := libp2p.New(opts...)
			if err != nil {
				b.Fatal(err)
			}
			defer func() { _ = cli.Close() }()
			info := peer.AddrInfo{ID: srv.ID(), Addrs: srv.Addrs()}
			b.ReportAllocs()
			for b.Loop() {
				if err := cli.Connect(b.Context(), info); err != nil {
					b.Fatal(err)
				}
				_ = cli.Network().ClosePeer(srv.ID())
			}
		})
	}
}

// A connection the gater let in before a revoke can register after the revoke's enforce
// took its peer snapshot. The node closes it when it connects, not at the next tick.
func TestMembersRevokedLateConnection(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeServer)
	a, b := keyFor(t, sa), keyFor(t, sb)
	admit(t, l, key, a, "bootstrap-1")
	admit(t, l, key, b, "server-b")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	held, release := make(chan struct{}), make(chan struct{})
	na.g.secured = func(id peer.ID) {
		if id == b {
			close(held)
			<-release
		}
	}
	onA := net
	onA.Bootstrap = []string{addr(t, na, "quic-v1")}
	nb := start(t, sb, onA)
	started := make(chan struct{})
	go func() { _ = nb.Start(t.Context()); close(started) }()

	<-held // b passed the gater; its connection is not registered yet
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: b.String()}); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	if _, err := na.ReloadLog(); err != nil { // enforce runs now and sees no connection
		t.Fatal(err)
	}
	close(release)
	<-started
	testwait.Eventually(t, "a closes the late connection of revoked b", func() bool { return !connected(na, b) })
}

// A peer the log has revoked gets no members log from a sync stream it opens, even before
// the node's enforce has closed its connection.
func TestSyncChecksAccessPerStream(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeServer)
	a, b := keyFor(t, sa), keyFor(t, sb)
	admit(t, l, key, a, "bootstrap-1")
	admit(t, l, key, b, "server-b")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	onA := net
	onA.Bootstrap = []string{addr(t, na, "quic-v1")}
	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "a sees b", func() bool { return connected(na, b) })

	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: b.String()}); err != nil {
		t.Fatal(err)
	}
	// The revoke reaches a's log without enforce running, as in the window before it does.
	if _, err := na.log.Merge(l.Since(0)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := nb.Sync(t.Context(), na.ID()); err == nil {
		t.Fatal("a served its members log to revoked b on a new sync stream")
	}
}

// cutOff says whether err is how a stream ends when the other node no longer allows us: it
// reset the stream, or closed the connection as gated (cutConns). network.ErrReset alone also
// matches a host that was closed, on either side.
func cutOff(err error) bool {
	return errors.Is(err, &network.StreamError{Remote: true}) ||
		errors.Is(err, &network.ConnError{Remote: true, ErrorCode: network.ConnGated})
}

// A revoke that lands while a sync is running ends it: the entries b has not yet received
// are not sent, though the stream was opened and the first bytes written while b was allowed.
func TestSyncStopsWhenRevokedMidExchange(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeServer)
	a, b := keyFor(t, sa), keyFor(t, sb)
	admit(t, l, key, a, "bootstrap-1")
	admit(t, l, key, b, "server-b")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	onA := net
	onA.Bootstrap = []string{addr(t, na, "quic-v1")}
	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "a sees b", func() bool { return connected(na, b) })

	// b opens a sync and reads a's head, so a's handler is inside the exchange.
	st, err := nb.h.NewStream(t.Context(), na.ID(), Proto(net.ID, "members"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Reset() }()
	_ = st.SetDeadline(time.Now().Add(10 * time.Second))
	dec := json.NewDecoder(st)
	var head syncHead
	if err := dec.Decode(&head); err != nil {
		t.Fatal(err)
	}

	// The revoke reaches a's log, without enforce running, while the exchange is open.
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: b.String()}); err != nil {
		t.Fatal(err)
	}
	if _, err := na.log.Merge(l.Since(0)); err != nil {
		t.Fatal(err)
	}
	// b says it holds nothing, so a would send its whole log. a asks its policy before it waits
	// for these bytes too: a revoke that lands before that ends the stream before b writes.
	if err := json.NewEncoder(st).Encode(syncHead{}); cutOff(err) {
		return
	} else if err != nil {
		t.Fatal(err)
	}
	var m syncMsg
	if err := dec.Decode(&m); err == nil {
		t.Fatalf("a sent revoked b %+v in the middle of a sync", m)
	}
}

// A sync that saves the log file takes in what an admin tool appended to it (saveLog).
// If that sync wins the race with ReloadLog, ReloadLog sees no new entry; the revoke must
// still cut the peer at once, not at the next 30s tick (issue 408).
func TestMembersRevokeTakenInBySave(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeServer)
	a, b := keyFor(t, sa), keyFor(t, sb)
	admit(t, l, key, a, "bootstrap-1")
	admit(t, l, key, b, "server-b")
	net := Network{ID: "acme", CA: ca}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	onA := net
	onA.Bootstrap = []string{addr(t, na, "quic-v1")}
	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "a sees b", func() bool { return connected(na, b) })

	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: b.String()}); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	// The save a sync runs takes the revoke in before ReloadLog reads the file.
	na.saveMu.Lock()
	na.saved = 0
	na.saveMu.Unlock()
	if err := na.saveLog(); err != nil {
		t.Fatal(err)
	}
	if _, err := na.ReloadLog(); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "a cuts b off", func() bool { return !connected(na, b) })
}

// TestMemberAt: a peer revoked at T2 was live at T1 and is revoked at T3, and one admitted
// after T1 was not named then (RFC 0037, issue 287; the v1 log's answer).
func TestMemberAt(t *testing.T) {
	key, _, l := testMeshCA(t)
	base := time.Now().Truncate(time.Second).Add(time.Hour)
	at := func(s int) time.Time { return base.Add(time.Duration(s) * time.Second) }
	a, b := randomID(t), randomID(t)
	for _, e := range []Entry{
		{Action: ActAdmit, Peer: a.String(), Name: "a", Time: at(10)},
		{Action: ActRevoke, Peer: a.String(), Time: at(20)},
		{Action: ActAdmit, Peer: b.String(), Name: "b", Time: at(30)},
	} {
		if _, err := l.Add(key, e); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name        string
		id          peer.ID
		when        int
		named, live bool
	}{
		{"before the admit", a, 5, false, false},
		{"live, revoked later", a, 15, true, true},
		{"after the revoke", a, 25, true, false},
		{"another peer, before its admit", b, 25, false, false},
		{"another peer, after", b, 35, true, true},
	} {
		m, named := l.MemberAt(c.id, at(c.when))
		if named != c.named || (named && m.Live(at(c.when)) != c.live) {
			t.Errorf("%s: named=%v live=%v, want %v %v", c.name, named, m.Live(at(c.when)), c.named, c.live)
		}
	}
	if m, _ := l.Member(a); !m.Revoked {
		t.Error("the replay changed the live view")
	}
}

// An invite admits one peer: a second peer under the same invite id is refused, by the log
// that signed the first and by a second log that merged it (another admin, or a restart
// that reads the file again). The same peer may be admitted again under it (a rename).
func TestLogSpendsAnInvite(t *testing.T) {
	key, _, l := testMeshCA(t)
	a, b := randomID(t), randomID(t)
	_, err := l.Add(key, Entry{Action: ActAdmit, Peer: a.String(), Invite: "inv1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: b.String(), Invite: "inv1"}); !errors.Is(err, ErrInviteSpent) {
		t.Errorf("a second peer under a spent invite: %v", err)
	}
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: a.String(), Invite: "inv1", Name: "renamed"}); err != nil {
		t.Errorf("the same peer under its invite: %v", err)
	}
	if _, err := l.Add(key, Entry{Action: ActAdmit, Peer: b.String(), Invite: "inv2"}); err != nil {
		t.Errorf("a fresh invite: %v", err)
	}

	// Another admin holds the log with the spent entry, forged or not: the same refusal.
	path := filepath.Join(t.TempDir(), "acme.members")
	if err := l.Save(path); err != nil {
		t.Fatal(err)
	}
	pub, _ := ParseCA(l.CA())
	again, err := LoadLog(path, "acme", pub, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.Add(key, Entry{Action: ActAdmit, Peer: randomID(t).String(), Invite: "inv1"}); !errors.Is(err, ErrInviteSpent) {
		t.Errorf("after a reload: %v", err)
	}
}

// The psk is not the revocation boundary: a node that holds the network's psk but is revoked
// in the log is refused at the gater, so a grant that reaches a node the log has since
// revoked (a stale copy of the log) gives it nothing that the revoke does not already block.
// Revoke does not rotate the psk, so this check is what keeps the revoked node out.
func TestRevokedNodeWithPSKIsRefused(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeClient)
	a, b := keyFor(t, sa), keyFor(t, sb)
	admit(t, l, key, a, "bootstrap-1")
	admit(t, l, key, b, "revoked-b")
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: b.String()}); err != nil {
		t.Fatal(err)
	}
	writePSK(t, sa, sb)
	sa.Listen = []string{"/ip4/127.0.0.1/tcp/0"}
	net := Network{ID: "acme", CA: ca, PSKFile: "acme.psk"}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	na := start(t, sa, net)
	onB := net
	onB.Bootstrap = []string{addr(t, na, "tcp")}
	nb := start(t, sb, onB)
	if err := nb.Start(t.Context()); err == nil {
		t.Error("a revoked node with the right psk connected")
	}
	if connected(na, b) {
		t.Error("a holds a connection to revoked b")
	}
}

// adminSave plays the admin tool: it writes l over the node's log file and reloads the
// node. A sync that saves the node's own log can write the file just after the admin did
// and drop the entry, so the tool, as a real one would on seeing that its entry did not
// take, writes and reloads again until the node holds all of l.
func adminSave(t *testing.T, nd *Node, l *Log, path string) {
	t.Helper()
	testwait.Eventually(t, "the node takes the admin's entries", func() bool {
		if err := l.Save(path); err != nil {
			t.Fatal(err)
		}
		if _, err := nd.ReloadLog(); err != nil {
			t.Fatal(err)
		}
		return nd.Log().Len() == l.Len()
	})
}
