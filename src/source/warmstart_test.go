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
