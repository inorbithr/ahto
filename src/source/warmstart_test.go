package source

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// A question before Start opens the lake (the never_share list asks for the repositories), and Start
// then finds no newer manifest. The state that serves is warmed all the same: its heads load, readyz
// waits for them, and the index of who uses a name is built.
func TestStartWarmsAStateThatIsOpenAlready(t *testing.T) {
	w := fixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	list, err := srv.ListRepositories(t.Context(), &sourcev1.ListRepositoriesRequest{})
	if err != nil || len(list.GetRepositories()) != 1 {
		t.Fatal(list, err)
	}
	st := srv.peek()
	hold := make(chan struct{})
	st.headIdx <- struct{}{} // the indexes wait, so the test sees the server before them
	go func() { <-hold; <-st.headIdx }()
	srv.StartReader()
	if srv.peek() != st {
		t.Fatal("Start opened another state: the test shows nothing")
	}
	select {
	case <-srv.Warmed():
	case <-time.After(30 * time.Second):
		t.Fatal("the heads of the state that was open before Start are not loaded")
	}
	if got := srv.Loading(); got != "" {
		t.Errorf("warmed and still %q", got)
	}
	close(hold)
	r := st.repos[list.GetRepositories()[0].GetId()]
	head, err := r.Head(t.Context(), "commit")
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(30 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, ok := r.HeadUses(head, query.UseCalls, "main"); ok {
			return
		}
		if time.Now().After(end) {
			t.Fatal("the index of who uses a name is not built")
		}
	}
}

// The pages and the security analyses of a start wait for the heads. Before, they asked at once, were told
// "still reading", and were not warmed until the next manifest.
func TestWarmUpOfAStartWaitsForTheHeads(t *testing.T) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, fixture(t))
	srv, err := New(s, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if _, err := srv.ListRepositories(t.Context(), &sourcev1.ListRepositoriesRequest{}); err != nil {
		t.Fatal(err)
	}
	st := srv.peek()
	srv.mu.Lock()
	srv.beginWarm(st) // as Start does, with the heads held back
	srv.warming.Store(true)
	srv.mu.Unlock()
	done := make(chan struct{})
	go func() { defer close(done); srv.warm(st) }()
	select {
	case <-done:
		t.Error("the warm-up was over before a head was read")
	case <-time.After(200 * time.Millisecond):
	}
	srv.warmHeads(st)
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the warm-up does not end")
	}
	for id, r := range st.repos {
		for what, key := range map[string]string{
			"page":              "page\x00" + id + "\x00" + r.Snapshot,
			"security analysis": "warm\x00" + id + "\x00" + r.Snapshot + "\x00" + st.feeds,
		} {
			if _, ok := srv.kept.get(key); !ok {
				t.Errorf("the %s of %s is not warmed", what, r.Row.DisplayName)
			}
		}
	}
}

// openToWarm is a server with one parsed repository whose state is open and not warmed yet, its log, and
// the key its security work is kept under.
func openToWarm(t *testing.T) (srv *Server, w string, s lake.Settings, logs *lockedBuffer, security func(*state) bool) {
	t.Helper()
	w = fixture(t)
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlParsed(t, s, w)
	logs = &lockedBuffer{}
	srv, err := New(s, "test", zerolog.New(logs).Level(zerolog.DebugLevel))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	srv.usesFirst = time.Minute
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	return srv, w, s, logs, func(st *state) bool {
		for id, r := range st.repos {
			if _, ok := srv.kept.get("warm\x00" + id + "\x00" + r.Snapshot + "\x00" + st.feeds); !ok {
				return false
			}
		}
		return true
	}
}

// nextState opens the lake's new manifest and serves it, as refresh does, without the warm-up.
func nextState(t *testing.T, srv *Server, before func(*state)) *state {
	t.Helper()
	srv.load.Lock()
	defer srv.load.Unlock()
	st, err := srv.open(t.Context())
	if err != nil || st == nil {
		t.Fatal("no new state", err)
	}
	before(st)
	srv.swap(st)
	return st
}

// warmFromNow starts the warm-up of st with the whole limit before it: the stats and the pages, which come first, are
// there already. A busy machine would use the limit up on them.
func warmFromNow(srv *Server, st *state) {
	for id := range st.repos {
		srv.repoStats(srv.ctx, st, id)
		srv.warmPage(st, id)
	}
	srv.warmedAt = time.Now()
	go srv.warm(st)
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal(what)
		}
	}
}

// The security work of a start comes after the uses index: it took the heavy slot first, and every question
// about a symbol read whole tables for 2 to 3 s more (2026-12-30).
func TestSecurityWaitsForTheHeadUses(t *testing.T) {
	srv, w, s, logs, security := openToWarm(t)
	st := srv.peek()
	st.headIdx <- struct{}{} // the head files, and so the uses index, wait
	srv.StartReader()
	eventually(t, "the pages are not warmed", func() bool {
		for id, r := range st.repos {
			if _, ok := srv.kept.get("page\x00" + id + "\x00" + r.Snapshot); !ok {
				return false
			}
		}
		return true
	})
	time.Sleep(300 * time.Millisecond)
	if security(st) {
		t.Error("the security work ran before the uses index was built")
	}
	<-st.headIdx
	eventually(t, "the security work did not run", func() bool { return security(st) })
	if l := logs.String(); strings.Index(l, "head uses warm-up") > strings.Index(l, "security warmed") {
		t.Errorf("the security work ran before the uses index:\n%s", l)
	}

	// A state that takes the index over does not wait: nothing closes symbols of this one.
	gittest.Commit(t, w, "new.txt", "new\n", "new")
	crawlParsed(t, s, w)
	srv.load.Lock()
	next, err := srv.open(t.Context())
	srv.load.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if next == nil {
		if next = srv.peek(); next == st {
			t.Fatal("the crawl made no new state")
		}
	} else {
		defer next.retire()
	}
	passed := make(chan bool, 1)
	go func() { passed <- srv.waitSymbols(next) }()
	select {
	case ok := <-passed:
		if !ok {
			t.Error("a state with the index was taken for a replaced one")
		}
	case <-time.After(10 * time.Second):
		close(next.gone)
		t.Error("the security work waits although the index was carried over")
	}
}

// The security work runs also when the uses index cannot be built, and nothing waits for a state whose
// index is never started.
func TestSecurityRunsWithoutTheHeadUses(t *testing.T) {
	srv, _, _, logs, _ := openToWarm(t)
	st := srv.peek()
	srv.warming.Store(true)
	srv.warmDone(nil)     // the heads are ready: the wait counts from here
	_ = st.engine.Close() // every read fails
	st.users.Add(1)
	srv.warmHeads(st)
	done := make(chan struct{})
	go func() { defer close(done); srv.warm(st) }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("the warm-up waits for an index that failed")
	}
	if l := logs.String(); !strings.Contains(l, "security after the head uses") || !strings.Contains(l, "security warmed") {
		t.Errorf("the security work did not wait, or did not start after it:\n%s", l)
	}

	srv, _, _, _, _ = openToWarm(t)
	st = srv.peek()
	close(st.gone) // the heads stop before the index is started
	st.users.Add(1)
	srv.warmHeads(st)
	select {
	case <-st.symbols:
	default:
		t.Error("the index is not started, and what waits for it goes on waiting")
	}
	st.gone = make(chan struct{}) // Close closes it
}

// A newer manifest replaces a state whose security work still waits: the old one is retired, the new one does
// the work.
func TestSecurityWaitGivesWayToANewManifest(t *testing.T) {
	srv, w, s, _, security := openToWarm(t)
	old := srv.peek()
	srv.warming.Store(true)
	srv.warmDone(nil)
	done := make(chan struct{})
	go func() { defer close(done); srv.warm(old) }() // no warmHeads: nothing builds the index of old
	select {
	case <-done:
		t.Fatal("the warm-up did not wait for the uses index")
	case <-time.After(300 * time.Millisecond):
	}
	gittest.Commit(t, w, "new.txt", "new\n", "new")
	crawlParsed(t, s, w)
	if err := srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	for what, ch := range map[string]chan struct{}{"the old warm-up does not end": done, "the old state is not retired": old.retired} {
		select {
		case <-ch:
		case <-time.After(30 * time.Second):
			t.Fatal(what)
		}
	}
	if security(old) {
		t.Error("the old state did the security work")
	}
	eventually(t, "the new state did no security work", func() bool { return security(srv.peek()) })
}

// The wait has one end for the whole server. Manifests that come faster than the index is built never have one to
// take over, and without that end no state would do the security work.
func TestSecurityWaitEndsForManifestsFasterThanTheIndex(t *testing.T) {
	srv, w, s, logs, security := openToWarm(t)
	srv.usesFirst = 3 * time.Second
	srv.warming.Store(true)
	srv.warmDone(nil)
	for i := range 3 {
		gittest.Commit(t, w, "new.txt", strings.Repeat("new\n", i+1), "new")
		crawlParsed(t, s, w)
		// Its index is not built while it serves.
		st := nextState(t, srv, func(st *state) { st.headIdx <- struct{}{} })
		if i > 0 {
			go srv.warm(st)
		} else {
			warmFromNow(srv, st)
			time.Sleep(200 * time.Millisecond)
			if security(st) && time.Since(srv.warmedAt) < srv.usesFirst {
				t.Error("the first state did not wait")
			}
		}
		eventually(t, "a state did no security work after the limit", func() bool { return security(st) })
		select {
		case <-st.symbols:
			t.Error("the index was built: the test shows nothing")
		default:
		}
		defer func() { <-st.headIdx }()
	}
	if n := strings.Count(logs.String(), "security before the head uses"); n != 1 {
		t.Errorf("%d states waited up to the limit, want only the first", n)
	}
}

// A call that stays on the state before keeps the heads and the index of the new one from being read. The security
// work does not wait for that call beyond the limit.
func TestSecurityWaitEndsBesideALongCall(t *testing.T) {
	srv, w, s, logs, security := openToWarm(t)
	srv.usesFirst = 2 * time.Second
	srv.warming.Store(true)
	srv.warmDone(nil)
	_, release, err := srv.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	gittest.Commit(t, w, "new.txt", "new\n", "new")
	crawlParsed(t, s, w)
	st := nextState(t, srv, func(*state) {})
	warmFromNow(srv, st)
	eventually(t, "the security work waits for the call on the state before", func() bool { return security(st) })
	select {
	case <-st.symbols:
		t.Error("the index was built beside the call: the test shows nothing")
	default:
	}
	if !strings.Contains(logs.String(), "security before the head uses") {
		t.Error("the state did not wait up to the limit")
	}
}

// An index that takes longer than the limit does not hold the security work, and is still built.
func TestSecurityWaitEndsWhileTheIndexIsBuilt(t *testing.T) {
	srv, _, _, logs, security := openToWarm(t)
	st := srv.peek()
	srv.usesFirst = time.Second
	srv.warming.Store(true)
	srv.warmDone(nil)
	st.headIdx <- struct{}{}
	st.users.Add(1)
	go srv.indexHeads(st, st.reposOf())
	warmFromNow(srv, st)
	eventually(t, "the security work waits beyond the limit", func() bool { return security(st) })
	if l := logs.String(); !strings.Contains(l, "security before the head uses") || strings.Contains(l, "head uses warm-up") {
		t.Errorf("the security work did not wait up to the limit, or the index was built:\n%s", l)
	}
	<-st.headIdx
	select {
	case <-st.symbols:
	case <-time.After(30 * time.Second):
		t.Fatal("the index was given up")
	}
	for _, r := range st.reposOf() {
		if !r.UsesReady() {
			t.Error("the index is not built")
		}
	}
}

// What the security work waits for is over before the walk of the authors, which takes many seconds on a long history.
func TestSymbolsAreOverBeforeTheAuthors(t *testing.T) {
	srv, _, _, logs, _ := openToWarm(t)
	st := srv.peek()
	slot := func() chan func() {
		c := make(chan func(), 1)
		go func() {
			release, err := srv.acquireHeavy(context.Background())
			if err != nil {
				release = func() {}
			}
			c <- release
		}()
		return c
	}
	// The steps of indexHeads and this test take the slot in turns, so each step waits here once.
	release := <-slot()
	st.users.Add(1)
	go srv.indexHeads(st, st.reposOf())
	for over := false; !over; {
		time.Sleep(100 * time.Millisecond) // the next step waits for the slot
		next := slot()
		select {
		case <-st.symbols:
			over = true
		case <-time.After(100 * time.Millisecond):
		}
		if strings.Contains(logs.String(), "source: author warm-up") {
			t.Error("the security work waits for the authors too")
		}
		release()
		release = <-next
	}
	release()
}
