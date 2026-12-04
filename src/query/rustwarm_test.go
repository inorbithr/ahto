package query_test

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
)

// WarmRust carries on after a repository whose derive fails: the repository first in the list
// fails (its engine is closed), the one after it is still warm, and the error comes back.
func TestWarmRustContinuesAfterAFailingRepository(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	w, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	src := gittest.Init(t)
	gittest.Commit(t, src, "src/lib.rs", "mod hidden;\npub mod api;\n", "lib")
	gittest.Commit(t, src, "src/hidden.rs", "pub fn leak() {}\n", "hidden")
	gittest.Commit(t, src, "src/api.rs", "pub fn open() {}\n", "api")
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := query.Derive(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if _, err := parse.Run(t.Context(), w, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	dead, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	bad, err := dead.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: "a-bad"})
	if err != nil {
		t.Fatal(err)
	}
	_ = dead.Close()
	good, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: "b-good"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.CommandContext(t.Context(), "git", "-C", src, "rev-parse", "HEAD^{tree}").Output()
	if err != nil {
		t.Fatal(err)
	}
	tree := strings.TrimSpace(string(out))
	query.StoreHeadFilesForTest(bad, tree)
	query.StoreHeadFilesForTest(good, tree)
	err = e.WarmRust(t.Context(), []*query.Repo{bad, good})
	if err == nil || !strings.Contains(err.Error(), "a-bad") {
		t.Fatalf("WarmRust error = %v; want the failing repository's", err)
	}
	if !query.RustWarmForTest(good, tree) {
		t.Fatal("the repository after the failing one was not warmed")
	}
}
