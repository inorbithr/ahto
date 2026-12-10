package query

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	lrucache "github.com/inorbithr/ahto/src/internal/lru"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// rustRows keeps at most rustTreeEntries (tree, prefix) row sets, however many path prefixes
// are asked, and KeepFrom hands the new Repo the same caches and the same derive mutex.
func TestRustRowsCapAndKeepFrom(t *testing.T) {
	row := lake.RepositoryRow{RepoID: "r"}
	mk := func() *Repo {
		return &Repo{Row: row, Snapshot: "s", rustTree: lrucache.New[*rustSets](rustTreeEntries),
			rustFull: lrucache.New[[][2]string](4), rustMu: new(sync.Mutex)}
	}
	old := mk()
	old.rustFull.Add("tree", [][2]string{{"a/x.rs", ""}})
	for i := range 5 * rustTreeEntries {
		if _, err := old.rustRows(t.Context(), "tree", fmt.Sprintf("a/%d/", i)); err != nil {
			t.Fatal(err)
		}
	}
	if n := old.rustTree.Stats().Entries; n > rustTreeEntries {
		t.Fatalf("rustTree holds %d entries, want at most %d", n, rustTreeEntries)
	}
	nr := mk()
	nr.KeepFrom(old)
	if nr.rustMu != old.rustMu || nr.rustTree != old.rustTree || nr.rustFull != old.rustFull {
		t.Fatal("KeepFrom did not share the Rust caches and the derive mutex")
	}
}

// A root tree tree_files does not have yet (a sync shows the new head before the derive wrote its
// files) is not a tree with no .rs file: nothing is kept for it, so the next query derives it
// instead of serving a private module's items as exported for the whole snapshot.
func TestRustRowsTreeNotInTreeFilesIsNotReady(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	src := gittest.Init(t)
	gittest.Commit(t, src, "src/lib.rs", "mod hidden;\n", "lib")
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	r, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID})
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "git", "-C", src, "rev-parse", "HEAD^{tree}").Output()
	if err != nil {
		t.Fatal(err)
	}
	tree := strings.TrimSpace(string(out))
	rs, err := r.rustRows(t.Context(), tree, "")
	if err != nil || rs != nil {
		t.Fatalf("rustRows = %v, %v", rs, err)
	}
	if n := r.rustFull.Stats().Entries + r.rustTree.Stats().Entries; n != 0 {
		t.Fatalf("a tree without tree_files rows was cached (%d entries)", n)
	}
}

// A tree with no .rs file is answered from tree_files alone: parse_status (a table of every
// parsed blob of the lake, so its size is the lake's) is never read for it, and a tree with
// Rust reads it only for the blobs of its .rs files. The view is replaced by one that fails
// when read, so a read of it shows as an error (2026-12-10: the Rust head-load step cost
// 38 to 48 s on three repositories of the demo and 0.3 s on the others).
func TestRustHiddenForNoRustTreeDoesNotReadParseStatus(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	trees := map[string]string{}
	for name, file := range map[string]string{"nors": "main.go", "rs": "src/lib.rs"} {
		src := gittest.Init(t)
		gittest.Commit(t, src, file, "package p\n", "first")
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{}); err != nil {
			t.Fatal(err)
		}
		out, err := exec.CommandContext(t.Context(), "git", "-C", src, "rev-parse", "HEAD^{tree}").Output()
		if err != nil {
			t.Fatal(err)
		}
		trees[name] = strings.TrimSpace(string(out))
	}
	if _, err := Derive(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if _, err := e.db.ExecContext(t.Context(), `CREATE OR REPLACE VIEW parse_status AS SELECT error('parse_status was read') AS blob_oid`); err != nil {
		t.Fatal(err)
	}
	r := &Repo{e: e}
	var tm rustTimes
	rows, ready, err := r.rustHiddenFor(t.Context(), trees["nors"], &tm)
	if err != nil || !ready || len(rows) != 0 {
		t.Fatalf("a tree with no .rs file: rows=%v ready=%v err=%v; want no rows, ready, no error (parse_status was read?)", rows, ready, err)
	}
	if tm.derive != 0 {
		t.Errorf("a tree with no .rs file derived for %v", tm.derive)
	}
	// Control: a tree with a .rs file does read it (only the rows of its .rs blobs), so the
	// failing view is what the first half proves nothing reads.
	if _, _, err := r.rustHiddenFor(t.Context(), trees["rs"], nil); err == nil || !strings.Contains(err.Error(), "parse_status was read") {
		t.Fatalf("a tree with a .rs file did not read parse_status: err=%v", err)
	}
}
