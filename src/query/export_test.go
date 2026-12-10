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

// RustDerivesForTest and RustFilesForTest are how many times e derived Rust rows and read them
// from a kept file.
func RustDerivesForTest(e *Engine) int64 { return e.rustDerives.Load() }
func RustFilesForTest(e *Engine) int64   { return e.rustFiles.Load() }

// RustRowsForTest is the Rust rows r holds for tree, nil when none.
func RustRowsForTest(r *Repo, tree string) [][2]string {
	v, _ := r.rustFull.Get(tree)
	return v
}

// KeptPathsForTest are the kept rust and graph files of a repository.
func KeptPathsForTest(e *Engine, repoID string) (rust, graph string) {
	return e.keptPath(rustKind, repoID), e.keptPath(graphKind, repoID)
}
