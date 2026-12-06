package source

import (
	"fmt"
	"testing"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// BenchmarkStatsQuery measures the answers over StatsQuery for a directory that exists:
// hot_files and ListFileStats at a path two levels deep, the files of the tree and their
// history. A missing path is refused by a check that runs only when the answer is empty
// (issue 993), so it must cost an answer with rows nothing. ListFileStats is measured as
// the first answer (the limit changes each call, so no cache entry matches) and as the
// cached one.
func BenchmarkStatsQuery(b *testing.B) {
	duckdbtest.NeedArrow(b)
	w := gittest.Init(b)
	for i := range 20 {
		gittest.Commit(b, w, fmt.Sprintf("pkg/sub/f%d.go", i), fmt.Sprintf("package sub // %d\n", i), fmt.Sprintf("add f%d", i))
	}
	gittest.Git(b, w, "tag", "v1")
	srv, id := benchServer(b, w)
	bs := srv.Builtins()
	benchBuiltin(b, bs, "", "hot_files", map[string]string{"path": "pkg/sub"}) // warm the repo
	b.Run("hot_files/dir", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if benchBuiltin(b, bs, "", "hot_files", map[string]string{"path": "pkg/sub"}) == 0 {
				b.Fatal("no rows")
			}
		}
	})
	b.Run("ListFileStats/first", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; b.Loop(); i++ {
			if _, err := srv.ListFileStats(b.Context(), &sourcev1.ListFileStatsRequest{Repo: id, Path: "pkg/sub", Limit: int32(i%1000 + 1)}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("ListFileStats/cached", func(b *testing.B) {
		req := &sourcev1.ListFileStatsRequest{Repo: id, Path: "pkg/sub"}
		if _, err := srv.ListFileStats(b.Context(), req); err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		for b.Loop() {
			if _, err := srv.ListFileStats(b.Context(), req); err != nil {
				b.Fatal(err)
			}
		}
	})
}
