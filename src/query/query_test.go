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
