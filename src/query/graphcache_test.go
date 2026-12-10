package query

import (
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// A restart on an unchanged lake reads each commit graph back from its kept file instead of
// the lake's files; a repository whose snapshot moved rebuilds its own; a damaged, short or
// old-format file is ignored and rewritten, never an error (#1427).
func TestGraphKeptAcrossRestart(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	crawlOne := func(src string) string {
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return res.RepoID
	}
	mk := func(files ...string) (string, string) {
		src := gittest.Init(t)
		for _, f := range files {
			gittest.Commit(t, src, f, f+"\n", f)
		}
		return src, crawlOne(src)
	}
	srcA, idA := mk("a1", "a2")
	_, idB := mk("b1", "b2", "b3")

	// start is one start of the gateway: a new engine, the chain and head_reach warm-up. It
	// returns the engine, with the steps the observer heard.
	start := func() (*Engine, map[string]int) {
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		if err := e.LockDown(t.Context()); err != nil {
			t.Fatal(err)
		}
		steps := map[string]int{}
		var mu atomic.Bool
		e.SetWarmObserver(func(step, name string, took time.Duration) {
			for !mu.CompareAndSwap(false, true) {
			}
			defer mu.Store(false)
			if name == "" || took < 0 {
				t.Errorf("step %s: name %q took %v", step, name, took)
			}
			steps[step]++
		})
		e.SetWarmParallel(2)
		var repos []*Repo
		for _, id := range []string{idA, idB} {
			r, err := e.Repo(lake.RepositoryRow{RepoID: id, DisplayName: "repo-" + id[:4]})
			if err != nil {
				t.Fatal(err)
			}
			repos = append(repos, r)
		}
		if err := e.WarmChains(t.Context(), repos); err != nil {
			t.Fatal(err)
		}
		if err := e.WarmHeads(t.Context()); err != nil {
			t.Fatal(err)
		}
		return e, steps
	}
	rows := func(e *Engine, id string) int64 {
		r, _, err := e.Select(t.Context(), "SELECT count(*) FROM commits_of('"+id+"', 'head')", 1)
		if err != nil {
			t.Fatal(err)
		}
		return r.Rows[0][0].(int64)
	}

	// First start: both graphs come from the lake, once each (the chain and head_reach steps
	// share one), and are kept.
	e1, steps := start()
	if e1.graphLoads.Load() != 2 || e1.graphFiles.Load() != 0 {
		t.Fatalf("first start: %d graphs from the lake, %d from files; want 2 and 0", e1.graphLoads.Load(), e1.graphFiles.Load())
	}
	if steps["graph"] != 2 || steps["graph_save"] != 2 || steps["chain"] != 2 || steps["head_reach"] != 2 {
		t.Errorf("first start steps = %v", steps)
	}
	if rows(e1, idA) != 2 || rows(e1, idB) != 3 {
		t.Fatalf("rows = %d, %d, want 2, 3", rows(e1, idA), rows(e1, idB))
	}

	// Second start on the unchanged lake: no graph is built, the answers are the same.
	e2, steps := start()
	if e2.graphLoads.Load() != 0 || e2.graphFiles.Load() != 2 {
		t.Fatalf("second start: %d graphs from the lake, %d from files; want 0 and 2", e2.graphLoads.Load(), e2.graphFiles.Load())
	}
	if steps["graph"] != 0 || steps["graph_kept"] != 2 {
		t.Errorf("second start steps = %v", steps)
	}
	if rows(e2, idA) != 2 || rows(e2, idB) != 3 {
		t.Errorf("kept rows = %d, %d, want 2, 3", rows(e2, idA), rows(e2, idB))
	}

	// A ref moves in A: A is built again, B still comes from its file.
	gittest.Commit(t, srcA, "a3", "a3\n", "a3")
	crawlOne(srcA)
	e3, _ := start()
	if e3.graphLoads.Load() != 1 || e3.graphFiles.Load() != 1 {
		t.Fatalf("moved snapshot: %d from the lake, %d from files; want 1 and 1", e3.graphLoads.Load(), e3.graphFiles.Load())
	}
	if rows(e3, idA) != 3 || rows(e3, idB) != 3 {
		t.Errorf("rows after the move = %d, %d, want 3, 3", rows(e3, idA), rows(e3, idB))
	}

	// Files that must not be trusted: damaged, cut short, empty, another format version.
	pathB := e3.keptPath(graphKind, idB)
	good, err := os.ReadFile(pathB)
	if err != nil {
		t.Fatal(err)
	}
	withVersion := func(v uint32) []byte {
		b := append([]byte(nil), good...)
		binary.LittleEndian.PutUint32(b[4:], v)
		binary.LittleEndian.PutUint32(b[len(b)-4:], crc32.ChecksumIEEE(b[:len(b)-4]))
		return b
	}
	// patched changes the byte at off and makes the checksum right again, so only the field
	// differs: a file of another lake schema or of another snapshot.
	patched := func(off int) []byte {
		b := append([]byte(nil), good...)
		b[off] ^= 0x01
		binary.LittleEndian.PutUint32(b[len(b)-4:], crc32.ChecksumIEEE(b[:len(b)-4]))
		return b
	}
	repoLen := int(binary.LittleEndian.Uint32(good[12:]))
	snapAt := 16 + repoLen + 4 // the first byte of the snapshot id
	flipped := append([]byte(nil), good...)
	flipped[len(flipped)/2] ^= 0xff
	for name, bad := range map[string][]byte{
		"flipped byte":   flipped,
		"truncated":      good[:len(good)/2],
		"empty":          {},
		"old version":    withVersion(graphFileVersion - 1),
		"newer version":  withVersion(graphFileVersion + 1),
		"not a graph":    []byte("hello, this is not a graph file"),
		"other schema":   patched(8),
		"other snapshot": patched(snapAt),
		"other repo":     patched(16),
	} {
		if err := os.WriteFile(pathB, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		e, _ := start()
		if e.graphLoads.Load() != 1 || e.graphFiles.Load() != 1 {
			t.Errorf("%s: %d from the lake, %d from files; want B rebuilt (1) and A kept (1)", name, e.graphLoads.Load(), e.graphFiles.Load())
		}
		if rows(e, idB) != 3 {
			t.Errorf("%s: rows = %d, want 3", name, rows(e, idB))
		}
		// The rebuild wrote the file again.
		if b, err := os.ReadFile(pathB); err != nil || len(b) != len(good) {
			t.Errorf("%s: file not rewritten (%d bytes, err %v)", name, len(b), err)
		}
	}
}

// Reading graphs from the lake is one at a time however many repositories warm at once, and a
// temporary file an earlier crash left is removed at the first graph.
func TestGraphColdPathOneAtATime(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	var ids []string
	for _, f := range []string{"a", "b", "c"} {
		src := gittest.Init(t)
		gittest.Commit(t, src, f, f+"\n", f)
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.RepoID)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Close() })
	if err := e.LockDown(t.Context()); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(e.dir, "warm", "graph-crash.tmp")
	if err := os.MkdirAll(filepath.Dir(stale), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stale, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(stale, old, old); err != nil {
		t.Fatal(err)
	}
	e.SetWarmParallel(3)
	var repos []*Repo
	for _, id := range ids {
		r, err := e.Repo(lake.RepositoryRow{RepoID: id, DisplayName: id[:4]})
		if err != nil {
			t.Fatal(err)
		}
		repos = append(repos, r)
	}
	e.graphBuild.Lock() // a graph is being read from the lake
	done := make(chan error)
	go func() { done <- e.WarmChains(t.Context(), repos) }()
	time.Sleep(300 * time.Millisecond)
	if n := e.graphLoads.Load(); n != 0 {
		t.Errorf("%d graphs read from the lake while one read was in progress, want 0", n)
	}
	e.graphBuild.Unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := e.graphLoads.Load(); n != 3 {
		t.Errorf("graphs read from the lake = %d, want 3", n)
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Errorf("the crash's temporary file is still there (err %v)", err)
	}
}

// PruneKept removes the kept files of repositories the manifest no longer holds, and nothing
// else: a present repository's files, a symbolic link, a folder and foreign names stay (#1430).
func TestPruneKeptRemovesOnlyRemovedRepositories(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	var ids []string
	for _, f := range []string{"a", "b", "c"} {
		src := gittest.Init(t)
		gittest.Commit(t, src, f, f+"\n", f)
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, res.RepoID)
	}
	open := func() *Engine {
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		return e
	}
	// Both kinds of kept file for every repository, as a start writes them.
	e := open()
	warm := filepath.Join(e.dir, "warm")
	if err := os.MkdirAll(warm, 0o750); err != nil {
		t.Fatal(err)
	}
	touch := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range ids {
		for _, k := range keptKinds {
			touch(e.keptPath(k, id))
		}
	}
	// Remove b from the lake; a new engine sees the manifest without it.
	if _, err := crawl.Remove(t.Context(), l, ids[1]); err != nil {
		t.Fatal(err)
	}
	e = open()
	outside := filepath.Join(t.TempDir(), "outside.bin")
	touch(outside)
	link := filepath.Join(warm, "graph-0123456789abcdef.bin")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	stranger := filepath.Join(warm, "rust-fedcba9876543210.bin") // a hash no repository has
	touch(stranger)
	notes := filepath.Join(warm, "notes.txt")
	touch(notes)
	odd := filepath.Join(warm, "graph-short.bin")
	touch(odd)
	dirName := filepath.Join(warm, "rust-aaaaaaaaaaaaaaaa.bin")
	if err := os.Mkdir(dirName, 0o750); err != nil {
		t.Fatal(err)
	}

	// c is passed as still served, though the manifest says it too is present: both stay. Only
	// b's two files and the stranger's go.
	if n := e.PruneKept([]string{ids[2]}); n != 3 {
		t.Errorf("PruneKept removed %d files, want 3", n)
	}
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	for _, k := range keptKinds {
		for i, id := range ids {
			if got, want := exists(e.keptPath(k, id)), i != 1; got != want {
				t.Errorf("%s file of repository %d exists = %v, want %v", k.prefix, i, got, want)
			}
		}
	}
	for name, p := range map[string]string{"link": link, "link target": outside, "notes": notes, "short name": odd, "folder": dirName} {
		if !exists(p) {
			t.Errorf("%s was removed", name)
		}
	}
	if exists(stranger) {
		t.Error("the file of a hash no repository has stays")
	}
	if n := e.PruneKept(nil); n != 0 {
		t.Errorf("a second prune removed %d files, want 0", n)
	}
}
