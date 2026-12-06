package query

import (
	"maps"
	"slices"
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
