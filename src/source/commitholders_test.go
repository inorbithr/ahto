package source

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// CommitHolders names every repository with a commit, not the first two: who may read a record
// depends on each of them (atlas/rfc/0062).
func TestCommitHolders(t *testing.T) {
	t.Parallel()
	first := gittest.Init(t)
	gittest.Commit(t, first, "a.go", "package a\n", "shared")
	gittest.Git(t, first, "tag", "v1")
	shared := gittest.Git(t, first, "rev-parse", "HEAD")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	own := ""
	for range 2 {
		w := filepath.Join(t.TempDir(), "w")
		gittest.Git(t, first, "clone", "-q", ".", w)
		gittest.Commit(t, w, "b.go", "package a // "+w+"\n", "own")
		own = gittest.Git(t, w, "rev-parse", "HEAD")
		crawlInto(t, s, w, false)
	}
	crawlInto(t, s, first, false)
	srv := serveSettings(t, first, s).srv
	wants := map[string]int{
		shared: 3, shared[:12]: 3, own: 1, shared[:11]: 0, shared[:12] + "zz": 0, strings.Repeat("0", 40): 0, "main": 0,
	}
	if ids, err := srv.CommitHolders(t.Context(), []string{own}); err != nil || len(ids[own]) != 1 {
		t.Errorf("holders of one: %q, %v", ids, err)
	}
	for range 2 { // the first time one of them is kept, the second time all are
		ids, err := srv.CommitHolders(t.Context(), slices.Collect(maps.Keys(wants)))
		if err != nil {
			t.Fatal(err)
		}
		for commit, want := range wants {
			if len(ids[commit]) != want {
				t.Errorf("holders of %s: %q; want %d", commit, ids[commit], want)
			}
		}
	}
}
