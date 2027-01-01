package query_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
)

// The symbols of a search index are read in slices of a large repository: the same symbols as in one, and a head
// with too many is known from their count, with none read.
func TestSearchIndexInSlices(t *testing.T) {
	w := gittest.Init(t)
	for i := range 24 { // blob ids in most of the 16 ranges
		gittest.Commit(t, w, fmt.Sprintf("p%d/f.go", i), fmt.Sprintf("package p%d\n\n// F%d is a function.\nfunc F%d(a int) int { return a + %d }\n\ntype T%d struct{ n int }\n", i, i, i, i, i), "add")
	}
	gittest.Commit(t, w, "twin/f.go", gittest.Git(t, w, "show", "HEAD:p3/f.go")+"\n", "the same content at a second path")
	head := git.OID(gittest.Git(t, w, "rev-parse", "HEAD"))
	l := laketest.TempLake(t)
	in, err := crawl.ResolveInputs(l.Settings(), []string{w})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parse.Run(t.Context(), l, parse.RunOptions{NoSyntaxNodes: true}); err != nil {
		t.Fatal(err)
	}
	e, err := query.Open(t.Context(), laketest.ReopenRead(t, l))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	r, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository})
	if err != nil {
		t.Fatal(err)
	}
	want, err := query.SymbolsForTest(t.Context(), r, head, 0, 1<<40)
	if err != nil || len(want) < 75 || !strings.Contains(strings.Join(want, ""), "twin/f.go") {
		t.Fatalf("%d symbols, %v", len(want), err)
	}
	for _, atOnce := range []int64{40, 1} { // 2 ranges, 16 ranges
		if got, err := query.SymbolsForTest(t.Context(), r, head, 0, atOnce); err != nil || !slices.Equal(got, want) {
			t.Errorf("%d at once: %d symbols, want %d; %v", atOnce, len(got), len(want), err)
		}
	}
	if got, err := query.SymbolsForTest(t.Context(), r, head, 1000, 1); !errors.Is(err, query.ErrSearchIndexBig) || len(got) > 0 {
		t.Errorf("over the limit: %d symbols read, %v", len(got), err)
	}
}
