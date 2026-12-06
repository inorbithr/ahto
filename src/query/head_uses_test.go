package query_test

import (
	"slices"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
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
