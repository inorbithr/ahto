package cli

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/authority"
)

// genesisNet founds a network named acme with a fresh CA, guardian and admin: its log, the
// CA's public key as the config's `ca` names it, and the guardian key.
func genesisNet(t testing.TB) (log *p2p.LogV2, ca []byte, guardian ed25519.PrivateKey) {
	t.Helper()
	_, caKey, _ := ed25519.GenerateKey(rand.Reader)
	_, guardian, _ = ed25519.GenerateKey(rand.Reader)
	_, admin, _ := ed25519.GenerateKey(rand.Reader)
	log = p2p.NewLogV2("acme", nil)
	err := authority.Found(log, authority.Founding{
		CA: caKey, Guardians: guardian[ed25519.SeedSize:], K: 1, Admin: admin,
		Person: "owner", Credentials: [][]byte{mustKeyV2(t, admin)}, Time: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return log, p2p.TagEd25519(caKey[ed25519.SeedSize:]), guardian
}

func mustKeyV2(t testing.TB, k ed25519.PrivateKey) []byte {
	t.Helper()
	c, err := p2p.KeyV2(k)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

type lineCounter struct {
	mu sync.Mutex
	n  int
}

func (c *lineCounter) Write(b []byte) (int, error) {
	c.mu.Lock()
	for _, l := range strings.Split(string(b), "\n") {
		if strings.Contains(l, "genesis is not kept") {
			c.n++
		}
	}
	c.mu.Unlock()
	return len(b), nil
}

func (c *lineCounter) count() int { c.mu.Lock(); defer c.mu.Unlock(); return c.n }

// A genesis that differs from the one a member kept is refused and logged once per process,
// not again on every change the log makes after it (issue 1878, item 1).
func TestKeepGenesisLogsARefusedGenesisOnce(t *testing.T) {
	kept, _, _ := genesisNet(t)
	path := filepath.Join(t.TempDir(), "genesis")
	if err := kept.Save(path); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(path)

	var lines lineCounter
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&lines, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	other, _, _ := genesisNet(t) // another network's log: a different genesis
	raws := other.Since(0)
	if len(raws) < 3 {
		t.Fatalf("the founding log has %d entries, want more than two", len(raws))
	}
	member := p2p.NewLogV2("acme", nil)
	keepGenesis(path, "acme", member)
	if _, err := member.AppendCommitted(raws[0]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the refusal in the log", func() bool { return lines.count() >= 1 })
	for i, raw := range raws[1:] { // every one of these fires the log's change hook
		if _, err := member.AppendCommitted(raw); err != nil {
			t.Fatalf("entry %d: %v", i+1, err)
		}
	}
	time.Sleep(100 * time.Millisecond) // a late second line would land here
	if n := lines.count(); n != 1 {
		t.Fatalf("the refused genesis was logged %d times over %d changes, want once", n, len(raws))
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("the refused genesis changed the file")
	}
}

// openMemberGroup is a group of one voter on dir with log as its FSM, leading, on an in-memory
// transport (the rig of src/p2p/authority's tests).
func openMemberGroup(t *testing.T, dir string, log *p2p.LogV2) *authority.Group {
	t.Helper()
	conf := raft.DefaultConfig()
	conf.LocalID = "a"
	conf.HeartbeatTimeout = 50 * time.Millisecond
	conf.ElectionTimeout = 50 * time.Millisecond
	conf.LeaderLeaseTimeout = 50 * time.Millisecond
	conf.CommitTimeout = 5 * time.Millisecond
	conf.LogOutput = io.Discard
	_, trans := raft.NewInmemTransport("a")
	g, err := authority.Open(dir, conf, trans, []raft.Server{{ID: "a", Address: trans.LocalAddr()}}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.Close() })
	waitFor(t, "a leader", func() bool { return g.State() == raft.Leader })
	return g
}

// A member that kept the genesis restarts: founding() reads the one-entry genesis file, opens
// no guardian (the member's key is not the genesis's), and the group commits nothing new,
// because the group's log is longer than the genesis. The founder's restart, with the whole
// founding log in the file and an empty group, is the control: there the group does commit
// (issue 1878, item 2).
func TestMemberRestartKeepsGenesisAndFoundsNothing(t *testing.T) {
	p2pEnv(t)
	founded, ca, guardian := genesisNet(t)
	raws := founded.Since(0)

	dir := t.TempDir()
	ms := p2p.Settings{Dir: dir, Networks: []p2p.Network{{ID: "acme", Authority: p2p.Authority{Member: true}}}}
	ms.SetDefaults()
	n := ms.Networks[0]
	_, nk, _ := ed25519.GenerateKey(rand.Reader) // the member's node key: no guardian

	// First run: the group syncs the founder's log, and the member keeps the genesis.
	first := p2p.NewLogV2("acme", ca)
	keepGenesis(ms.GenesisPath(n), "acme", first)
	for i, raw := range raws {
		if _, err := first.AppendCommitted(raw); err != nil {
			t.Fatalf("entry %d: %v", i, err)
		}
	}
	waitFor(t, "the genesis file", func() bool { _, err := os.Stat(ms.GenesisPath(n)); return err == nil })
	kept, err := p2p.LoadLogV2(ms.GenesisPath(n), "acme", ca)
	if err != nil || kept.Len() != 1 || kept.Fingerprint() != founded.Fingerprint() {
		t.Fatalf("kept genesis: %d entries, %v", kept.Len(), err)
	}

	// Restart: a new log, filled from the group's files (replayed here by append), and the
	// same genesis file.
	again := p2p.NewLogV2("acme", ca)
	g := openMemberGroup(t, filepath.Join(dir, "raft"), again)
	for i, raw := range raws {
		if _, err := again.AppendCommitted(raw); err != nil {
			t.Fatalf("replay %d: %v", i, err)
		}
	}
	if err := g.Barrier(time.Second).Error(); err != nil { // the leader's own entries are in
		t.Fatal(err)
	}
	last := g.LastIndex()
	gd, root, err := founding(ms, n, ca, nk, g)
	if err != nil || gd != nil || root != nil {
		t.Fatalf("founding on a member: guardian %v, root %v, err %v", gd, root, err)
	}
	if _, err := os.Stat(filepath.Join(ms.AuthorityDir(n), "guardian")); !os.IsNotExist(err) {
		t.Fatalf("a member's restart made the guardian directory: %v", err)
	}
	time.Sleep(500 * time.Millisecond) // ten leader ticks of the group
	if g.LastIndex() != last || again.Len() != founded.Len() {
		t.Fatalf("the group committed on a member's restart: raft index %d -> %d, log %d entries, want %d",
			last, g.LastIndex(), again.Len(), founded.Len())
	}

	// Control, the founder: the whole founding log in the file, an empty group, the
	// founder's key as the guardian. It opens the guardian and the group commits the log.
	fdir := t.TempDir()
	fs := p2p.Settings{Dir: fdir, Networks: ms.Networks}
	fs.SetDefaults()
	if err := founded.Save(fs.GenesisPath(n)); err != nil {
		t.Fatal(err)
	}
	flog := p2p.NewLogV2("acme", ca)
	fg := openMemberGroup(t, filepath.Join(fdir, "raft"), flog)
	gd, root, err = founding(fs, n, ca, guardian, fg)
	if err != nil || gd == nil || root == nil {
		t.Fatalf("founding on the founder: guardian %v, root %v, err %v", gd, root, err)
	}
	defer func() { _ = root.Close() }()
	waitFor(t, "the founder's group to commit the founding log", func() bool { return flog.Len() == founded.Len() })
}

// The genesis-keep hook runs on every change the log makes. Once the genesis is kept it must
// cost one atomic load: this is the steady state, one signed entry added per iteration.
func BenchmarkKeepGenesisHook(b *testing.B) {
	_, caKey, _ := ed25519.GenerateKey(rand.Reader)
	_, guardian, _ := ed25519.GenerateKey(rand.Reader)
	_, admin, _ := ed25519.GenerateKey(rand.Reader)
	log := p2p.NewLogV2("acme", nil)
	path := filepath.Join(b.TempDir(), "genesis")
	keepGenesis(path, "acme", log)
	err := authority.Found(log, authority.Founding{CA: caKey, Guardians: guardian[ed25519.SeedSize:], K: 1, Admin: admin, Time: time.Now()})
	if err != nil {
		b.Fatal(err)
	}
	waitFor(b, "the genesis file", func() bool { _, err := os.Stat(path); return err == nil })
	time.Sleep(50 * time.Millisecond) // the keeping goroutine has set its flag
	i := 0
	b.ReportAllocs()
	for b.Loop() {
		i++
		d := p2p.Draft{Kind: p2p.KindPerson, F: [][]byte{[]byte("p" + strconv.Itoa(i)), []byte("person")}}
		if _, err := log.Add(admin, d); err != nil {
			b.Fatal(err)
		}
	}
}
