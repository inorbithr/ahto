package query

import (
	"fmt"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// BenchmarkReadRustFile is the load path of a restart: the kept Rust rows of one head tree read
// back into memory (what WarmRust does instead of the derive), 20,000 rows (#1429).
func BenchmarkReadRustFile(b *testing.B) {
	e := &Engine{dir: b.TempDir()}
	r := &Repo{Row: lake.RepositoryRow{RepoID: "bench"}, Snapshot: "snap"}
	rows := make([][2]string, 20000)
	for i := range rows {
		rows[i] = [2]string{fmt.Sprintf("src/module%d/file%d.rs", i%300, i), fmt.Sprintf("Item%d", i)}
	}
	if !e.writeRustFile(r, "tree", rows) {
		b.Fatal("no file written")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if got := e.readRustFile(r, "tree"); len(got) != len(rows) {
			b.Fatalf("read %d rows", len(got))
		}
	}
	b.ReportMetric(float64(len(rows))*float64(b.N)/b.Elapsed().Seconds(), "rows/s")
}
