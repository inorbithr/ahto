package query_test

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/query"
)

// HeadUses gives, for each name, the head files that call it, name it or declare it: the
// same files a scan of calls, symbol_refs or symbols limited to the head tree finds. It cannot say for a commit
// that is not the head, or before IndexHeadUses ran, and a name nothing uses has no files.
func TestHeadUsesMatchesScan(t *testing.T) {
	w := laketest.TempLake(t)
	s := w.Settings()
	src := gittest.Init(t)
	// The first commit has a file the head drops, so its uses are not the head's.
	first := git.OID(gittest.Commit(t, src, "old.go", "package a\n\nfunc Old() { Handle(); Gone() }\n", "first"))
	gittest.Git(t, src, "rm", "-q", "old.go")
	gittest.Commit(t, src, "a.go", "package a\n\nfunc Handle() {}\n\nfunc Use() { Handle(); f := Handle; _ = f }\n", "second")
	gittest.Commit(t, src, "b.go", "package a\n\nfunc Other() { Handle(); Use() }\n", "third")
	gittest.Commit(t, src, "c.go", "package a\n\nfunc Lone() {}\n", "fourth")
	most, long := strings.Repeat("Most", 256), strings.Repeat("Long", 257)
	gittest.Commit(t, src, "long.go", "package a\n\nfunc "+most+"() {}\n\nfunc "+long+"() {}\n", "fifth")
	gittest.Commit(t, src, "calls.go", "package a\n\nfunc Calls() { "+most+"(); "+long+"() }\n", "sixth")
	// A use brought in under another name counts under the name it is defined with only in Rust (DefinedName), as the
	// callers' rules read it: in every other language the index holds the name as it is written.
	for name, text := range map[string]string{
		"a.php": "<?php\nuse function Lib\\Deep\\open as shut;\nfunction go() { shut(); }\n",
		"a.cpp": "#include \"lib/shut_cpp\"\nusing Shut = lib::Shutter;\nvoid go() { shut_cpp(); lib::shut_it(); auto s = new Shut(); }\n",
		"a.ts":  "import { open as shutTs } from './lib';\nexport function go() { shutTs(); }\n",
		"a.py":  "from lib.deep import open as shut_py\n\ndef go():\n    shut_py()\n",
	} {
		gittest.Commit(t, src, name, text, name)
	}
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := query.Derive(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if _, err := parse.Run(t.Context(), w, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	e, err := query.Open(t.Context(), laketest.ReopenRead(t, w))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	r, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository})
	if err != nil {
		t.Fatal(err)
	}
	head, err := r.Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.HeadUses(head, query.UseCalls, "Handle"); ok {
		t.Fatal("HeadUses answered before the index was built")
	}
	if err := e.IndexHeads(t.Context(), []*query.Repo{r}); err != nil {
		t.Fatal(err)
	}
	if err := e.IndexHeadUses(t.Context(), []*query.Repo{r}); err != nil {
		t.Fatal(err)
	}
	tree := query.HeadTreeForTest(r)
	// The scan the index stands in for: the head tree's files that use name.
	scan := func(table, col, name string) []string {
		var oids []string
		err := e.Each(t.Context(), `SELECT DISTINCT x.blob_oid FROM `+table+` x WHERE x.`+col+` = $1
AND x.blob_oid IN (SELECT oid FROM tree_files WHERE tree_oid = $2 AND path IS NOT NULL)`, []any{name, tree}, func(row []any) error {
			oids = append(oids, row[0].(string))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(oids)
		return oids
	}
	for table, col := range map[string]string{"calls": "callee", "symbol_refs": "name"} {
		var imported, other int64
		if err := e.Each(t.Context(), `SELECT count(*) FILTER (WHERE x.resolution = 'import'), count(*) FILTER (WHERE `+query.DefinedName("x", col)+` IS DISTINCT FROM x.`+col+`) FROM `+table+` x`,
			nil, func(row []any) error { imported, other = row[0].(int64), row[1].(int64); return nil }); err != nil {
			t.Fatal(err)
		}
		if other != 0 || table == "calls" && imported != 4 {
			t.Errorf("%s: %d uses of imported names, %d under another name than the written one", table, imported, other)
		}
	}
	names := map[string]bool{"Handle": true, "Use": true, "Gone": true, "Lone": true, "Old": true, "Missing": true}
	for _, q := range []struct {
		table, col string
		use        query.Use
	}{{"calls", "callee", query.UseCalls}, {"symbol_refs", "name", query.UseRefs}, {"symbols", "name", query.UseSymbols}} {
		table, col := q.table, q.col
		_ = e.Each(t.Context(), `SELECT DISTINCT `+col+` FROM `+table+` WHERE `+col+` IS NOT NULL`, nil, func(row []any) error {
			names[row[0].(string)] = true
			return nil
		})
		for name := range names {
			if name == long {
				continue
			}
			got, ok := r.HeadUses(head, q.use, name)
			if !ok {
				t.Fatalf("%s %s: HeadUses cannot say at the head", table, name)
			}
			if got == nil {
				t.Fatalf("%s %s: HeadUses gave nil, want a list", table, name)
			}
			slices.Sort(got)
			if want := scan(table, col, name); !slices.Equal(got, want) {
				t.Fatalf("%s %s: HeadUses = %v, the scan says %v", table, name, got, want)
			}
		}
	}
	// The fixture must exercise the index: Handle is called from two head files, and the
	// dropped file's call to Gone is not the head's.
	if got, _ := r.HeadUses(head, query.UseCalls, "Handle"); len(got) != 2 {
		t.Fatalf("Handle: called from %d head files, want 2 (a.go and b.go)", len(got))
	}
	if got, _ := r.HeadUses(head, query.UseCalls, "Gone"); len(got) != 0 {
		t.Fatalf("Gone: called from %v at the head, want none", got)
	}
	// Old is declared only in the file the head dropped; Handle only in a.go.
	if got, _ := r.HeadUses(head, query.UseSymbols, "Old"); len(got) != 0 {
		t.Fatalf("Old: declared in %v at the head, want none", got)
	}
	if got, _ := r.HeadUses(head, query.UseSymbols, "Handle"); len(got) != 1 {
		t.Fatalf("Handle: declared in %d head files, want 1 (a.go)", len(got))
	}
	if _, ok := r.HeadUses(first, query.UseCalls, "Handle"); ok {
		t.Fatal("HeadUses answered for a commit that is not the head")
	}
	// A name of 1,024 bytes is in the index. It holds no longer one and cannot say who uses that.
	if got, ok := r.HeadUses(head, query.UseCalls, most); !ok || len(got) != 1 {
		t.Fatalf("a call of a name of 1,024 bytes: %v, %v; want one file", got, ok)
	}
	if _, ok := r.HeadUses(head, query.UseCalls, long); ok {
		t.Fatal("HeadUses answered for a name it does not hold")
	}
	if n := query.LongestUseForTest(r); n > 1025 {
		t.Fatalf("the index holds a name of %d bytes", n)
	}
	// A question about a whole file still gets the files that use what it declares.
	if got, ok := r.HeadUsesOf(head, query.UseCalls, func(p string) bool { return p == "long.go" }); !ok || len(got) != 1 {
		t.Fatalf("the calls of what long.go declares: %v, %v; want one file", got, ok)
	}
	// A new state of the same snapshot keeps the heads (KeepFrom) but not the uses index:
	// a parse rewrites calls, symbol_refs and symbols without a new snapshot.
	e2, err := query.Open(t.Context(), laketest.ReopenRead(t, w))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e2.Close() }()
	r2, err := e2.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository})
	if err != nil {
		t.Fatal(err)
	}
	r2.KeepFrom(r)
	if _, ok := r2.HeadUses(head, query.UseSymbols, "Handle"); ok {
		t.Fatal("HeadUses answered from the index of the state before")
	}
}

// TestAtIsLookedUpOnce checks that what a branch, a tag or a full commit id names is read once for a
// snapshot, that a new state of the same snapshot keeps it, and that a short id and a failure are
// read each time.
func TestAtIsLookedUpOnce(t *testing.T) {
	w := laketest.TempLake(t)
	src := gittest.Init(t)
	first := gittest.Commit(t, src, "a.go", "package a\n", "first")
	gittest.Commit(t, src, "a.go", "package a\n\nvar A = 1\n", "second")
	gittest.Git(t, src, "tag", "v1", first)
	in, err := crawl.ResolveInputs(w.Settings(), []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{Selection: crawl.Selection{AllBranches: true, Tags: []string{"*"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := query.Derive(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	open := func() *query.Repo {
		t.Helper()
		e, err := query.Open(t.Context(), laketest.ReopenRead(t, w))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = e.Close() })
		r, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	at := func(r *query.Repo, rev, to string) (git.OID, int) {
		rec := perf.NewRecorder()
		o, err := r.At(perf.WithRecorder(t.Context(), rec), rev, to)
		if (err != nil) != (rev == "none") {
			t.Fatalf("%s: %v", rev, err)
		}
		return o, len(rec.Records())
	}
	r := open()
	head, err := r.Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	for _, rev := range []string{"main", "refs/heads/main", "v1", first, string(head)} {
		for _, to := range []string{"commit", "tree"} {
			was, n := at(r, rev, to)
			again, more := at(r, rev, to)
			if n == 0 || more != 0 || was != again || was == "" {
				t.Errorf("%s as a %s: %s after %d reads, then %s after %d", rev, to, was, n, again, more)
			}
		}
	}
	if c, _ := at(r, "v1", "commit"); string(c) != first {
		t.Errorf("v1 names %s, want %s", c, first)
	}
	for _, rev := range []string{first[:8], "none"} {
		at(r, rev, "commit")
		if _, n := at(r, rev, "commit"); n == 0 {
			t.Errorf("%s was kept", rev)
		}
	}
	next := open()
	next.KeepFrom(r)
	if _, n := at(next, "main", "commit"); n != 0 {
		t.Errorf("a new state of the same snapshot read it again, %d reads", n)
	}
}

// TestHeadTablesReadTheirOwnFiles checks, on a lake of two repositories that call the same name,
// that HeadTables opens only the files that hold the asked repository's rows and gives the rows of
// the whole table for its head files, and that HeadUsesOf is the uses of every name a file declares.
func TestHeadTablesReadTheirOwnFiles(t *testing.T) {
	w := laketest.TempLake(t)
	s := w.Settings()
	var rows []lake.RepositoryRow
	for i, body := range []string{"package a\n\nfunc One() {}\n\nfunc Two() { One() }\n", "package b\n\nfunc One() {}\n\nfunc Six() { One(); One() }\n"} {
		src := gittest.Init(t)
		gittest.Commit(t, src, "a.go", body, "first")
		gittest.Commit(t, src, "b.go", fmt.Sprintf("package x%d\n\nfunc Far() { One(); Two(); Six(); f := One; _ = f }\n", i), "second")
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), w, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := query.Derive(t.Context(), w); err != nil {
			t.Fatal(err)
		}
		if _, err := parse.Run(t.Context(), w, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository})
	}
	e, err := query.Open(t.Context(), laketest.ReopenRead(t, w))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	var repos []*query.Repo
	for _, row := range rows {
		r, err := e.Repo(row)
		if err != nil {
			t.Fatal(err)
		}
		repos = append(repos, r)
	}
	head, err := repos[0].Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repos[1].Head(t.Context(), "commit"); err != nil { // IndexHeads takes the heads that are known
		t.Fatal(err)
	}
	all := func(string) bool { return true }
	if repos[0].HeadTables(head) != nil {
		t.Fatal("HeadTables answered before the index was built")
	}
	if _, ok := repos[0].HeadUsesOf(head, query.UseCalls, all); ok {
		t.Fatal("HeadUsesOf answered before the index was built")
	}
	if err := e.IndexHeads(t.Context(), repos); err != nil {
		t.Fatal(err)
	}
	if err := e.IndexHeadUses(t.Context(), repos); err != nil {
		t.Fatal(err)
	}
	read := func(from string, r *query.Repo) (out []string, files map[string]bool) {
		files = map[string]bool{}
		err := e.Each(t.Context(), `SELECT x::VARCHAR FROM `+from+` x WHERE x.blob_oid IN (SELECT oid FROM tree_files WHERE tree_oid = $1)`,
			[]any{query.HeadTreeForTest(r)}, func(row []any) error { out = append(out, row[0].(string)); return nil })
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`'([^']+\.parquet)'`).FindAllStringSubmatch(from, -1) {
			files[m[1]] = true
		}
		slices.Sort(out)
		return out, files
	}
	seen := map[string][]map[string]bool{}
	for i, r := range repos {
		c, err := r.Head(t.Context(), "commit")
		if err != nil {
			t.Fatal(err)
		}
		froms := map[string]string{}
		for _, h := range r.HeadTables(c) {
			froms[h.Table] = h.From
		}
		for _, table := range []string{"calls", "symbol_refs", "symbols", "imports", "blob_contents", "comments"} {
			from, ok := froms[table]
			if !ok {
				// A lake with no file of a table reads the table, which is empty.
				if want, _ := read(table, r); len(want) != 0 {
					t.Fatalf("%s of repository %d: HeadTables leaves out a table with %d rows", table, i, len(want))
				}
				continue
			}
			got, files := read(from, r)
			want, _ := read(table, r)
			if !slices.Equal(got, want) {
				t.Fatalf("%s of repository %d: HeadTables gives %d rows, the table %d", table, i, len(got), len(want))
			}
			seen[table] = append(seen[table], files)
		}
	}
	for _, table := range []string{"calls", "symbol_refs", "symbols", "blob_contents"} {
		if len(seen[table]) != 2 {
			t.Fatalf("%s: narrowed for %d repositories, want 2", table, len(seen[table]))
		}
		for f := range seen[table][0] {
			if seen[table][1][f] {
				t.Errorf("%s: both repositories read %s", table, f)
			}
		}
	}
	// a.go of the first repository declares One and Two: a.go and b.go call them, and no file calls
	// what b.go declares (Far).
	if got, ok := repos[0].HeadUsesOf(head, query.UseCalls, func(p string) bool { return p == "a.go" }); !ok || len(got) != 2 {
		t.Errorf("a.go: its symbols are called from %d files (%v), want 2", len(got), ok)
	}
	if got, ok := repos[0].HeadUsesOf(head, query.UseCalls, func(p string) bool { return p == "b.go" }); !ok || got == nil || len(got) != 0 {
		t.Errorf("b.go: its symbols are called from %v (%v), want none", got, ok)
	}
}
