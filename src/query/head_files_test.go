package query

import (
	"fmt"
	"maps"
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

// head_files lists every head as git ls-tree -r does, before and after tree_files has it.
// Its plan never reads tree_entries, whose scan spilled gigabytes on a large repository also
// for LIMIT 2, and only the heads tree_files does not have are walked: a statement about a
// ready repository walks nothing while another one waits for its list.
func TestHeadFilesWalksOnlyMissingHeads(t *testing.T) {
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
	// check compares every repository's list with git's. waiting is the repository whose head
	// tree_files does not have yet, "" for none.
	check := func(when, waiting string, dirs ...string) {
		t.Helper()
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = e.Close() }()
		text := func(q string) []string {
			t.Helper()
			res, err := e.SQL(t.Context(), q)
			if err != nil {
				t.Fatalf("%s: %s: %v", when, q, err)
			}
			var out []string
			for _, r := range res.Rows {
				out = append(out, fmt.Sprint(r[len(r)-1]))
			}
			slices.Sort(out)
			return out
		}
		walked := func() bool { return text("SELECT count(*) FROM head_walk")[0] != "0" }
		tree := map[string]string{} // git's root tree of a repository, and its list
		var all []string
		for _, d := range dirs {
			ls := gittest.LsTree(t, d, "HEAD")
			slices.Sort(ls)
			tree[gittest.Git(t, d, "rev-parse", "HEAD^{tree}")] = strings.Join(ls, "\n")
			all = append(all, ls...)
		}
		slices.Sort(all)
		const cols = "SELECT mode || ' ' || oid || ' ' || path FROM "
		var last string // the waiting repository's id, asked last
		ids := slices.Sorted(maps.Keys(l.Current().Repos))
		one := func(id string) {
			t.Helper()
			call := "head_files(" + duckdb.QuoteText(id) + ")"
			if plan := strings.Join(text("EXPLAIN SELECT * FROM "+call+" LIMIT 2"), "\n"); strings.Contains(plan, "tree_entries") || strings.Contains(plan, "CTE") {
				t.Errorf("%s: the plan of head_files walks:\n%s", when, plan)
			}
			root := text("SELECT head_tree(" + duckdb.QuoteText(id) + ")")[0]
			if got := strings.Join(text(cols+call), "\n"); got != tree[root] {
				t.Errorf("%s: head_files\n%q\nwant\n%q", when, got, tree[root])
			}
		}
		for _, id := range ids {
			if waiting != "" && text("SELECT head_tree(" + duckdb.QuoteText(id) + ")")[0] == gittest.Git(t, waiting, "rev-parse", "HEAD^{tree}") {
				last = id
				continue
			}
			one(id)
		}
		if walked() {
			t.Errorf("%s: a statement about a ready repository walked a tree", when)
		}
		if last != "" {
			one(last)
			one(last) // a second statement adds no second copy of the rows
		}
		if walked() != (waiting != "") {
			t.Errorf("%s: walked = %v, want %v", when, walked(), waiting != "")
		}
		// An argument that is no literal asks for every repository, here in one statement.
		if got := text("SELECT f.mode || ' ' || f.oid || ' ' || f.path FROM (SELECT DISTINCT repo_id FROM repositories) r, head_files(r.repo_id) f"); !slices.Equal(got, all) {
			t.Errorf("%s: head_files of every repository\n%q\nwant\n%q", when, got, all)
		}
	}

	a, b := gittest.Init(t), gittest.Init(t)
	gittest.Commit(t, a, "a.txt", "one\n", "one")
	gittest.Commit(t, a, "d/e/c.txt", "two\n", "two")
	gittest.Commit(t, b, "b.txt", "three\n", "three")
	crawlOnce(a)
	check("crawled, not derived", a, a)
	derive()
	check("derived", "", a)
	crawlOnce(b)
	check("a second repository just crawled", b, a, b)
	derive()
	check("both derived", "", a, b)

	// A merge of a branch: a head whose tree the lake has only as entries until Derive.
	gittest.Git(t, a, "checkout", "-q", "-b", "side", "HEAD~1")
	gittest.Commit(t, a, "side.txt", "four\n", "four")
	gittest.Git(t, a, "checkout", "-q", "-")
	gittest.Git(t, a, "merge", "-q", "--no-edit", "--no-ff", "side")
	crawlOnce(a)
	check("merged, not derived", a, a, b)
	derive()
	check("merged and derived", "", a, b)

	// A head with no files at all does not bring the walk back.
	gittest.Git(t, b, "rm", "-q", "b.txt")
	gittest.Git(t, b, "commit", "-q", "-m", "nothing left")
	crawlOnce(b)
	derive()
	check("an empty head", "", a, b)
}
