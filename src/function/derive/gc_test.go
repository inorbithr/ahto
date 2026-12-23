package derive_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/query"
)

// TestGCDropsDerivedRows: gc also drops the function-table rows of the files it drops,
// and their seen index, so a later crawl of the same repository fills them again. A gc
// that stops partway leaves a lake that opens and answers.
func TestGCDropsDerivedRows(t *testing.T) {
	kept, gone := named(t, "kept"), named(t, "gone")
	gittest.Commit(t, kept, "a.go", "package a\n\n// TODO kept\n", "a")
	gittest.Commit(t, gone, "b.go", "package b\n\n// TODO gone\n// TODO gone too\n", "b")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = t.TempDir()
	l := laketest.OpenWrite(t, s)
	install(t, l, nil)
	crawlInto(t, l, s, kept)
	crawlInto(t, l, s, gone)
	run(t, l)

	const q = "SELECT count(*) FROM fn_todo_count"
	count := func() int64 {
		t.Helper()
		n, ok := rows(t, l, q)[0][0].(int64)
		if !ok {
			t.Fatal("count is no int64")
		}
		return n
	}
	before := count()
	cat, err := crawl.LoadCatalog(l)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := cat.Find("gone")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := crawl.Remove(t.Context(), l, repo.DisplayName); err != nil {
		t.Fatal(err)
	}

	// Stopped after ever longer times until one run finishes.
	for d := time.Millisecond; ; d *= 2 {
		ctx, cancel := context.WithTimeout(t.Context(), d)
		_, err := query.GC(ctx, l)
		cancel()
		count() // the lake opens and answers
		if err == nil {
			break
		}
		if d > time.Minute {
			t.Fatal(err)
		}
	}
	after := count()
	if after >= before {
		t.Fatalf("function rows after gc: %d, before %d", after, before)
	}

	crawlInto(t, l, s, gone)
	run(t, l)
	if got := count(); got != before {
		t.Fatalf("function rows after a new crawl: %d, want %d", got, before)
	}
}

// named makes a repository whose folder, and so display name, is name.
func named(t *testing.T, name string) string {
	t.Helper()
	gittest.RequireGit(t)
	dir := filepath.Join(t.TempDir(), name)
	gittest.Git(t, "", "init", "-q", "-b", "main", dir)
	return dir
}
