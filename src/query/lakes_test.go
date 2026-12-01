package query

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// twoLakes crawls repository a into the first lake, b into the second, and shared into
// both. It returns the lakes, opened for reading, and the three sources.
func twoLakes(t *testing.T) (ls []*lake.Lake, a, b, shared string) {
	t.Helper()
	a, b, shared = gittest.Init(t), gittest.Init(t), gittest.Init(t)
	gittest.Commit(t, a, "same.txt", "the same file\n", "a one")
	gittest.Commit(t, a, "a.go", "package a\n\nfunc A() {}\n", "a two")
	gittest.Commit(t, b, "same.txt", "the same file\n", "b one")
	gittest.Commit(t, shared, "s.txt", "shared\n", "s one")
	gittest.Commit(t, shared, "s2.txt", "shared two\n", "s two")
	root := t.TempDir()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(root, "one")
	s.Locations = []lake.Location{{Dir: filepath.Join(root, "two"), Orgs: []string{"example.com/two"}}}
	crawlInto(t, s, s.Dir, a, shared)
	crawlInto(t, s, s.Locations[0].Dir, b, shared)
	ls, err := lake.OpenAll(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, l := range ls {
			_ = l.Close()
		}
	})
	if len(ls) != 2 {
		t.Fatalf("OpenAll opened %d lakes, want 2", len(ls))
	}
	return ls, a, b, shared
}

// crawlInto crawls srcs into the lake at dir.
func crawlInto(t *testing.T, s lake.Settings, dir string, srcs ...string) {
	t.Helper()
	s.Dir, s.Locations = dir, nil
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, srcs)
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range in {
		if _, err := crawl.Crawl(t.Context(), l, i, crawl.Options{}); err != nil {
			t.Fatal(err)
		}
	}
}

func count(t *testing.T, e *Engine, sql string) int64 {
	t.Helper()
	res, err := e.SQL(t.Context(), sql)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	n, _ := res.Rows[0][0].(int64)
	return n
}

// One engine over two lakes answers as one lake would: a join across repositories of
// different lakes; a repository both lakes crawled shows once, with its commits and blobs
// once; the latest tables keep one row a key; the macros and syntax_tree read; each
// repository's mirror is in the lake that owns it; Tables sums the lakes.
func TestOpenLakesJoinsAcrossLakes(t *testing.T) {
	ls, a, b, shared := twoLakes(t)
	e, err := OpenLakes(t.Context(), ls)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	c, err := crawl.LoadCatalog(ls...)
	if err != nil {
		t.Fatal(err)
	}
	id := func(src string) string {
		t.Helper()
		r, err := c.Find(src)
		if err != nil {
			t.Fatalf("catalog: %v", err)
		}
		return r.RepoID
	}
	idA, idB, idS := id(a), id(b), id(shared)
	if c.Lake(idA) != 0 || c.Lake(idB) != 1 || c.Lake(idS) != 0 {
		t.Errorf("catalog lakes a=%d b=%d shared=%d, want 0 1 0", c.Lake(idA), c.Lake(idB), c.Lake(idS))
	}

	if n := count(t, e, "SELECT count(*) FROM repositories"); n != 3 {
		t.Errorf("repositories = %d, want 3", n)
	}
	// The same file in a (first lake) and b (second lake): one blob, two repositories.
	join := `SELECT count(DISTINCT rc.repo_id) FROM repo_commits rc
		JOIN commits c USING (commit_oid)
		JOIN tree_entries te ON te.tree_oid = c.tree_oid
		WHERE te.name = 'same.txt'`
	if n := count(t, e, join); n != 2 {
		t.Errorf("repositories with same.txt = %d, want 2", n)
	}
	for _, q := range []string{
		"SELECT count(*) - count(DISTINCT commit_oid) FROM commits",
		"SELECT count(*) - count(DISTINCT blob_oid) FROM blobs",
		"SELECT count(*) - count(DISTINCT (repo_id, commit_oid)) FROM repo_commits",
	} {
		if n := count(t, e, q); n != 0 {
			t.Errorf("%s = %d duplicate rows, want 0", q, n)
		}
	}
	if n := count(t, e, "SELECT count(*) FROM repo_commits WHERE repo_id = '"+idS+"'"); n != 2 {
		t.Errorf("shared repository has %d commits, want 2", n)
	}
	if n := count(t, e, "SELECT count(*) FROM commits"); n != 5 {
		t.Errorf("commits = %d, want 5 (a 2, b 1, shared 2)", n)
	}
	if _, err := e.SQL(t.Context(), "SELECT count(*) FROM syntax_tree"); err != nil {
		t.Errorf("syntax_tree: %v", err)
	}
	if dir, err := e.MirrorDir(idB); err != nil || !strings.HasPrefix(dir, ls[1].Dir()) {
		t.Errorf("MirrorDir(b) = %q, %v; want under %s", dir, err, ls[1].Dir())
	}
	if dir, err := e.MirrorDir(idA); err != nil || !strings.HasPrefix(dir, ls[0].Dir()) {
		t.Errorf("MirrorDir(a) = %q, %v; want under %s", dir, err, ls[0].Dir())
	}

	one, two := Tables(ls[0].Current()), Tables(ls[1].Current())
	for i, tb := range Tables(ls[0].Current(), ls[1].Current()) {
		if tb.Name != one[i].Name || tb.Rows != one[i].Rows+two[i].Rows || tb.Files != one[i].Files+two[i].Files {
			t.Errorf("Tables[%s] = %+v, want the sum of %+v and %+v", tb.Name, tb, one[i], two[i])
		}
	}
}

// A repository removed in the first lake and live in the second is read from the second;
// removed in both, it is hidden.
func TestOpenLakesRemovedInOneLake(t *testing.T) {
	ls, _, _, shared := twoLakes(t)
	remove := func(i int) {
		t.Helper()
		s := ls[i].Settings()
		l, err := lake.Open(t.Context(), s, lake.Write)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		if _, err := crawl.Remove(t.Context(), l, shared); err != nil {
			t.Fatal(err)
		}
	}
	reopen := func() ([]*lake.Lake, *Engine) {
		t.Helper()
		var s lake.Settings
		s.SetDefaults()
		s.Dir, s.Locations = ls[0].Dir(), []lake.Location{{Dir: ls[1].Dir(), Orgs: []string{"example.com/two"}}}
		fresh, err := lake.OpenAll(t.Context(), s)
		if err != nil {
			t.Fatal(err)
		}
		e, err := OpenLakes(t.Context(), fresh)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = e.Close()
			for _, l := range fresh {
				_ = l.Close()
			}
		})
		return fresh, e
	}
	for _, l := range ls {
		_ = l.Close()
	}

	remove(0)
	fresh, e := reopen()
	c, err := crawl.LoadCatalog(fresh...)
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Find(shared)
	if err != nil {
		t.Fatal(err)
	}
	if c.Lake(r.RepoID) != 1 || r.RemovedRun != nil {
		t.Errorf("catalog: shared in lake %d, removed %v; want lake 1, live", c.Lake(r.RepoID), r.RemovedRun)
	}
	if n := count(t, e, "SELECT count(*) FROM repositories WHERE repo_id = '"+r.RepoID+"'"); n != 1 {
		t.Errorf("shared repository rows = %d, want 1 (from the second lake)", n)
	}
	if n := count(t, e, "SELECT count(*) FROM repo_commits WHERE repo_id = '"+r.RepoID+"'"); n != 2 {
		t.Errorf("shared repository commits = %d, want 2", n)
	}
	if dir, err := e.MirrorDir(r.RepoID); err != nil || !strings.HasPrefix(dir, fresh[1].Dir()) {
		t.Errorf("MirrorDir(shared) = %q, %v; want under %s", dir, err, fresh[1].Dir())
	}

	remove(1)
	_, e = reopen()
	if n := count(t, e, "SELECT count(*) FROM repo_commits WHERE repo_id = '"+r.RepoID+"'"); n != 0 {
		t.Errorf("removed in both lakes, shared repository still has %d commits", n)
	}
	if n := count(t, e, "SELECT count(*) FROM repositories"); n != 2 {
		t.Errorf("repositories = %d, want 2", n)
	}
}

// OpenAll opens lake.dir then each location once, and skips a location with no lake yet.
func TestOpenAllSkipsMissingAndRepeats(t *testing.T) {
	root := t.TempDir()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(root, "one")
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "a\n", "a")
	crawlInto(t, s, s.Dir, src)
	org := []string{"example.com/x"}
	s.Locations = []lake.Location{{Dir: filepath.Join(root, "none"), Orgs: org}, {Dir: s.Dir, Orgs: []string{"example.com/z"}}, {Dir: filepath.Join(root, ".", "one"), Orgs: []string{"example.com/y"}}}
	ls, err := lake.OpenAll(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, l := range ls {
			_ = l.Close()
		}
	}()
	if len(ls) != 1 {
		t.Fatalf("OpenAll opened %d lakes, want 1", len(ls))
	}
}
