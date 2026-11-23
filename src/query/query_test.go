package query

import (
	"path/filepath"
	"testing"

	"github.com/0x19/ahto/src/adapters/duckdb"
	"github.com/0x19/ahto/src/crawl"
	"github.com/0x19/ahto/src/git/gittest"
	"github.com/0x19/ahto/src/lake"
)

// DuckDB reads every file the crawl wrote, and each view has the rows the manifest counts.
func TestViewsMatchManifest(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Commit(t, src, "d/b.txt", "two\n", "two")
	gittest.Git(t, src, "tag", "-a", "-m", "first", "v1", "HEAD~1")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Selection: crawl.Selection{Tags: []string{"*"}}}); err != nil {
		t.Fatal(err)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	for _, tb := range Tables(l.Current()) {
		if tb.Files == 0 {
			continue
		}
		res, err := e.SQL(t.Context(), "SELECT count(*) FROM "+duckdb.QuoteName(tb.Name))
		if err != nil {
			t.Fatalf("%s: %v", tb.Name, err)
		}
		if n, ok := res.Rows[0][0].(int64); !ok || n != tb.Rows {
			t.Errorf("%s: view has %v rows, manifest %d", tb.Name, res.Rows[0][0], tb.Rows)
		}
	}
	res, err := e.SQL(t.Context(), "SELECT name FROM tags")
	if err != nil || len(res.Rows) != 1 || res.Rows[0][0] != "v1" {
		t.Fatalf("tags: %v %+v", err, res)
	}
}

// A table with no files is an empty view with its columns; repo_commits shows the latest
// row of a commit, so a shallow crawl then a full one leaves one row per commit; the
// macros read the same trees as git.
func TestEmptyViewsLatestRowsMacros(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Commit(t, src, "d/b.txt", "two\n", "two")
	gittest.Commit(t, src, "d/c.txt", "three\n", "three")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlURL := func(o crawl.Options) {
		l, err := lake.Open(t.Context(), s, lake.Write)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		in, err := crawl.ResolveInputs(s, []string{"file://" + src})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), l, in[0], o); err != nil {
			t.Fatal(err)
		}
	}
	crawlURL(crawl.Options{Depth: 1})
	crawlURL(crawl.Options{})

	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	one := func(q string, args ...any) any {
		t.Helper()
		res, err := e.SQL(t.Context(), q, args...)
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("%s: %v %+v", q, err, res)
		}
		return res.Rows[0][0]
	}
	if n := one("SELECT count(*) FROM submodules WHERE url IS NOT NULL AND name <> ''"); n != int64(0) {
		t.Errorf("submodules has %v rows", n)
	}
	if n := one("SELECT count(*) FROM (DESCRIBE submodules)"); n != int64(5) {
		t.Errorf("the empty submodules view has %v columns, want 5", n)
	}
	if n := one("SELECT count(*) FROM repo_commits WHERE NOT shallow"); n != int64(3) {
		t.Errorf("repo_commits has %v full rows, want 3", n)
	}
	if n := one("SELECT count(*) FROM repo_commits"); n != int64(3) {
		t.Errorf("repo_commits has %v rows after a shallow and a full crawl, want 3", n)
	}
	repo := one("SELECT repo_id FROM repositories")
	if n := one("SELECT count(*) FROM commits_of(?)", repo); n != int64(3) {
		t.Errorf("commits_of has %v rows", n)
	}
	head := gittest.Git(t, src, "rev-parse", "HEAD^{tree}")
	want := gittest.Git(t, src, "ls-tree", "-r", "--format=%(path) %(objectname)", "HEAD")
	res, err := e.SQL(t.Context(), "SELECT string_agg(path || ' ' || oid, chr(10) ORDER BY path) FROM files_at(?)", head)
	if err != nil || res.Rows[0][0] != want {
		t.Fatalf("files_at = %v, %v; want %q", res.Rows, err, want)
	}
	if got := one("SELECT string_agg(path || ' ' || oid, chr(10) ORDER BY path) FROM head_files(?)", repo); got != want {
		t.Errorf("head_files = %q, want %q", got, want)
	}
}
