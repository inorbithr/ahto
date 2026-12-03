package source

import (
	"errors"
	"testing"
	"time"

	"github.com/rs/zerolog"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/perf"
	"github.com/inorbithr/ahto/src/query"
)

// The background step the warm-up starts builds the head file index: after state.indexed
// closes, a read with a path and no repository takes it and runs no tree walk. (The answers
// equal the walk's in TestResolveHeadsBatchedAndIndexed.)
func TestBackgroundHeadIndex(t *testing.T) {
	f := serve(t, fixture(t))
	srv, err := New(f.s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	srv.Start()
	st := srv.peek()
	select {
	case <-st.indexed:
	case <-time.After(time.Minute):
		t.Fatal("the head index was not built within a minute")
	}
	rec := perf.NewRecorder()
	req := &sourcev1.GetFileRequest{Path: fixturePaths[0], StartLine: 1, EndLine: 3}
	if _, err := srv.GetFile(perf.WithRecorder(t.Context(), rec), req); err != nil {
		t.Fatal(err)
	}
	for _, r := range rec.Records() {
		if r.Name == "file.lookup" || r.Name == "entries.tree" {
			t.Fatalf("a read after the head index ran %s", r.Name)
		}
	}
}

// Replacing the state while the background step is starting or running ends it: the
// state retires and indexed closes, so no waiter hangs.
func TestRetireDuringHeadIndex(t *testing.T) {
	f := serve(t, fixture(t))
	srv, err := New(f.s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	st := srv.peek()
	repos := make([]*query.Repo, 0, len(st.live))
	for _, row := range st.live {
		r, err := st.engine.Repo(row)
		if err != nil {
			t.Fatal(err)
		}
		repos = append(repos, r)
	}
	st.users.Add(1)
	go srv.indexHeads(st, repos)
	srv.swap(&state{err: errors.New("replaced"), gone: make(chan struct{})}) // mid-build
	select {
	case <-st.indexed:
	case <-time.After(time.Minute):
		t.Fatal("indexed is still open after the state was replaced and retired")
	}
}

// A read that comes before the background step builds the head index itself and shares the
// build (Server.buildHeadIndex): it runs no tree walk, and the step after it finds the work done.
func TestReadBuildsHeadIndex(t *testing.T) {
	f := serve(t, fixture(t))
	srv, err := New(f.s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	if err := srv.refresh(t.Context()); err != nil { // no Start: no warm-up has run
		t.Fatal(err)
	}
	st := srv.peek()
	rec := perf.NewRecorder()
	req := &sourcev1.GetFileRequest{Path: fixturePaths[0], StartLine: 1, EndLine: 3}
	if _, err := srv.GetFile(perf.WithRecorder(t.Context(), rec), req); err != nil {
		t.Fatal(err)
	}
	if !st.headIdxDone.Load() {
		t.Fatal("the read did not build the head index")
	}
	for _, r := range rec.Records() {
		if r.Name == "holders.part" || r.Name == "entries.tree" {
			t.Fatalf("a read walked the tree (%s) instead of building the index", r.Name)
		}
	}
}
