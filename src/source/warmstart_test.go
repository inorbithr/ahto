package source

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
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
