package query

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// Derive flattens the head tree into tree_files once (the crawl does not write it) and keeps
// path_changes equal to changes by appending, and files_at answers as git ls-tree -r both
// from tree_files and from the walk.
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
			!ReadModelsCurrent(m) || m.Rows(lake.TablePathChanges) != m.Rows(lake.TableChanges) {
			t.Errorf("Derive wrote %+v; path_changes %d rows, changes %d", d, m.Rows(lake.TablePathChanges), m.Rows(lake.TableChanges))
		}
	}

	crawlOnce()
	head := gittest.Git(t, src, "rev-parse", "HEAD^{tree}")
	var repo string
	for id := range l.Current().Repos {
		repo = id
	}
	if ReadModelsCurrent(l.Current()) {
		t.Error("the lake is derived before Derive ran")
	}
	if got := rows("SELECT path FROM tree_files"); len(got) != 0 {
		t.Errorf("the crawl wrote tree_files: %q", got)
	}
	derive(int64(len(lsTree("HEAD"))), true)
	if got, want := rows("SELECT mode || ' ' || oid || ' ' || path FROM tree_files WHERE tree_oid = "+duckdb.QuoteText(head)), lsTree("HEAD"); !slices.Equal(got, want) {
		t.Errorf("Derive wrote tree_files\n%q\nwant\n%q", got, want)
	}
	derive(0, false) // nothing left to do

	// The revert's root tree is one the lake has as a tree but not in tree_files; Derive
	// flattens it and appends the new commits to path_changes.
	gittest.Git(t, src, "revert", "--no-edit", "HEAD")
	crawlOnce()
	head = gittest.Git(t, src, "rev-parse", "HEAD^{tree}")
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

	// path_changes loses a row of a commit it still has: appending adds nothing, the rows
	// do not add up, and Derive writes the table anew.
	gittest.Git(t, src, "mv", "a.txt", "z.txt")
	gittest.Commit(t, src, "y.txt", "five\n", "five")
	crawlOnce()
	derive(int64(len(lsTree("HEAD"))), false)
	mt, err := begin(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mt.rewrite(t.Context(), lake.TablePathChanges, "t.path <> 'z.txt'", 0); err != nil {
		t.Fatal(err)
	}
	if err := mt.finish(t.Context(), lake.ManifestChange{Replace: []string{lake.TablePathChanges}}, nil); err != nil {
		t.Fatal(err)
	}
	if m := l.Current(); m.Rows(lake.TablePathChanges) >= m.Rows(lake.TableChanges) {
		t.Fatalf("path_changes %d rows, changes %d", m.Rows(lake.TablePathChanges), m.Rows(lake.TableChanges))
	}
	derive(0, true)
}

// Derive flattens the root tree of every ref tip a crawl selected, once per root tree, and
// FindFiles at a crawled branch that is not the default reads tree_files, not the walk.
func TestTreeFilesAtTips(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Commit(t, src, "d/b.txt", "two\n", "two")
	gittest.Git(t, src, "branch", "same") // the same root tree as the default branch
	gittest.Git(t, src, "switch", "-c", "side")
	gittest.Commit(t, src, "d/e/c.txt", "three\n", "three")
	gittest.Commit(t, src, "x y.txt", "four\n", "four")
	gittest.Git(t, src, "tag", "-a", "-m", "v1", "v1", "HEAD~1")
	gittest.Commit(t, src, "d/e/f/g.txt", "five\n", "five") // side~1 is now no tip
	gittest.Git(t, src, "switch", "-")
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
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Selection: crawl.Selection{AllBranches: true, Tags: []string{"v1"}}})
	if err != nil {
		t.Fatal(err)
	}
	d, err := Derive(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	// Three root trees: the default branch's (also same's), side's and the tag's.
	want := int64(len(gittest.LsTree(t, src, "HEAD")) + len(gittest.LsTree(t, src, "side")) + len(gittest.LsTree(t, src, "v1^{commit}")))
	if d[0].Rows != want {
		t.Errorf("Derive wrote %d tree_files rows, want %d", d[0].Rows, want)
	}
	if d, err := Derive(t.Context(), l); err != nil || d[0].Rows != 0 {
		t.Errorf("a second Derive wrote %+v, %v", d, err)
	}

	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	r, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository})
	if err != nil {
		t.Fatal(err)
	}
	for _, rev := range []string{"side", "v1"} {
		tip, ok, err := r.Ref(t.Context(), rev, true)
		if err != nil || !ok {
			t.Fatalf("ref %s: %v %v", rev, ok, err)
		}
		n, err := r.FindQuery(t.Context(), tip, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(n.SQL, "FROM tree_files WHERE") || strings.Contains(n.SQL, "files_at") {
			t.Errorf("FindQuery at %s does not read tree_files alone:\n%s", rev, n.SQL)
		}
		got, total, err := r.FindFiles(t.Context(), tip, "", "", 100)
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, m := range got {
			paths = append(paths, m.Mode+" "+m.OID+" "+*m.Path)
		}
		slices.Sort(paths)
		ls := gittest.LsTree(t, src, rev+"^{commit}")
		slices.Sort(ls)
		if !slices.Equal(paths, ls) || total != int64(len(ls)) {
			t.Errorf("FindFiles at %s\n%q (%d)\nwant\n%q", rev, paths, total, ls)
		}
	}

	// A commit whose root tree is not in tree_files is listed by git ls-tree from the
	// mirror, and without a mirror by the level walk in Go; never by files_at's recursive
	// CTE (which ran out of memory on old linux trees, 2026-11-25).
	old := git.OID(gittest.Git(t, src, "rev-parse", "side~1"))
	ls := gittest.LsTree(t, src, "side~1")
	slices.Sort(ls)
	check := func(r *Repo, want, not string) {
		t.Helper()
		n, err := r.FindQuery(t.Context(), old, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(n.SQL, want) || strings.Contains(n.SQL, not) || strings.Contains(n.SQL, "files_at") ||
			strings.Contains(strings.ToUpper(n.SQL), "RECURSIVE") || strings.Contains(n.SQL, "tree_files") {
			t.Errorf("FindQuery at side~1 does not read %s alone:\n%s", want, n.SQL)
		}
		got, total, err := r.FindFiles(t.Context(), old, "", "", 100)
		if err != nil {
			t.Fatal(err)
		}
		var paths []string
		for _, m := range got {
			paths = append(paths, m.Mode+" "+m.OID+" "+*m.Path)
		}
		slices.Sort(paths)
		if !slices.Equal(paths, ls) || total != int64(len(ls)) {
			t.Errorf("FindFiles at side~1 from %s\n%q (%d)\nwant\n%q", want, paths, total, ls)
		}
	}
	check(r, "FROM listed_files WHERE list = ?", "tree_entries")
	if len(r.listed) != 1 {
		t.Errorf("%d trees listed, want 1", len(r.listed))
	}
	check(r, "FROM listed_files WHERE list = ?", "tree_entries") // from the kept listing
	mirror, err := l.MirrorDir(res.RepoID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(mirror); err != nil {
		t.Fatal(err)
	}
	walked, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository})
	if err != nil {
		t.Fatal(err)
	}
	check(walked, "JOIN tree_entries", "AS mode, unnest")
}

// With lake.derive.tag_trees Derive also flattens the trees of tags the crawl did not
// select, a lightweight and an annotated one, when their commits are in the lake; without
// it they get no tree_files rows (atlas/studies/0019: a release could not be pinned).
func TestTreeFilesOfUnselectedTags(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	gittest.Git(t, src, "tag", "light") // the first commit: not a tip of any branch
	gittest.Commit(t, src, "d/b.txt", "two\n", "two")
	gittest.Git(t, src, "tag", "-a", "-m", "v1", "v1")
	gittest.Commit(t, src, "d/e/c.txt", "three\n", "three")
	rows := func(l *lake.Lake, q string) []string {
		t.Helper()
		e, err := Open(t.Context(), l)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = e.Close() }()
		res, err := e.SQL(t.Context(), q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range res.Rows {
			out = append(out, fmt.Sprint(r[0]))
		}
		slices.Sort(out)
		return out
	}
	for _, on := range []bool{false, true} {
		var s lake.Settings
		s.SetDefaults()
		s.Dir = filepath.Join(t.TempDir(), "lake")
		s.Derive.TagTrees = on
		l, err := lake.Open(t.Context(), s, lake.Write)
		if err != nil {
			t.Fatal(err)
		}
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = crawl.Crawl(t.Context(), l, in[0], crawl.Options{Selection: crawl.Selection{AllBranches: true}}); err != nil {
			t.Fatal(err)
		}
		if _, err = Derive(t.Context(), l); err != nil {
			t.Fatal(err)
		}
		for _, tag := range []string{"light", "v1"} {
			root := gittest.Git(t, src, "rev-parse", tag+"^{tree}")
			got := rows(l, "SELECT mode || ' ' || oid || ' ' || path FROM tree_files WHERE tree_oid = "+duckdb.QuoteText(root))
			want := gittest.LsTree(t, src, tag+"^{commit}")
			slices.Sort(want)
			if !on {
				want = nil
			}
			if !slices.Equal(got, want) {
				t.Errorf("tag_trees=%v: tree_files of %s\n%q\nwant\n%q", on, tag, got, want)
			}
		}
		_ = l.Close()
	}
}

// A fork's tag can point at a commit the lake has from another repository while the fork's
// own mirror lacks it (the crawl does not fetch an unselected tag). Its root is skipped, and
// Derive still runs.
func TestTagTreesSkipCommitMissingFromMirror(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	first := gittest.Git(t, src, "rev-parse", "HEAD")
	gittest.Commit(t, src, "b.txt", "two\n", "two")
	middle := gittest.Git(t, src, "rev-parse", "HEAD")
	gittest.Commit(t, src, "c.txt", "three\n", "three")
	fork := filepath.Join(t.TempDir(), "fork")
	gittest.Git(t, src, "clone", "-q", src, fork)
	gittest.Git(t, fork, "reset", "-q", "--hard", first)
	gittest.Git(t, fork, "tag", "ahead", middle)

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	s.Derive.TagTrees = true
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{fork, src})
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range in {
		if _, err = crawl.Crawl(t.Context(), l, i, crawl.Options{Selection: crawl.Selection{AllBranches: true}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = Derive(t.Context(), l); err != nil {
		t.Fatalf("Derive with a fork tag outside its mirror: %v", err)
	}
}
