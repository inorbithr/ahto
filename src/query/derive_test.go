package query

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/0x19/ahto/src/adapters/duckdb"
	"github.com/0x19/ahto/src/crawl"
	"github.com/0x19/ahto/src/git/gittest"
	"github.com/0x19/ahto/src/lake"
)

// The crawl writes tree_files for the root tree it brings, Derive flattens a head tree the
// crawl did not bring and keeps path_changes equal to changes by appending, and files_at
// answers as git ls-tree -r both from tree_files and from the walk.
func TestDerive(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Commit(t, src, "d/b.txt", "two\n", "two")
	gittest.Commit(t, src, "d/e/c.txt", "three\n", "three")
	gittest.Commit(t, src, "d/b.txt", "two again\n", "four")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	crawlOnce := func() {
		t.Helper()
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	// rows is the answer of q, one "mode oid path" string per row, sorted.
	rows := func(q string) []string {
		t.Helper()
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = e.Close() }()
		res, err := e.SQL(t.Context(), q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		var out []string
		for _, r := range res.Rows {
			out = append(out, r[0].(string))
		}
		slices.Sort(out)
		return out
	}
	lsTree := func(rev string) []string {
		t.Helper()
		out := gittest.LsTree(t, src, rev)
		slices.Sort(out)
		return out
	}
	files := func(from, tree string) []string {
		t.Helper()
		return rows("SELECT mode || ' ' || oid || ' ' || path FROM " + from + "(" + duckdb.QuoteText(tree) + ")")
	}
	derive := func(wantTree int64, rebuilt bool) {
		t.Helper()
		d, err := Derive(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		m := l.Current()
		if len(d) != 2 || d[0].Table != lake.TableTreeFiles || d[0].Rows != wantTree || d[1].Rebuilt != rebuilt ||
			(!rebuilt && wantTree == 0 && d[1].Rows != 0) ||
			!derived(m) || m.Rows(lake.TablePathChanges) != m.Rows(lake.TableChanges) {
			t.Errorf("Derive wrote %+v; path_changes %d rows, changes %d", d, m.Rows(lake.TablePathChanges), m.Rows(lake.TableChanges))
		}
	}

	crawlOnce()
	head := gittest.Git(t, src, "rev-parse", "HEAD^{tree}")
	var repo string
	for id := range l.Current().Repos {
		repo = id
	}
	if derived(l.Current()) {
		t.Error("the lake is derived before Derive ran")
	}
	if got, want := rows("SELECT mode || ' ' || oid || ' ' || path FROM tree_files WHERE tree_oid = "+duckdb.QuoteText(head)), lsTree("HEAD"); !slices.Equal(got, want) {
		t.Errorf("the crawl wrote tree_files\n%q\nwant\n%q", got, want)
	}
	derive(0, true)
	derive(0, false) // nothing left to do

	// The revert's root tree is one the lake has, so the crawl does not write it; Derive
	// flattens it with the walk and appends the new commits to path_changes.
	gittest.Git(t, src, "revert", "--no-edit", "HEAD")
	crawlOnce()
	head = gittest.Git(t, src, "rev-parse", "HEAD^{tree}")
	if got := rows("SELECT path FROM tree_files WHERE tree_oid = " + duckdb.QuoteText(head)); len(got) != 0 {
		t.Fatalf("the crawl wrote tree_files for a tree the lake had: %q", got)
	}
	derive(int64(len(lsTree("HEAD"))), false)
	if got, want := files("files_at", head), lsTree("HEAD"); !slices.Equal(got, want) {
		t.Errorf("files_at from tree_files\n%q\nwant\n%q", got, want)
	}
	if got, want := rows("SELECT mode || ' ' || oid || ' ' || path FROM head_files("+duckdb.QuoteText(repo)+")"), lsTree("HEAD"); !slices.Equal(got, want) {
		t.Errorf("head_files\n%q\nwant\n%q", got, want)
	}
	// A tree that is not in tree_files is walked.
	old := gittest.Git(t, src, "rev-parse", "HEAD~3^{tree}")
	if got, want := files("files_at", old), lsTree("HEAD~3"); !slices.Equal(got, want) {
		t.Errorf("files_at by the walk\n%q\nwant\n%q", got, want)
	}
}
