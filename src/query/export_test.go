package query

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

// Views are the names client SQL reads as tables, sorted.
func Views(e *Engine) []string { return slices.Sorted(maps.Keys(e.views)) }

// StoreHeadFilesForTest makes r look as if IndexHeads read a tree with one .rs file.
func StoreHeadFilesForTest(r *Repo, tree string) {
	r.hf.Store(&headFiles{tree: tree, files: map[string]Entry{"src/lib.rs": {}}, dirs: map[string]struct{}{}})
}

// RustWarmForTest says r holds the derived Rust rows of tree.
func RustWarmForTest(r *Repo, tree string) bool {
	_, ok := r.rustFull.Get(tree)
	return ok
}

// HeadTreeForTest is the root tree IndexHeads read for r, or "" before it.
func HeadTreeForTest(r *Repo) string {
	if hf := r.hf.Load(); hf != nil {
		return hf.tree
	}
	return ""
}

// RustHiddenSQLForTest is the Rust derive SQL of the root tree tree; unscoped is the same SQL
// with the cut of imports and symbols to the tree's .rs blobs removed (the lake-wide read it
// replaced).
func RustHiddenSQLForTest(tree string, unscoped bool) string {
	q := fmt.Sprintf(rustHiddenSQL, duckdb.QuoteText(tree))
	if unscoped {
		q = strings.ReplaceAll(q, "WHERE blob_oid IN (SELECT oid FROM rsb)", "WHERE true")
	}
	return q
}

// RustDerivesForTest and RustFilesForTest are how many times e derived Rust rows and read them
// from a kept file.
func RustDerivesForTest(e *Engine) int64 { return e.rustDerives.Load() }
func RustFilesForTest(e *Engine) int64   { return e.rustFiles.Load() }

// RustRowsForTest is the Rust rows r holds for tree, nil when none.
func RustRowsForTest(r *Repo, tree string) [][2]string {
	v, _ := r.rustFull.Get(tree)
	return v
}

// KeptPathsForTest is the kept Rust file of a repository.
func KeptPathsForTest(e *Engine, repoID string) string { return e.keptPath(rustKind, repoID) }
