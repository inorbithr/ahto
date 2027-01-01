package source

import (
	"path/filepath"
	"testing"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// A new state knows who uses which name from its first answer on, though the build of a whole
// index never gets its turn: after a commit on another branch, after one on the head, and after a
// state in between that nobody asked.
func TestUsesCarriedToTheNextState(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	gittest.Commit(t, w, "a.go", "package a\n\nfunc Open() {}\n", "first")
	gittest.Commit(t, w, "b.go", "package a\n\nfunc B() { Open() }\n", "second")
	gittest.Git(t, w, "tag", "v1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	f := serveSettings(t, w, s)
	callers := func() (n int, ok bool) {
		t.Helper()
		st, release, err := f.srv.acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		for _, r := range st.repos {
			c, err := r.Head(t.Context(), "commit")
			if err != nil {
				t.Fatal(err)
			}
			if want := git.OID(gittest.Git(t, w, "rev-parse", "main")); c != want {
				t.Fatalf("the state's head is %s, want %s", c, want)
			}
			oids, ok := r.HeadUses(c, query.UseCalls, "Open")
			return len(oids), ok
		}
		return 0, false
	}
	st := f.srv.peek()
	<-st.indexed
	if err := st.engine.IndexHeadUses(t.Context(), st.reposOf()); err != nil {
		t.Fatal(err)
	}
	f.srv.heavy <- struct{}{} // no whole index from here on
	defer func() { <-f.srv.heavy }()
	next := func() {
		t.Helper()
		crawlParsed(t, s, w)
		if err := f.srv.refresh(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, w, "checkout", "-q", "-b", "side")
	gittest.Commit(t, w, "side.go", "package a\n\nfunc Side() { Open() }\n", "side")
	gittest.Git(t, w, "checkout", "-q", "main")
	next()
	if n, ok := callers(); n != 1 || !ok {
		t.Fatalf("after a commit on another branch: %d callers, %v; want 1 at once", n, ok)
	}
	gittest.Commit(t, w, "c.go", "package a\n\nfunc C() { Open() }\n", "third")
	next()
	gittest.Commit(t, w, "d.go", "package a\n\nfunc D() { Open() }\n", "fourth")
	next()
	if n, ok := callers(); n != 3 || !ok {
		t.Fatalf("after two commits on the head: %d callers, %v; want 3 at once", n, ok)
	}
}
