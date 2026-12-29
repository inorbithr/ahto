package query_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
)

// A commit near the new head but far from the head before is asked about while the new head's index is
// not there yet. Once that index is there, the commit gets its own, as it is a file away from it.
func TestNearAskedBeforeTheHeadsIndex(t *testing.T) {
	w := laketest.TempLake(t)
	settings := w.Settings()
	src := gittest.Init(t)
	var row lake.RepositoryRow
	sync := func() {
		t.Helper()
		in, err := crawl.ResolveInputs(w.Settings(), []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{Selection: crawl.Selection{AllBranches: true}})
		if err != nil {
			t.Fatal(err)
		}
		row = lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository}
		if _, err := query.Derive(t.Context(), w); err != nil {
			t.Fatal(err)
		}
		if _, err := parse.Run(t.Context(), w, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
			t.Fatal(err)
		}
	}
	open := func() (*query.Engine, *query.Repo) {
		t.Helper()
		e, err := query.Open(t.Context(), w)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		r, err := e.Repo(row)
		if err != nil {
			t.Fatal(err)
		}
		return e, r
	}
	gittest.Commit(t, src, "a.go", "package a\n\nfunc A() { Shared() }\n", "one")
	sync()
	w = laketest.ReopenRead(t, w)
	e, old := open()
	if _, err := old.Head(t.Context(), "commit"); err != nil {
		t.Fatal(err)
	}
	if err := e.IndexHeads(t.Context(), []*query.Repo{old}); err != nil {
		t.Fatal(err)
	}
	if err := e.IndexHeadUses(t.Context(), []*query.Repo{old}); err != nil {
		t.Fatal(err)
	}

	w = laketest.OpenWrite(t, settings)
	for i := range 4200 { // more than quickUsesBlobs, as a merge or a new vendor folder brings
		if err := os.WriteFile(filepath.Join(src, fmt.Sprintf("m%d.go", i)), fmt.Appendf(nil, "package a\n\nfunc M%d() {}\n", i), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, src, "add", "-A")
	gittest.Git(t, src, "commit", "-q", "-m", "many")
	gittest.Git(t, src, "checkout", "-q", "-b", "work")
	gittest.Commit(t, src, "w.go", "package a\n\nfunc W() { Shared() }\n", "work")
	x := git.OID(strings.TrimSpace(gittest.Git(t, src, "rev-parse", "HEAD")))
	gittest.Git(t, src, "checkout", "-q", "-")
	sync()
	w = laketest.ReopenRead(t, w)

	for _, early := range []bool{false, true} {
		e, r := open()
		r.KeepUses(old, false)
		if _, err := r.Head(t.Context(), "commit"); err != nil {
			t.Fatal(err)
		}
		if early { // an agent on the branch asks before the head's index is there
			if err := r.IndexNear(t.Context(), x); err != nil {
				t.Fatal(err)
			}
		}
		if err := e.IndexHeads(t.Context(), []*query.Repo{r}); err != nil {
			t.Fatal(err)
		}
		if err := e.IndexHeadUses(t.Context(), []*query.Repo{r}); err != nil {
			t.Fatal(err)
		}
		if err := r.IndexNear(t.Context(), x); err != nil {
			t.Fatal(err)
		}
		if oids, ok := r.HeadUses(x, query.UseCalls, "Shared"); !ok || len(oids) != 2 {
			t.Errorf("asked before the head's index (%v): the commit has an index %v with %d files, want 2", early, ok, len(oids))
		}
	}
}
