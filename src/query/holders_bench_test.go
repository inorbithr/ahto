package query

import (
	"fmt"
	"os"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/lake"
)

// BenchmarkHoldersOfPath times HoldersOfPath over the lake named by AHTO_BENCH_LAKE, on
// Repos that have no head or tree cached yet, as on the first read after a lake write.
// It is skipped without the variable.
func BenchmarkHoldersOfPath(b *testing.B) {
	dir := os.Getenv("AHTO_BENCH_LAKE")
	if dir == "" {
		b.Skip("AHTO_BENCH_LAKE names no lake")
	}
	var s lake.Settings
	s.SetDefaults()
	s.Dir = dir
	l, err := lake.Open(b.Context(), s, lake.Read)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	e, err := Open(b.Context(), l)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	cat, err := crawl.LoadCatalog(l)
	if err != nil {
		b.Fatal(err)
	}
	var rows []lake.RepositoryRow
	for _, r := range cat.Repos() {
		if r.RemovedRun == nil {
			rows = append(rows, r)
		}
	}
	fresh := func() []*Repo {
		repos := make([]*Repo, 0, len(rows))
		for _, row := range rows {
			if r, err := e.Repo(row); err == nil {
				repos = append(repos, r)
			}
		}
		return repos
	}
	if _, err := e.HoldersOfPath(b.Context(), fresh(), "README.md"); err != nil { // warm the engine
		b.Fatal(err)
	}
	res, err := e.SQL(b.Context(), "SELECT DISTINCT commit_oid FROM repo_commits ORDER BY 1 LIMIT 200")
	if err != nil {
		b.Fatal(err)
	}
	var commits []string
	for _, r := range res.Rows {
		commits = append(commits, r[0].(string))
	}
	for _, n := range []int{1, 200} {
		b.Run(fmt.Sprintf("%d commits", n), func(b *testing.B) {
			for b.Loop() {
				if got, err := e.HoldersOfCommits(b.Context(), commits[:n]); err != nil || len(got) != n {
					b.Fatal(len(got), err)
				}
			}
		})
	}
	for _, path := range []string{"tokio/src/sync/notify.rs", "src/strings/builder.go", "README.md", "no/such/file.txt"} {
		b.Run(path, func(b *testing.B) {
			for b.Loop() {
				b.StopTimer()
				repos := fresh()
				b.StartTimer()
				if _, err := e.HoldersOfPath(b.Context(), repos, path); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
