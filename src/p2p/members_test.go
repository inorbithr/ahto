package p2p

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

// testCA is a CA key in its own directory and a log that holds only its genesis.
func testCA(t *testing.T) (crypto.PrivKey, string, *Log) {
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

func admit(t *testing.T, l *Log, key crypto.PrivKey, id peer.ID, name string) Entry {
	t.Helper()
	e, err := l.Add(key, Entry{Action: ActAdmit, Peer: id.String(), Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func randomID(t *testing.T) peer.ID {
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

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The log takes only the next entry, signed by the CA, on the right chain: a forged
// signature, a wrong prev, a gap, a stranger's key and a second history are each
// refused, and a log survives a save and a load.
func TestLog(t *testing.T) {
	key, ca, l := testCA(t)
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
	if _, err := l.Append(admit(t, l3, key, c, "x")); !errors.Is(err, ErrFork) && !errors.Is(err, ErrBadEntry) {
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
	back, err := LoadLog(path, "acme", pub)
	if err != nil || back.Fingerprint() != l.Fingerprint() || back.Len() != l.Len() {
		t.Errorf("load: %v %d/%d", err, back.Len(), l.Len())
	}
	otherPub, err := ParseCA(FormatCA(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := LoadLog(path, "acme", otherPub); err == nil {
		t.Error("a log of another CA loaded")
	}
}

// A members network: a node that holds only the CA and a bootstrap pin fetches the log
// and gets in; a stranger and an expired member are refused; an entry the admin adds on
// the bootstrap node spreads A to B to C; a revoked member is cut off; an admin node
// publishes entries to the bootstrap node.
func TestMembers(t *testing.T) {
	key, ca, l := testCA(t)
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
	eventually(t, "b fetches the log", func() bool { return nb.Log().Len() == l.Len() })
	if nb.Log().Fingerprint() != l.Fingerprint() {
		t.Errorf("fingerprint %s, want %s", nb.Log().Fingerprint(), l.Fingerprint())
	}
	// B takes entries in memory as they arrive and saves the file after the sync ends,
	// so the file is awaited too, not read the moment the count matches.
	eventually(t, "b saves the log", func() bool {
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
	eventually(t, "c fetches the log", func() bool { return nc.Log().Len() == l.Len() })

	// D is no member, E's membership ran out: A refuses both.
	for _, s := range []Settings{sd, se} {
		if err := start(t, s, onA).Start(t.Context()); err == nil {
			t.Errorf("%s got in", keyFor(t, s))
		}
	}
	if connected(na, d) || connected(na, e) {
		t.Error("a kept a refused peer")
	}

	// The admin adds an entry to A's log file and reloads A: it reaches C through B.
	newcomer := randomID(t)
	admit(t, l, key, newcomer, "newcomer")
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	if n, err := na.ReloadLog(); n != 1 || err != nil {
		t.Fatalf("reload: %d %v", n, err)
	}
	eventually(t, "the entry reaches c", func() bool { return nc.Log().Len() == l.Len() })

	// Revoking B cuts it off A at once.
	if _, err := l.Add(key, Entry{Action: ActRevoke, Peer: b.String()}); err != nil {
		t.Fatal(err)
	}
	if err := l.Save(sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	if _, err := na.ReloadLog(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a cuts b off", func() bool { return !connected(na, b) })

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

// Nodes that hold the same psk connect over TCP; a node without it cannot, even when
// the peer list lets it in.
func TestPSK(t *testing.T) {
	psk := "/key/swarm/psk/1.0.0/\n/base16/\n" + hex.EncodeToString(make([]byte, 32)) + "\n"
	sa, sb, sc := testSettings(t, ModeServer), testSettings(t, ModeClient), testSettings(t, ModeClient)
	b, c := keyFor(t, sb), keyFor(t, sc)
	keyFor(t, sa)
	for _, s := range []Settings{sa, sb} {
		if err := os.WriteFile(filepath.Join(s.Dir, "acme.psk"), []byte(psk), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sa.Listen = []string{"/ip4/127.0.0.1/tcp/0"}
	na := start(t, sa, Network{ID: "acme", PSKFile: "acme.psk", Peers: []Peer{{ID: b.String()}, {ID: c.String()}}})
	boot := []string{addr(t, na, "tcp")}
	if err := start(t, sb, Network{ID: "acme", PSKFile: "acme.psk", Bootstrap: boot}).Start(t.Context()); err != nil {
		t.Errorf("same psk: %v", err)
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
	key, _, l := testCA(t)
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
