package cas

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/internal/digest"
)

func sumOf(b []byte) string { return digest.Hex(digest.Full, b) }

func open(t *testing.T, max int64) *Store {
	t.Helper()
	s, err := Open(t.TempDir(), Options{MaxBytes: max})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func put(t *testing.T, s *Store, body []byte) string {
	t.Helper()
	d, n, err := s.Put(t.Context(), bytes.NewReader(body))
	if err != nil || n != int64(len(body)) {
		t.Fatalf("put: %d %v", n, err)
	}
	return d
}

// A blob goes in, comes out under its sha256, and a second put of the same bytes is a
// duplicate, not a second file.
func TestRoundTrip(t *testing.T) {
	s := open(t, 0)
	body := []byte("compiled object")
	d := put(t, s, body)
	if d != sumOf(body) {
		t.Fatalf("digest %s", d)
	}
	rc, n, err := s.Get(t.Context(), d)
	if err != nil || n != int64(len(body)) {
		t.Fatalf("get: %d %v", n, err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if !bytes.Equal(got, body) {
		t.Fatalf("body %q", got)
	}
	put(t, s, body)
	if st := s.Stats(); st.Hits != 1 || st.Dups != 1 || st.Blobs != 1 || st.Bytes != int64(len(body)) {
		t.Fatalf("stats %+v", st)
	}
	if miss, _ := s.Has(t.Context(), []string{d, sumOf([]byte("other"))}); len(miss) != 1 || miss[0] != sumOf([]byte("other")) {
		t.Fatalf("has: %v", miss)
	}
	// A new Store on the same directory sees the blob.
	s2, err := Open(s.dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s2.Path(t.Context(), d); err != nil {
		t.Fatalf("reopen: %v", err)
	}
}

// A blob changed on disk is a miss, is removed, and a put of the right bytes rebuilds it.
func TestTamperedBodyIsAMissAndRebuilt(t *testing.T) {
	s := open(t, 0)
	body := []byte("good object")
	d := put(t, s, body)
	if err := os.WriteFile(s.blobPath(d), []byte("evil object"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Get(t.Context(), d); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("tampered blob was served: %v", err)
	}
	if _, err := os.Stat(s.blobPath(d)); err == nil {
		t.Fatal("corrupt blob left on disk")
	}
	if st := s.Stats(); st.Corrupt != 1 || st.Misses != 1 || st.Blobs != 0 || st.Bytes != 0 {
		t.Fatalf("stats %+v", st)
	}
	if _, _, err := s.Get(t.Context(), d); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second get: %v", err)
	}
	put(t, s, body)
	if _, _, err := s.Get(t.Context(), d); err != nil {
		t.Fatalf("rebuilt blob: %v", err)
	}
}

// A truncated or emptied file is as bad as a changed one.
func TestTruncatedBlobIsAMiss(t *testing.T) {
	s := open(t, 0)
	d := put(t, s, []byte("some bytes"))
	if err := os.Truncate(s.blobPath(d), 3); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Path(t.Context(), d); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated: %v", err)
	}
}

func TestPutVerifiedRefusesWrongDigest(t *testing.T) {
	s := open(t, 0)
	if _, err := s.PutVerified(t.Context(), sumOf([]byte("other")), strings.NewReader("body")); !errors.Is(err, ErrMismatch) {
		t.Fatalf("wrong digest accepted: %v", err)
	}
	if _, err := s.PutVerified(t.Context(), "nope", strings.NewReader("body")); !errors.Is(err, ErrBadDigest) {
		t.Fatalf("bad digest: %v", err)
	}
	if st := s.Stats(); st.Blobs != 0 {
		t.Fatalf("a refused put left a blob: %+v", st)
	}
	if ents, _ := os.ReadDir(s.tmp()); len(ents) != 0 {
		t.Fatalf("a refused put left a temp file: %v", ents)
	}
	if _, err := s.PutVerified(t.Context(), sumOf([]byte("body")), strings.NewReader("body")); err != nil {
		t.Fatal(err)
	}
}

// A key is written once: a second, different digest is a conflict and the first stays; a
// binding whose blob is gone is replaced; a lookup of a bad file is a miss.
func TestBindingIsWriteOnce(t *testing.T) {
	s := open(t, 0)
	ctx := t.Context()
	key := sumOf([]byte("action"))
	a, b := put(t, s, []byte("output a")), put(t, s, []byte("output b"))
	if err := s.Bind(ctx, key, a); err != nil {
		t.Fatal(err)
	}
	if err := s.Bind(ctx, key, a); err != nil {
		t.Fatalf("same digest again: %v", err)
	}
	if err := s.Bind(ctx, key, b); !errors.Is(err, ErrConflict) {
		t.Fatalf("second digest: %v", err)
	}
	if got, err := s.Lookup(ctx, key); err != nil || got != a {
		t.Fatalf("lookup %s %v, want the first binding", got, err)
	}
	if st := s.Stats(); st.Conflicts != 1 {
		t.Fatalf("stats %+v", st)
	}
	if err := s.Bind(ctx, key, sumOf([]byte("not stored"))); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bind to a missing blob: %v", err)
	}
	// The first blob goes away: the binding is a miss and the key can be bound again.
	_ = os.Remove(s.blobPath(a))
	if _, err := s.Lookup(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("binding to a missing blob: %v", err)
	}
	if err := s.Bind(ctx, key, b); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Lookup(ctx, key); got != b {
		t.Fatalf("rebound to %s", got)
	}
	// A garbled binding file is a miss.
	if err := os.WriteFile(s.bindPath(key), []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Lookup(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("garbled binding: %v", err)
	}
}

// Past the cap the least recently used blob goes first; a read refreshes a blob; a
// pinned blob stays; a binding to an evicted blob is a miss.
func TestEvictionKeepsTheCap(t *testing.T) {
	ctx := context.Background()
	blob := func(c byte) []byte { return bytes.Repeat([]byte{c}, 100) }
	s := open(t, 250) // two blobs fit, three do not
	a, b := put(t, s, blob('a')), put(t, s, blob('b'))
	key := sumOf([]byte("act"))
	if err := s.Bind(ctx, key, a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Path(ctx, a); err != nil { // a is now more recent than b
		t.Fatal(err)
	}
	c := put(t, s, blob('c'))
	if miss, _ := s.Has(ctx, []string{a, b, c}); len(miss) != 1 || miss[0] != b {
		t.Fatalf("missing %v, want only b", miss)
	}
	if st := s.Stats(); st.Evictions != 1 || st.Bytes != 200 || st.Blobs != 2 {
		t.Fatalf("stats %+v", st)
	}
	// Pin a: the next puts evict others, never a.
	release := s.Pin(a)
	put(t, s, blob('d'))
	put(t, s, blob('e'))
	if miss, _ := s.Has(ctx, []string{a}); len(miss) != 0 {
		t.Fatal("a pinned blob was evicted")
	}
	release()
	put(t, s, blob('f'))
	put(t, s, blob('g'))
	if miss, _ := s.Has(ctx, []string{a}); len(miss) != 1 {
		t.Fatal("an unpinned old blob was kept")
	}
	if _, err := s.Lookup(ctx, key); !errors.Is(err, ErrNotFound) {
		t.Fatalf("binding to an evicted blob: %v", err)
	}
	if st := s.Stats(); st.Bytes > 250 {
		t.Fatalf("over the cap: %+v", st)
	}
	// PutPinned survives a cap smaller than the blob itself until released.
	tiny := open(t, 10)
	d, _, rel, err := tiny.PutPinned(ctx, "", bytes.NewReader(blob('x')))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := tiny.Path(ctx, d); err != nil {
		t.Fatalf("pinned put was evicted: %v", err)
	}
	rel()
	if miss, _ := tiny.Has(ctx, []string{d}); len(miss) != 1 {
		t.Fatal("released over-cap blob was kept")
	}
}

// Open drops stale temp files and bindings with no blob, indexes the blobs by file
// time and evicts down to a smaller cap.
func TestOpenRecovers(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	a, b := put(t, s, bytes.Repeat([]byte("a"), 100)), put(t, s, bytes.Repeat([]byte("b"), 100))
	k1, k2 := sumOf([]byte("k1")), sumOf([]byte("k2"))
	if err := s.Bind(ctx, k1, a); err != nil {
		t.Fatal(err)
	}
	if err := s.Bind(ctx, k2, b); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/tmp/w-crash", []byte("half"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Path(ctx, a); err != nil { // a is the most recent now
		t.Fatal(err)
	}
	s2, err := Open(dir, Options{MaxBytes: 150})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir + "/tmp/w-crash"); err == nil {
		t.Error("a stale temp file survived Open")
	}
	if miss, _ := s2.Has(ctx, []string{a, b}); len(miss) != 1 || miss[0] != b {
		t.Fatalf("missing %v, want only b", miss)
	}
	if _, err := s2.Lookup(ctx, k2); !errors.Is(err, ErrNotFound) {
		t.Errorf("binding to an evicted blob: %v", err)
	}
	if got, err := s2.Lookup(ctx, k1); err != nil || got != a {
		t.Errorf("k1: %s %v", got, err)
	}
}

// Many goroutines put and get the same and different blobs at once under a tight cap:
// no wrong answer, no torn file, the counters add up. Run with -race.
func TestConcurrentGetsAndPuts(t *testing.T) {
	s := open(t, 4000)
	ctx := t.Context()
	const workers, rounds, kinds = 16, 40, 12
	bodyOf := func(i int) []byte { return bytes.Repeat([]byte(fmt.Sprintf("blob-%02d;", i)), 50) }
	var wg sync.WaitGroup
	errs := make(chan error, workers*rounds)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for r := 0; r < rounds; r++ {
				i := (w + r) % kinds
				body := bodyOf(i)
				d, _, rel, err := s.PutPinned(ctx, sumOf(body), bytes.NewReader(body))
				if err != nil {
					errs <- err
					return
				}
				rc, _, err := s.Get(ctx, d)
				if err != nil {
					errs <- fmt.Errorf("pinned blob %d: %w", i, err)
					rel()
					return
				}
				got, _ := io.ReadAll(rc)
				_ = rc.Close()
				if !bytes.Equal(got, body) {
					errs <- fmt.Errorf("blob %d: wrong bytes", i)
				}
				key := sumOf([]byte{byte(i)})
				if err := s.Bind(ctx, key, d); err != nil && !errors.Is(err, ErrConflict) {
					errs <- err
				}
				if got, err := s.Lookup(ctx, key); err == nil && got != d {
					errs <- fmt.Errorf("key %d bound to a foreign digest", i)
				}
				rel()
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	st := s.Stats()
	if st.Corrupt != 0 || st.Bytes > 4000 {
		t.Fatalf("stats %+v", st)
	}
	if ents, _ := os.ReadDir(s.tmp()); len(ents) != 0 {
		t.Fatalf("temp files left: %d", len(ents))
	}
}

func TestBadDigests(t *testing.T) {
	s := open(t, 0)
	for _, bad := range []string{"", "abc", strings.Repeat("A", 64), strings.Repeat("g", 64), strings.Repeat("a", 65)} {
		if Valid(bad) {
			t.Errorf("%q valid", bad)
		}
		if _, _, err := s.Get(t.Context(), bad); !errors.Is(err, ErrBadDigest) {
			t.Errorf("get %q: %v", bad, err)
		}
	}
}

func TestCanceledContext(t *testing.T) {
	s := open(t, 0)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := s.Put(ctx, strings.NewReader("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("put: %v", err)
	}
}
