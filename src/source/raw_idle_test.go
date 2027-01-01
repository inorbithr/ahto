package source

import (
	"sync"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// TestHeldStreamClosesIdleAndReopens: a held cat-file stream is closed once it sits unused
// for heldIdle, never while a read uses it, and the next read opens a new one (#1182).
// Not parallel: it shortens the package's heldIdle.
func TestHeldStreamClosesIdleAndReopens(t *testing.T) {
	old := heldIdle
	heldIdle = 80 * time.Millisecond
	t.Cleanup(func() { heldIdle = old })
	r, dir, head := codeIndexFixture(t)
	oid := git.OID(gittest.Git(t, dir, "rev-parse", string(head)+":a.go"))
	srv := &Server{runner: r, ctx: t.Context()}
	b := &blobs{held: map[string]*heldStream{}}
	t.Cleanup(b.reset)
	read := func() {
		t.Helper()
		data, err := b.read(t.Context(), srv, "repo", dir, oid, 0)
		if err != nil || len(data) == 0 {
			t.Fatalf("read: %q, %v", data, err)
		}
	}
	state := func() *git.Stream {
		h := b.get("repo")
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.stream
	}
	read()
	first := state()
	if first == nil {
		t.Fatal("no stream is held after a read")
	}
	// Reads inside the timeout keep the stream, concurrent readers included.
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				read()
			}
		}()
	}
	wg.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for state() != nil {
		if time.Now().After(deadline) {
			t.Fatal("the idle stream was not closed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	read()
	if second := state(); second == nil || second == first {
		t.Fatalf("the next read did not open a new stream: %p then %p", first, second)
	}
}
