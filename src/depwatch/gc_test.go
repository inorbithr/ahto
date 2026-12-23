package depwatch

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/query"
)

// TestGCDropsShadowRows: gc also drops the deps_shadow rows of the repositories it removes, and
// with nothing removed those an earlier gc left.
func TestGCDropsShadowRows(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = t.TempDir()
	l := laketest.OpenWrite(t, s)
	gittest.RequireGit(t)
	names := []string{"kept", "gone"}
	dirs := []string{}
	for _, name := range names {
		src := filepath.Join(t.TempDir(), name)
		gittest.Git(t, "", "init", "-q", "-b", "main", src)
		gittest.Commit(t, src, name+".go", "package "+name+"\n", name)
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{}); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, src)
	}
	cat, err := crawl.LoadCatalog(l)
	if err != nil {
		t.Fatal(err)
	}
	for i := range dirs {
		r, err := cat.Find(names[i])
		if err != nil {
			t.Fatal(err)
		}
		names[i] = r.DisplayName
	}
	left := func() (repos []string) {
		t.Helper()
		if _, err := query.GC(t.Context(), l); err != nil {
			t.Fatal(err)
		}
		e, err := query.Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = e.Close() }()
		rows, err := e.DepsShadow(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			repos = append(repos, r.Repo)
		}
		slices.Sort(repos)
		return repos
	}
	shadow := []lake.DepsShadowRow{{Repo: names[0], Name: "x"}, {Repo: names[1], Name: "y"},
		{Repo: "removed-earlier", Name: "z"}} // a row of a repository no longer listed
	if err := publish(t.Context(), l, nil, shadow); err != nil {
		t.Fatal(err)
	}
	both := slices.Sorted(slices.Values(names))
	if got := left(); !slices.Equal(got, both) {
		t.Fatalf("deps_shadow after a gc with nothing removed: %v, want %v", got, both)
	}
	if _, err := crawl.Remove(t.Context(), l, names[1]); err != nil {
		t.Fatal(err)
	}
	if got := left(); !slices.Equal(got, names[:1]) {
		t.Fatalf("deps_shadow after gc: %v, want only %s", got, names[0])
	}
}
