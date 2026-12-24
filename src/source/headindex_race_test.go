package source

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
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

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A new state's warm-up, which fills its engine's memory, waits for the state it replaces
// to close its engine, so the two engines do not both count against query_memory (#1089).
func TestWarmUpWaitsForOldEngine(t *testing.T) {
	f := serve(t, fixture(t))
	var logs lockedBuffer
	srv, err := New(f.s, "test", zerolog.New(&logs).Level(zerolog.DebugLevel))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Close() }()
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	old := srv.peek()
	old.at = "" // so the next open sees a changed manifest
	st, err := srv.open(t.Context())
	if err != nil || st == nil {
		t.Fatalf("open: %v %v", st, err)
	}
	old.users.Add(1) // a call in flight on the old state
	srv.warming.Store(true)
	srv.swap(st)
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(logs.String(), "warm-up") {
		t.Fatalf("the new engine warmed while the old one was open:\n%s", logs.String())
	}
	if old.retired == nil {
		t.Fatal("the old state has no retired channel")
	}
	old.users.Done()
	select {
	case <-old.retired:
	case <-time.After(time.Minute):
		t.Fatal("the old state did not retire")
	}
}

// The author and uses warm-ups of indexHeads take the heavy slot, so they never run beside a
// security warm or an index build (#1174): while the slot is held the head files are still
// built and indexed closes, and the uses index waits; when the slot frees it is built, before
// the author warm-ups (ADR 0061).
func TestIndexHeadsWaitsForHeavySlot(t *testing.T) {
	f := serve(t, fixture(t))
	var logs lockedBuffer
	srv, err := New(f.s, "test", zerolog.New(&logs).Level(zerolog.DebugLevel))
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
	release, err := srv.acquireHeavy(t.Context()) // a security warm or an index build runs
	if err != nil {
		t.Fatal(err)
	}
	held := true
	defer func() {
		if held {
			release()
		}
	}()
	st.users.Add(1)
	go srv.indexHeads(st, repos)
	select {
	case <-st.indexed:
	case <-time.After(time.Minute):
		t.Fatal("the head files wait for the heavy slot: a read would wait with them")
	}
	if !st.headIdxDone.Load() {
		t.Fatal("the head index was not built while the slot was held")
	}
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(logs.String(), "head uses warm-up") {
		t.Fatal("the uses warm-up ran while another heavy step held the slot")
	}
	held = false
	release()
	deadline := time.Now().Add(time.Minute)
	for !strings.Contains(logs.String(), "head uses warm-up") || !strings.Contains(logs.String(), "source: author warm-up") {
		if time.Now().After(deadline) {
			t.Fatal("the uses and author warm-ups did not run after the slot was freed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if l := logs.String(); strings.Index(l, "head uses warm-up") > strings.Index(l, "source: author warm-up") {
		t.Fatal("the uses index was built after the author warm-ups, so reads waited for them without it")
	}
}

func TestWithHeavyReleasesSlot(t *testing.T) {
	s := &Server{heavy: make(chan struct{}, 1)}
	free := func() bool {
		select {
		case s.heavy <- struct{}{}:
			<-s.heavy
			return true
		default:
			return false
		}
	}
	boom := errors.New("boom")
	if err := s.withHeavy(context.Background(), func() error {
		if free() {
			t.Error("slot not held while fn runs")
		}
		return boom
	}); !errors.Is(err, boom) || !free() {
		t.Fatalf("error path: err=%v free=%v", err, free())
	}
	func() {
		defer func() { _ = recover() }()
		_ = s.withHeavy(context.Background(), func() error { panic("x") })
	}()
	if !free() {
		t.Fatal("slot held after panic")
	}
	// A taken slot and a done ctx: fn never runs, the ctx error returns.
	s.heavy <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ran := false
	if err := s.withHeavy(ctx, func() error { ran = true; return nil }); !errors.Is(err, context.Canceled) || ran {
		t.Fatalf("ctx path: err=%v ran=%v", err, ran)
	}
}
