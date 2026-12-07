package parse

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/query"
)

// The listing of the blobs to parse names the blobs of the repository crawled since the
// last run, none of those a run parsed already (2026-12-07: it listed every blob of the
// lake and ran out of memory on a lake of eight repositories).
func TestCandidatesOnlyNewBlobs(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)
	crawlRepo := func(files map[string]string) {
		t.Helper()
		src := gittest.Init(t)
		for _, name := range []string{"a.go", "b.go", "c.go", "d.go", "e.go"} {
			if c, ok := files[name]; ok {
				gittest.Commit(t, src, name, c, name)
			}
		}
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{}); err != nil {
			t.Fatal(err)
		}
	}
	crawlRepo(map[string]string{"a.go": "package a\n\nfunc A() {}\n", "b.go": "package a\n\nfunc B() {}\n"})

	cands, err := candidates(t.Context(), l, false)
	if err != nil || len(cands) != 2 {
		t.Fatalf("before any parse: %d candidates, %v; want the 2 blobs of repository A", len(cands), err)
	}
	if _, err := Run(t.Context(), l, RunOptions{}); err != nil {
		t.Fatal(err)
	}
	crawlRepo(map[string]string{"c.go": "package c\n\nfunc C() {}\n", "d.go": "package c\n\nfunc D() {}\n", "e.go": "package a\n\nfunc A() {}\n"})

	cands, err = candidates(t.Context(), l, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 { // e.go is A's blob again: the same id, parsed already
		t.Fatalf("after crawling repository B: %d candidates %v; want only B's 2 new blobs", len(cands), cands)
	}
	all, err := candidates(t.Context(), l, true)
	if err != nil || len(all) != 4 {
		t.Fatalf("rebuild: %d candidates, %v; want all 4 blobs", len(all), err)
	}
	for i := 1; i < len(all); i++ {
		if all[i-1].oid >= all[i].oid {
			t.Fatalf("candidates not in blob order at %d", i)
		}
	}

	// Read in 16 ranges, the same blobs come back in the same order as in one.
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	var ids []string
	for _, b := range query.BlobBuckets(16) {
		if err := e.Each(t.Context(), candidatesQuery(b, true), nil, func(row []any) error {
			ids = append(ids, row[0].(string))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	var want []string
	for _, c := range all {
		want = append(want, string(c.oid))
	}
	if !slices.Equal(ids, want) {
		t.Errorf("16 ranges %v, one range %v", ids, want)
	}
}
