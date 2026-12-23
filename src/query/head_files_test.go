package query

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// head_files lists every head as git ls-tree -r does, before and after tree_files has it,
// and reads no tree_entries once tree_files has every head: the walk's scan of that table
// spilled gigabytes on a large repository, also for LIMIT 2.
func TestHeadFilesReadsNoTreeEntries(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	crawlOnce := func(dir string) {
		t.Helper()
		in, err := crawl.ResolveInputs(s, []string{dir})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	derive := func() {
		t.Helper()
		if _, err := Derive(t.Context(), l); err != nil {
			t.Fatal(err)
		}
	}
	// check compares every repository's list with git's and says whether the plan of
	// head_files reads tree_entries.
	check := func(when string, dirs []string, walks bool) {
		t.Helper()
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = e.Close() }()
		var got, want []string
		for id := range l.Current().Repos {
			res, err := e.SQL(t.Context(), "SELECT mode || ' ' || oid || ' ' || path FROM head_files(?)", id)
			if err != nil {
				t.Fatalf("%s: %v", when, err)
			}
			for _, r := range res.Rows {
				got = append(got, r[0].(string))
			}
			// The same rows as files_at, which keeps the walk.
			if res, err = e.SQL(t.Context(), `SELECT count(*) FROM (
				(FROM head_files(`+duckdb.QuoteText(id)+`) EXCEPT ALL FROM files_at(head_tree(`+duckdb.QuoteText(id)+`))) UNION ALL
				(FROM files_at(head_tree(`+duckdb.QuoteText(id)+`)) EXCEPT ALL FROM head_files(`+duckdb.QuoteText(id)+`)))`); err != nil || res.Rows[0][0] != int64(0) {
				t.Errorf("%s: head_files and files_at differ: %v %v", when, res.Rows, err)
			}
		}
		for _, d := range dirs {
			want = append(want, gittest.LsTree(t, d, "HEAD")...)
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s: head_files\n%q\nwant\n%q", when, got, want)
		}
		var body string
		res, err := e.SQL(t.Context(), "SELECT macro_definition FROM duckdb_functions() WHERE function_name = 'head_files'")
		if err != nil || len(res.Rows) != 1 {
			t.Fatalf("%s: %v %v", when, res.Rows, err)
		}
		body, _ = res.Rows[0][0].(string)
		if got := strings.Contains(body, "files_at"); got != walks {
			t.Errorf("%s: head_files walks = %v, want %v: %s", when, got, walks, body)
		}
	}

	a, b := gittest.Init(t), gittest.Init(t)
	gittest.Commit(t, a, "a.txt", "one\n", "one")
	gittest.Commit(t, a, "d/e/c.txt", "two\n", "two")
	gittest.Commit(t, b, "b.txt", "three\n", "three")
	crawlOnce(a)
	check("crawled, not derived", []string{a}, true)
	derive()
	check("derived", []string{a}, false)
	crawlOnce(b)
	check("a second repository just crawled", []string{a, b}, true)
	derive()
	check("both derived", []string{a, b}, false)

	// A merge of a branch: a head whose tree the lake has only as entries until Derive.
	gittest.Git(t, a, "checkout", "-q", "-b", "side", "HEAD~1")
	gittest.Commit(t, a, "side.txt", "four\n", "four")
	gittest.Git(t, a, "checkout", "-q", "-")
	gittest.Git(t, a, "merge", "-q", "--no-edit", "--no-ff", "side")
	crawlOnce(a)
	check("merged, not derived", []string{a, b}, true)
	derive()
	check("merged and derived", []string{a, b}, false)

	// A head with no files at all does not bring the walk back.
	gittest.Git(t, b, "rm", "-q", "b.txt")
	gittest.Git(t, b, "commit", "-q", "-m", "nothing left")
	crawlOnce(b)
	derive()
	check("an empty head", []string{a, b}, false)
}
