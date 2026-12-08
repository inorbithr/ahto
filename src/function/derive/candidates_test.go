package derive

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/go-enry/go-enry/v2"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/query"
)

// singleQuery is the listing as it was before it read the lake in ranges: one query over
// every file blob. Kept here to prove the ranges return the same candidates.
func singleQuery(allPaths bool) string {
	paths := "[min(f.path)]"
	if allPaths {
		paths = "list(DISTINCT f.path ORDER BY f.path)"
	}
	return `WITH f AS (
  SELECT blob_oid, path, language FROM file_versions WHERE mode IN ('100644', '100755')
  UNION ALL
  SELECT oid, path, NULL FROM tree_files
    WHERE mode IN ('100644', '100755') AND oid NOT IN (SELECT blob_oid FROM file_versions))
SELECT f.blob_oid, any_value(b.size), ` + paths + `, min(f.language)
FROM f JOIN blobs b ON b.blob_oid = f.blob_oid
GROUP BY f.blob_oid ORDER BY f.blob_oid`
}

// TestCandidatesInRanges proves derive lists the same candidates, in the same order, as
// the single query did, and that a lake larger than the engine's memory holds rows for is
// read in more than one range.
func TestCandidatesInRanges(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l := laketest.OpenWrite(t, s)

	// Repository A: 1000 files, 100 of them sharing the content of another, in languages the
	// language column holds and in some it does not. Repository B: a shallow crawl.
	src := gittest.Init(t)
	exts := []string{"go", "rs", "txt", "md", "func"}
	for i := 0; i < 1000; i++ {
		name := fmt.Sprintf("d%d/f%d.%s", i%7, i, exts[i%len(exts)])
		p := filepath.Join(src, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(fmt.Sprintf("// todo %d\n", i%900)), 0o600); err != nil { // i and i+900 share a blob
			t.Fatal(err)
		}
	}
	gittest.Git(t, src, "add", "-A")
	gittest.Git(t, src, "commit", "-q", "-m", "files")
	shallow := gittest.Init(t)
	gittest.Commit(t, shallow, "a/x.go", "package x // shallow\n", "one")
	gittest.Commit(t, shallow, "a/y.rs", "fn y() {} // shallow\n", "two")
	for i, c := range []struct {
		dir   string
		depth int
	}{{src, 0}, {shallow, 1}} {
		in, err := crawl.ResolveInputs(s, []string{"file://" + c.dir})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{Depth: c.depth}); err != nil {
			t.Fatalf("crawl %d: %v", i, err)
		}
	}

	if _, err := query.Derive(t.Context(), l); err != nil { // tree_files, for the shallow crawl
		t.Fatal(err)
	}
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	if n := rows(t, e, "SELECT count(*) FROM tree_files WHERE oid NOT IN (SELECT blob_oid FROM file_versions)"); n == 0 {
		t.Fatal("no file is known by tree_files alone: the fixture does not cover that half of the listing")
	}
	// At a memory limit of 1MiB the lake is read in more than one range; at the engine's own
	// limit, in one.
	blobs, treeFiles := rows(t, e, "SELECT count(*) FROM blobs"), rows(t, e, "SELECT count(*) FROM tree_files")
	ranges := query.BlobBuckets(query.BucketCount(blobs, treeFiles, 1<<20))
	if len(ranges) < 2 {
		t.Fatalf("%d blobs and %d tree_files rows at 1MiB are read in %d range(s), want more than one", blobs, treeFiles, len(ranges))
	}
	t.Logf("%d ranges", len(ranges))
	if one, err := e.BlobRanges(t.Context()); err != nil || len(one) != 1 {
		t.Fatalf("at the engine's limit: %v, %v; want one range", one, err)
	}
	if _, err := e.SQL(t.Context(), "SET memory_limit='1GB'"); err != nil {
		t.Fatal(err)
	}

	for _, allPaths := range []bool{false, true} {
		want, err := e.SQL(t.Context(), singleQuery(allPaths))
		if err != nil {
			t.Fatal(err)
		}
		if len(want.Rows) < 900 {
			t.Fatalf("the single query lists %d blobs, want at least 900", len(want.Rows))
		}
		inRanges, err := listCandidates(t.Context(), e, ranges, allPaths)
		if err != nil {
			t.Fatal(err)
		}
		whole, err := candidates(t.Context(), l, allPaths) // as derive.Run reads them
		if err != nil {
			t.Fatal(err)
		}
		for name, got := range map[string][]*candidate{"in ranges": inRanges, "candidates": whole} {
			if len(got) != len(want.Rows) {
				t.Fatalf("allPaths=%v, %s: %d candidates, the single query lists %d", allPaths, name, len(got), len(want.Rows))
			}
			for i, row := range want.Rows {
				w := &candidate{oid: git.OID(row[0].(string))}
				w.size, _ = row[1].(int64)
				for _, p := range row[2].([]any) {
					w.paths = append(w.paths, p.(string))
				}
				w.lang, _ = row[3].(string)
				if w.lang == "" && len(w.paths) > 0 {
					w.lang, _ = enry.GetLanguageByExtension(w.paths[0])
				}
				if !reflect.DeepEqual(got[i], w) {
					t.Fatalf("allPaths=%v, %s: candidate %d = %+v, the single query gives %+v", allPaths, name, i, got[i], w)
				}
			}
		}
	}
}

func rows(t *testing.T, e *query.Engine, q string) int64 {
	t.Helper()
	res, err := e.SQL(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := res.Rows[0][0].(int64)
	return n
}
