package crawl

import (
	"fmt"
	"testing"

	"github.com/inorbithr/ahto/src/lake"
)

// BenchmarkAnyKey asks about a repository by its id, as the never_share list does for a task: one of
// 100 live ones, and one no repository has.
func BenchmarkAnyKey(b *testing.B) {
	rows := make([]lake.RepositoryRow, 100)
	for i := range rows {
		k := fmt.Sprintf("github.com/acme/r%d", i)
		rows[i] = lake.RepositoryRow{RepoID: fmt.Sprintf("%016x", i), IdentityKey: k, DisplayName: k}
	}
	c := NewCatalog(rows...)
	never := func(string) bool { return false }
	for _, id := range []string{rows[50].RepoID, "ffffffffffffffff"} {
		b.Run(id, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				c.AnyKey(id, never)
			}
		})
	}
}
