package query

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/git"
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

// UsesForTest is r's head uses index with blob ids for its numbers: for each use and name, and
// for each table and lake file, the sorted blobs; nil before it is built. Shared says whether the
// index took the file list of the one before.
func UsesForTest(r *Repo) map[string][]string { return usesForTest(r.hu.Load()) }

// NearUsesForTest is the index IndexNear keeps for commit, and one built for it from nothing.
func NearUsesForTest(ctx context.Context, r *Repo, commit git.OID) (near, built map[string][]string, err error) {
	hu, _ := r.usesAt(commit)
	at, err := r.nearRepo(ctx, commit, nil)
	if err != nil {
		return nil, nil, err
	}
	if err := r.e.IndexHeadUses(ctx, []*Repo{at}); err != nil {
		return nil, nil, err
	}
	return usesForTest(hu), UsesForTest(at), nil
}

func usesForTest(h *headUses) map[string][]string {
	if h == nil {
		return nil
	}
	out := map[string][]string{}
	put := func(k string, is []int32) {
		for _, i := range is {
			out[k] = append(out[k], h.blobs[i])
		}
		slices.Sort(out[k])
	}
	for u, names := range h.by {
		for n, is := range names {
			put(fmt.Sprint(u, " ", n), is)
		}
	}
	for t, files := range h.in {
		out[t] = nil
		for f, is := range files {
			put(t+" "+f, is)
		}
	}
	return out
}

// SymbolsForTest is what a build keeps of the symbols of head, read atOnce symbols at a time and stopped at limit
// bytes (0 is no limit), sorted.
func SymbolsForTest(ctx context.Context, r *Repo, head git.OID, limit, atOnce int64) ([]string, error) {
	x := &SearchIndex{}
	err := r.buildSymbols(ctx, x, head, &sizer{limit: limit}, atOnce)
	var out []string
	for i := range x.symbols {
		s := &x.symbols[i]
		out = append(out, fmt.Sprintln(s.path, s.start, s.raw, s.name, s.lowFull, s.kind, s.exported, deref(s.container), deref(s.signature), s.blob))
	}
	slices.Sort(out)
	return out, err
}

// ErrSearchIndexBig is errSearchIndexBig.
var ErrSearchIndexBig = errSearchIndexBig

// LongestUseForTest is how many bytes the longest name in r's head uses index has.
func LongestUseForTest(r *Repo) (n int) {
	for _, by := range r.hu.Load().by {
		for name := range by {
			n = max(n, len(name))
		}
	}
	return n
}

// CodeCheckForTest is the check of a's code scan.
func CodeCheckForTest(a *Analysis) PostureCheck { return codeCheck(a) }
