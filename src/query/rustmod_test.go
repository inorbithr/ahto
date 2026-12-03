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
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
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
