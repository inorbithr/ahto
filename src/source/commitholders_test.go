package source

import (
	"path/filepath"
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
	for commit, want := range map[string]int{
		shared: 3, shared[:12]: 3, own: 1, "0123456789abcdef0123456789abcdef01234567": 0, "main": 0,
	} {
		for range 2 { // the second answer is the kept one
			ids, err := srv.CommitHolders(t.Context(), commit)
			if err != nil || len(ids) != want {
				t.Errorf("holders of %s: %q, %v; want %d", commit, ids, err, want)
			}
		}
	}
}
