package query

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// A Repo keeps Head, the tree of a commit and whether tree_files has a tree, so the
// agent tools do not ask DuckDB the same thing before every query; an error is never
// kept, so a lookup that failed once is asked again (atlas/rfc/0042).
func TestRepoKeepsLookups(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "one\n", "one")
	tip := git.OID(strings.TrimSpace(gittest.Commit(t, src, "d/b.txt", "two\n", "two")))
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Derive(t.Context(), l); err != nil {
		t.Fatal(err)
	}
	e, err := Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	r, err := e.Repo(lake.RepositoryRow{RepoID: res.RepoID, DisplayName: res.Repository})
	if err != nil {
		t.Fatal(err)
	}

	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if o, err := r.Head(gone, "commit"); err == nil {
		t.Fatalf("Head on a cancelled context answered %s", o)
	}
	if _, ok := r.heads.Get("commit"); ok {
		t.Fatal("Head kept the answer of a lookup that failed")
	}
	if o, err := r.Head(t.Context(), "commit"); err != nil || o != tip {
		t.Fatalf("Head after a failed lookup = %s, %v; want %s", o, err, tip)
	}
	if o, ok := r.heads.Get("commit"); !ok || o != tip {
		t.Errorf("Head did not keep %s: %s %v", tip, o, ok)
	}
	if o, err := r.Head(gone, "commit"); err != nil || o != tip {
		t.Errorf("Head did not answer from what it keeps: %s, %v", o, err)
	}

	tree, err := r.commitTree(t.Context(), tip)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSpace(gittest.Git(t, src, "rev-parse", "HEAD^{tree}")); tree != want {
		t.Fatalf("commitTree = %s, want %s", tree, want)
	}
	if got, err := r.commitTree(gone, tip); err != nil || got != tree {
		t.Errorf("commitTree did not answer from what it keeps: %s, %v", got, err)
	}
	missing := git.OID(strings.Repeat("0", len(tip)))
	if _, err := r.commitTree(t.Context(), missing); err == nil {
		t.Error("commitTree of a commit the lake lacks answered")
	}
	if _, ok := r.trees.Get(string(missing)); ok {
		t.Error("commitTree kept a commit the lake lacks")
	}

	if _, _, err := r.filesIn(gone, tree); err == nil {
		t.Fatal("filesIn on a cancelled context answered")
	}
	if _, ok := r.hasFiles.Get(tree); ok {
		t.Fatal("filesIn kept the answer of a lookup that failed")
	}
	if q, _, err := r.filesIn(t.Context(), tree); err != nil || !strings.HasPrefix(q, "tree_files") {
		t.Fatalf("filesIn at the head tree = %q, %v; want tree_files", q, err)
	}
	if has, ok := r.hasFiles.Get(tree); !ok || !has {
		t.Errorf("filesIn did not keep that tree_files has the head tree: %v %v", has, ok)
	}
}
