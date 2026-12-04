package query

import (
	"path/filepath"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// A new lake state's WarmHeads walks only the repositories whose snapshot moved: an
// unchanged one reuses what the previous engine filled, a moved ref rebuilds that
// repository, a new one is walked, and a removed one is not carried.
func TestWarmHeadsChangedRefsOnly(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	mk := func(files ...string) (string, string) {
		src := gittest.Init(t)
		for _, f := range files {
			gittest.Commit(t, src, f, f+"\n", f)
		}
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return src, res.RepoID
	}
	recrawl := func(src string) {
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	srcA, idA := mk("a1", "a2")
	_, idB := mk("b1", "b2", "b3")
	warm := func(prev *Engine, drop ...string) *Engine {
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.LockDown(t.Context()); err != nil {
			t.Fatal(err)
		}
		for _, id := range drop {
			delete(e.m.Repos, id)
		}
		e.InheritHeads(prev)
		if err := e.WarmHeads(t.Context()); err != nil {
			t.Fatal(err)
		}
		return e
	}
	rows := func(e *Engine, id string) int64 {
		r, _, err := e.Select(t.Context(), "SELECT count(*) FROM commits_of('"+id+"', 'head')", 1)
		if err != nil {
			t.Fatal(err)
		}
		return r.Rows[0][0].(int64)
	}

	e1 := warm(nil)
	defer func() { _ = e1.Close() }()
	if e1.headWalks != 2 {
		t.Fatalf("first warm walked %d repositories, want 2", e1.headWalks)
	}

	// Nothing changed: no walk, same rows.
	e2 := warm(e1)
	defer func() { _ = e2.Close() }()
	if e2.headWalks != 0 {
		t.Errorf("unchanged refs walked %d repositories, want 0", e2.headWalks)
	}
	if rows(e2, idA) != 2 || rows(e2, idB) != 3 {
		t.Errorf("reused rows = %d, %d, want 2, 3", rows(e2, idA), rows(e2, idB))
	}

	// A ref moves in A, and a repository is new: only those two are walked.
	gittest.Commit(t, srcA, "a3", "a3\n", "a3")
	recrawl(srcA)
	_, idC := mk("c1")
	e3 := warm(e2)
	defer func() { _ = e3.Close() }()
	if e3.headWalks != 2 {
		t.Errorf("moved ref and new repository walked %d, want 2", e3.headWalks)
	}
	if rows(e3, idA) != 3 || rows(e3, idB) != 3 || rows(e3, idC) != 1 {
		t.Errorf("rows = %d, %d, %d, want 3, 3, 1", rows(e3, idA), rows(e3, idB), rows(e3, idC))
	}

	// A removed repository is dropped, and is not carried into the next state.
	e4 := warm(e3, idB)
	defer func() { _ = e4.Close() }()
	if e4.headWalks != 0 {
		t.Errorf("removal walked %d repositories, want 0", e4.headWalks)
	}
	if rows(e4, idB) != 0 || rows(e4, idA) != 3 {
		t.Errorf("after removal rows = %d, %d, want 0, 3", rows(e4, idB), rows(e4, idA))
	}
	if _, ok := e4.headKept[idB]; ok {
		t.Error("removed repository still kept")
	}
	e5 := warm(e4)
	defer func() { _ = e5.Close() }()
	if e5.headWalks != 1 {
		t.Errorf("a repository back after removal walked %d, want 1", e5.headWalks)
	}
	if e5.headPrev != nil {
		t.Error("inherited rows still held after the warm-up")
	}
}

// A deleted branch and a changed default branch both change the snapshot id, so the
// next warm-up walks the repository again instead of reusing stale rows.
func TestWarmHeadsRefDeletedAndDefaultChanged(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	src := gittest.Init(t)
	gittest.Commit(t, src, "m1", "m1\n", "m1")
	gittest.Git(t, src, "checkout", "-q", "-b", "dev")
	gittest.Commit(t, src, "d1", "d1\n", "d1")
	gittest.Commit(t, src, "d2", "d2\n", "d2")
	gittest.Git(t, src, "checkout", "-q", "main")
	crawlOnce := func() string {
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
	id := crawlOnce()
	warm := func(prev *Engine) *Engine {
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.LockDown(t.Context()); err != nil {
			t.Fatal(err)
		}
		e.InheritHeads(prev)
		if err := e.WarmHeads(t.Context()); err != nil {
			t.Fatal(err)
		}
		return e
	}
	count := func(e *Engine) int64 {
		r, _, err := e.Select(t.Context(), "SELECT count(*) FROM commits_of('"+id+"', 'head')", 1)
		if err != nil {
			t.Fatal(err)
		}
		return r.Rows[0][0].(int64)
	}
	e1 := warm(nil)
	defer func() { _ = e1.Close() }()
	if e1.headWalks != 1 || count(e1) != 1 {
		t.Fatalf("first warm: walks %d rows %d, want 1, 1", e1.headWalks, count(e1))
	}

	// The default branch changes to dev: the head reaches three commits.
	gittest.Git(t, src, "symbolic-ref", "HEAD", "refs/heads/dev")
	crawlOnce()
	e2 := warm(e1)
	defer func() { _ = e2.Close() }()
	if e2.headWalks != 1 || count(e2) != 3 {
		t.Errorf("default branch change: walks %d rows %d, want 1, 3", e2.headWalks, count(e2))
	}

	// A branch is deleted (main): the ref list changes, so the repository is walked.
	gittest.Git(t, src, "branch", "-q", "-D", "main")
	crawlOnce()
	e3 := warm(e2)
	defer func() { _ = e3.Close() }()
	if e3.headWalks != 1 || count(e3) != 3 {
		t.Errorf("deleted ref: walks %d rows %d, want 1, 3", e3.headWalks, count(e3))
	}
}

// A repository whose head cannot be resolved does not stop the warm-up: WarmHeads returns
// its error, and the repositories sorted after it are filled all the same.
func TestWarmHeadsFailingRepoDoesNotStopOthers(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	crawlOne := func(src string, o crawl.Options) string {
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], o)
		if err != nil {
			t.Fatal(err)
		}
		return res.RepoID
	}
	// The bad repository's default branch has a commit the lake does not have, and the
	// lake has two crawled tips for it, so its head does not resolve.
	bad := gittest.Init(t)
	gittest.Commit(t, bad, "m1", "m1\n", "m1")
	for _, b := range []string{"dev1", "dev2"} {
		gittest.Git(t, bad, "checkout", "-q", "-b", b, "main")
		gittest.Commit(t, bad, b, b+"\n", b)
	}
	gittest.Git(t, bad, "checkout", "-q", "main")
	gittest.Commit(t, bad, "m2", "m2\n", "m2")
	idBad := crawlOne(bad, crawl.Options{Selection: crawl.Selection{Branches: []string{"dev*"}, Baseline: "none"}})
	good := gittest.Init(t)
	gittest.Commit(t, good, "a1", "a1\n", "a1")
	gittest.Commit(t, good, "a2", "a2\n", "a2")
	idGood := crawlOne(good, crawl.Options{})
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if err := e.LockDown(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Repository ids are time ordered, so the bad one, crawled first, is walked first.
	if idBad >= idGood {
		t.Fatalf("the bad repository %s does not sort before the good one %s", idBad, idGood)
	}
	if err := e.WarmHeads(t.Context()); err == nil {
		t.Fatal("WarmHeads returned no error for a repository whose head does not resolve")
	}
	if !e.headFilled[idGood] {
		t.Fatal("WarmHeads left the good repository unfilled after an earlier one failed")
	}
	if e.headPrev != nil {
		t.Error("WarmHeads kept the inherited rows after a failure")
	}
	r, _, err := e.Select(t.Context(), "SELECT count(*) FROM commits_of('"+idGood+"', 'head')", 1)
	if err != nil {
		t.Fatal(err)
	}
	if n := r.Rows[0][0].(int64); n != 2 {
		t.Errorf("head reaches %d commits, want 2", n)
	}
}
