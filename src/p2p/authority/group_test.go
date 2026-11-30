package authority

import (
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/raft"

	"github.com/inorbithr/ahto/src/p2p"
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

// A member of the certificate's group signs it into the log through the group, and every
// voter installs it; a certificate the log refuses comes back as the entry's refusal.
func TestGroupAddCert(t *testing.T) {
	fr, _ := frames(t)
	_, ms := cluster(t, 3, 3)
	l := leader(t, ms...)
	apply(t, l, fr...)
	notAfter := time.Now().Add(time.Hour).Unix()
	if _, err := l.g.Add(nodeKey(t, l), p2p.Draft{Kind: p2p.KindEpoch, F: [][]byte{cert(t, 1, notAfter, ms...)}}, time.Second); err != nil {
		t.Fatal(err)
	}
	converge(t, l.log, ms...)
	for _, m := range ms {
		if c := m.log.Snapshot().Cert(); c.Epoch != 1 || c.NotAfter != notAfter {
			t.Fatalf("cert %+v", c)
		}
	}
	if _, err := l.g.Add(nodeKey(t, l), p2p.Draft{Kind: p2p.KindEpoch, F: [][]byte{cert(t, 1, notAfter, ms...)}}, time.Second); !errors.Is(err, p2p.ErrBadEntry) {
		t.Fatalf("epoch 1 again: %v", err)
	}

	// The proposer bounds an entry's time by its clock, and an entry dated ahead within
	// that bound does not hold back the next one sealed at now.
	ahead := func(d time.Duration) p2p.Draft {
		return p2p.Draft{Kind: p2p.KindEpoch, Time: uint64(time.Now().Add(d).Unix()), F: [][]byte{cert(t, 2, notAfter, ms...)}}
	}
	if _, err := l.g.Add(nodeKey(t, l), ahead(p2p.WallSkew+time.Minute), time.Second); !errors.Is(err, p2p.ErrBadEntry) {
		t.Fatalf("an entry dated past the skew: %v", err)
	}
	if _, err := l.g.Add(nodeKey(t, l), ahead(time.Minute), time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := l.g.Add(nodeKey(t, l), p2p.Draft{Kind: p2p.KindEpoch, F: [][]byte{cert(t, 3, notAfter, ms...)}}, time.Second); err != nil {
		t.Fatalf("an entry sealed at now after one dated ahead: %v", err)
	}
}

// due renews at once when the guardian set changed, else at half the lifetime before the end.
func TestDue(t *testing.T) {
	now := time.Now()
	fresh := p2p.Cert{Epoch: 1, NotAfter: now.Add(p2p.EpochLifetime).Unix()}
	ending := p2p.Cert{Epoch: 1, NotAfter: now.Add(p2p.EpochLifetime / 4).Unix()}
	for _, c := range []struct {
		name  string
		cert  p2p.Cert
		stale bool
		want  bool
	}{
		{"no certificate yet", p2p.Cert{}, true, false},
		{"fresh", fresh, false, false},
		{"fresh but superseded", fresh, true, true},
		{"past half its life", ending, false, true},
	} {
		if got := due(c.cert, c.stale, now); got != c.want {
			t.Errorf("%s: due %v, want %v", c.name, got, c.want)
		}
	}
}
