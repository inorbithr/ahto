package query

import (
	"fmt"
	"sync"
	"testing"

	lrucache "github.com/inorbithr/ahto/src/internal/lru"
	"github.com/inorbithr/ahto/src/lake"
)

// rustRows keeps at most rustTreeEntries (tree, prefix) row sets, however many path prefixes
// are asked, and KeepFrom hands the new Repo the same caches and the same derive mutex.
func TestRustRowsCapAndKeepFrom(t *testing.T) {
	row := lake.RepositoryRow{RepoID: "r"}
	mk := func() *Repo {
		return &Repo{Row: row, Snapshot: "s", rustTree: lrucache.New[*rustSets](rustTreeEntries),
			rustFull: lrucache.New[[][2]string](4), rustMu: new(sync.Mutex)}
	}
	old := mk()
	old.rustFull.Add("tree", [][2]string{{"a/x.rs", ""}})
	for i := range 5 * rustTreeEntries {
		if _, err := old.rustRows(t.Context(), "tree", fmt.Sprintf("a/%d/", i)); err != nil {
			t.Fatal(err)
		}
	}
	if n := old.rustTree.Stats().Entries; n > rustTreeEntries {
		t.Fatalf("rustTree holds %d entries, want at most %d", n, rustTreeEntries)
	}
	nr := mk()
	nr.KeepFrom(old)
	if nr.rustMu != old.rustMu || nr.rustTree != old.rustTree || nr.rustFull != old.rustFull {
		t.Fatal("KeepFrom did not share the Rust caches and the derive mutex")
	}
}
