package authority

import (
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/0x19/ahto/src/p2p"
)

func openGroup(t *testing.T, dir string, log *p2p.LogV2) *Group {
	t.Helper()
	conf := raft.DefaultConfig()
	conf.LocalID = "a"
	conf.HeartbeatTimeout = 50 * time.Millisecond
	conf.ElectionTimeout = 50 * time.Millisecond
	conf.LeaderLeaseTimeout = 50 * time.Millisecond
	conf.CommitTimeout = 5 * time.Millisecond
	conf.TrailingLogs = 1
	conf.LogOutput = io.Discard
	_, trans := raft.NewInmemTransport("a")
	g, err := Open(dir, conf, trans, []raft.Server{{ID: "a", Address: trans.LocalAddr()}}, log)
	if err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); g.State() != raft.Leader; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no leader")
		}
	}
	return g
}

func TestGroupOfOneRestart(t *testing.T) {
	fr, id := frames(t)
	dir := t.TempDir()
	want := p2p.NewLogV2("acme", nil, methods)
	g := openGroup(t, dir, want)
	for i, f := range fr {
		fut := g.Apply(f, time.Second)
		if err := fut.Error(); err != nil {
			t.Fatal(err)
		}
		if r := fut.Response(); r != nil {
			t.Fatalf("apply %d: %v", i, r)
		}
		if i == 1 { // half the log goes into a snapshot, the rest stays in the log
			if err := g.Snapshot().Error(); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !want.Authorize(id, "read") {
		t.Fatal("the granted node is denied")
	}
	if err := g.Close(); err != nil {
		t.Fatal(err)
	}
	// The restart has to take both paths: restore the snapshot, then replay the log.
	snaps, _ := OpenSnapshots(openRoot(t, filepath.Join(dir, "snapshots")))
	store := openStore(t, openRoot(t, dir))
	if list, _ := snaps.List(); len(list) != 1 {
		t.Fatalf("%d snapshots, want 1", len(list))
	}
	if first, _ := store.FirstIndex(); first < 2 {
		t.Fatalf("the log was not compacted: first index %d", first)
	}
	_ = store.Close()

	got := p2p.NewLogV2("acme", nil, methods)
	g = openGroup(t, dir, got)
	defer func() { _ = g.Close() }()
	if err := g.Barrier(time.Second).Error(); err != nil {
		t.Fatal(err)
	}
	sameLog(t, got, want)
	if !got.Authorize(id, "read") {
		t.Fatal("after the restart the granted node is denied")
	}
}
