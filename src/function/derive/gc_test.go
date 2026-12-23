package derive_test

import (
	"context"
	"os"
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

// TestGCDropsRowsAnEarlierGCLeft: function rows of blobs the lake no longer lists, and
// their seen index, go with the next gc that takes a repository out.
func TestGCDropsRowsAnEarlierGCLeft(t *testing.T) {
	kept, gone, other := named(t, "kept"), named(t, "gone"), named(t, "other")
	gittest.Commit(t, kept, "a.go", "package a\n\n// TODO kept\n", "a")
	gittest.Commit(t, gone, "b.go", "package b\n\n// TODO gone\n// TODO gone too\n", "b")
	gittest.Commit(t, other, "c.txt", "nothing to count\n", "c")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = t.TempDir()
	l := laketest.OpenWrite(t, s)
	install(t, l, nil)
	for _, dir := range []string{kept, gone, other} {
		crawlInto(t, l, s, dir)
	}
	run(t, l)
	count := func() int64 {
		t.Helper()
		n, ok := rows(t, l, "SELECT count(*) FROM fn_todo_count")[0][0].(int64)
		if !ok {
			t.Fatal("count is no int64")
		}
		return n
	}
	remove := func(name string) {
		t.Helper()
		if _, err := crawl.Remove(t.Context(), l, name); err != nil {
			t.Fatal(err)
		}
		if _, err := query.GC(t.Context(), l); err != nil {
			t.Fatal(err)
		}
	}
	before, old := count(), l.Current()
	// gc deletes the files it replaces, so their bytes are read first.
	saved := map[string][]byte{}
	keep := func(f string) {
		b, err := os.ReadFile(filepath.Join(s.Dir, f))
		if err != nil {
			t.Fatal(err)
		}
		saved[f] = b
	}
	for _, table := range old.Derived() {
		for _, f := range old.Files(table) {
			keep(f)
		}
	}
	for key, f := range old.Seen {
		if kind, _, _ := lake.ParseSeenKey(key); kind == lake.SeenFunction {
			keep(f)
		}
	}
	remove("gone")
	after := count()
	if after >= before {
		t.Fatalf("function rows after gc: %d, before %d", after, before)
	}

	// Put the function rows and their index back as they were: what a gc that did not
	// rewrite them left.
	r, err := l.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	change := lake.ManifestChange{Replace: old.Derived(), Seen: map[string]string{}}
	copyFile := func(from, to string) {
		t.Helper()
		to = filepath.Join(s.Dir, to)
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(to, saved[from], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range old.Derived() {
		for _, f := range old.Files(table) {
			name, err := r.Table(table)
			if err != nil {
				t.Fatal(err)
			}
			copyFile(f, name)
		}
	}
	for key, f := range old.Seen {
		if kind, _, _ := lake.ParseSeenKey(key); kind != lake.SeenFunction {
			continue
		}
		name, err := r.Seen(key)
		if err != nil {
			t.Fatal(err)
		}
		copyFile(f, name)
		change.Seen[key] = name
	}
	if err := r.Publish(t.Context(), change); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != before {
		t.Fatalf("function rows put back: %d, want %d", got, before)
	}

	// No repository is marked removed now, as after the older gc: a plain gc takes them out.
	c, err := query.GC(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	if got := count(); got != after || len(c.Repos) != 0 || len(c.Tables) == 0 {
		t.Fatalf("a gc with nothing removed: %d function rows, want %d; %+v", got, after, c)
	}
	seq := l.Current().Seq
	if c, err = query.GC(t.Context(), l); err != nil || len(c.Tables) != 0 || l.Current().Seq != seq {
		t.Fatalf("the next gc: %+v, %v, manifest %d after %d", c, err, l.Current().Seq, seq)
	}
	remove("other")
	if got := count(); got != after {
		t.Fatalf("function rows after the next gc: %d, want %d", got, after)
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
