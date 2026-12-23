package p2p

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/testwait"
)

func savedSeen(t *testing.T, s Settings, n Network) map[string]time.Time {
	t.Helper()
	b, err := os.ReadFile(s.SeenPath(n))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]time.Time
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// When a member was last seen is kept over a restart, for one that left before the node
// closed and for one still connected as it closed. A node made and closed without Start
// keeps the file.
func TestSeenKeptOverRestart(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb, sc := testSettings(t, ModeServer), testSettings(t, ModeClient), testSettings(t, ModeClient)
	a, b, c := keyFor(t, sa), keyFor(t, sb), keyFor(t, sc)
	admit(t, l, key, a, "server-a")
	admit(t, l, key, b, "laptop-b")
	admit(t, l, key, c, "laptop-c")
	n := Network{ID: "acme", CA: ca}
	for _, s := range []Settings{sa, sb, sc} {
		if err := l.Save(s.LogPath(n)); err != nil {
			t.Fatal(err)
		}
	}
	na := start(t, sa, n)
	onA := n
	onA.Bootstrap = []string{addr(t, na, "tcp")}
	nb, nc := start(t, sb, onA), start(t, sc, onA)
	for _, nd := range []*Node{nb, nc} {
		if err := nd.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	testwait.Eventually(t, "b and c are connected", func() bool { return connected(na, b) && connected(na, c) })
	if err := nb.Close(); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "b was seen", func() bool { _, ok := na.lastSeen(b); return ok })
	left, _ := na.lastSeen(b)
	closing := time.Now()
	if err := na.Close(); err != nil { // c is still connected
		t.Fatal(err)
	}

	for _, restart := range []string{"first", "second"} { // the second reads what the first kept
		nd := start(t, sa, n)
		if got, ok := nd.lastSeen(b); !ok || !got.Equal(left) {
			t.Errorf("%s restart: b was seen at %v (%v), want %v", restart, got, ok, left)
		}
		if got, ok := nd.lastSeen(c); !ok || got.Before(closing) || got.After(time.Now()) {
			t.Errorf("%s restart: c was seen at %v (%v), want the close at %v", restart, got, ok, closing)
		}
		if _, ok := nd.lastSeen(a); ok {
			t.Errorf("%s restart: the node lists itself", restart)
		}
		if err := nd.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// Only members the log names are read back: a stranger, a bad peer id and a time ahead of the
// clock are skipped and leave the file, and an unreadable file is ignored and then replaced.
func TestSeenFileContent(t *testing.T) {
	key, ca, l := testMeshCA(t)
	s := testSettings(t, ModeClient)
	self, member, ahead, stranger := keyFor(t, s), randomID(t), randomID(t), randomID(t)
	for name, id := range map[string]peer.ID{"self": self, "member": member, "ahead": ahead} {
		admit(t, l, key, id, name)
	}
	n := Network{ID: "acme", CA: ca}
	if err := l.Save(s.LogPath(n)); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(-48 * time.Hour).UTC()
	b, err := json.Marshal(map[string]time.Time{
		member.String(): at, stranger.String(): at, "not-a-peer": at, ahead.String(): time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.SeenPath(n), b, 0o600); err != nil {
		t.Fatal(err)
	}
	nd := start(t, s, n)
	if got, ok := nd.lastSeen(member); !ok || !got.Equal(at) {
		t.Errorf("the member was seen at %v (%v), want %v", got, ok, at)
	}
	for _, id := range []peer.ID{ahead, stranger} {
		if got, ok := nd.lastSeen(id); ok {
			t.Errorf("%s was read back: %v", id, got)
		}
	}
	if err := nd.Close(); err != nil {
		t.Fatal(err)
	}
	if m := savedSeen(t, s, n); len(m) != 1 || !m[member.String()].Equal(at) {
		t.Errorf("the file holds %v, want the member only", m)
	}

	if err := os.WriteFile(s.SeenPath(n), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	nd = start(t, s, n)
	if _, ok := nd.lastSeen(member); ok {
		t.Error("an unreadable file gave a time")
	}
	if err := nd.Close(); err != nil {
		t.Fatal(err)
	}
	if m := savedSeen(t, s, n); len(m) != 0 {
		t.Errorf("the unreadable file was not replaced: %v", m)
	}
}

// A member that stays connected moves the file on at full hours only, so a node that dies
// keeps a recent time and a quiet one does not write on every save.
func TestSeenWhileConnected(t *testing.T) {
	key, ca, l := testMeshCA(t)
	sa, sb := testSettings(t, ModeServer), testSettings(t, ModeClient)
	a, b := keyFor(t, sa), keyFor(t, sb)
	admit(t, l, key, a, "server-a")
	admit(t, l, key, b, "laptop-b")
	n := Network{ID: "acme", CA: ca}
	for _, s := range []Settings{sa, sb} {
		if err := l.Save(s.LogPath(n)); err != nil {
			t.Fatal(err)
		}
	}
	na := start(t, sa, n)
	na.saveSeen()
	if _, err := os.Stat(sa.SeenPath(n)); !os.IsNotExist(err) {
		t.Errorf("nobody was seen and there is a file: %v", err)
	}
	onA := n
	onA.Bootstrap = []string{addr(t, na, "tcp")}
	nb := start(t, sb, onA)
	if err := nb.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	testwait.Eventually(t, "b is connected", func() bool { return connected(na, b) })
	na.saveSeen()
	got := savedSeen(t, sa, n)[b.String()]
	if age := time.Since(got); !got.Equal(got.Truncate(seenEvery)) || age < 0 || age > seenEvery+time.Minute {
		t.Errorf("b, connected now, is saved as seen at %v", got)
	}
	if _, ok := na.lastSeen(b); ok {
		t.Error("the saved hour shows as the end of a connection")
	}
}

// A member reached only through a relay is connected too, so the file moves on for it.
func TestSeenThroughRelay(t *testing.T) {
	m := newRelayMesh(t, nil)
	testwait.Eventually(t, "nat holds a reservation on the relay", m.reserved)
	if err := m.mem.h.Connect(t.Context(), m.circuit(t)); err != nil {
		t.Fatal(err)
	}
	if c := m.mem.h.Network().Connectedness(m.nat.ID()); c != network.Limited {
		t.Fatalf("control: nat is %v to mem, want reached through a relay only", c)
	}
	m.mem.saveSeen()
	got := savedSeen(t, m.mem.s, m.mem.n)[m.nat.ID().String()]
	if age := time.Since(got); !got.Equal(got.Truncate(seenEvery)) || age < 0 || age > seenEvery+time.Minute {
		t.Errorf("nat, connected through the relay, is saved as seen at %v", got)
	}
}
