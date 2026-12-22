// Package cas is a local content-addressed store: a blob is kept under the sha256 of its
// bytes, written once, and every read hashes what it reads. Beside the blobs sits a small
// action cache that binds a key (a Go build's action ID) to the digest of its output.
//
// The store is a cache (RFC 0013): it may drop any blob to stay under its byte cap, and a
// caller must be able to rebuild what it asked for. A blob that fails its hash on read is
// removed and reported as a miss, never returned. The layout is
//
//	<dir>/cas/ab/<sha256>   blobs, fanned out by the first two hex digits
//	<dir>/ac/ab/<key>       bindings: the digest of the output, 64 hex digits
//	<dir>/tmp/              writes in flight; every file lands by rename
//
// Peer fetch, signed bindings and the remote tier are later phases of RFC 0013.
package cas

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/inorbithr/ahto/src/internal/digest"
	"github.com/inorbithr/ahto/src/internal/lru"
)

// DefaultMaxBytes is the byte cap when Options leaves it zero: 20 GiB, RFC 0013's
// starting value, not a measured one.
const DefaultMaxBytes int64 = 20 << 30

var (
	// ErrNotFound is a blob or binding the store does not hold.
	ErrNotFound = errors.New("cas: not found")
	// ErrCorrupt is a blob whose bytes no longer hash to its name. The store has removed it.
	ErrCorrupt = errors.New("cas: blob does not match its digest")
	// ErrMismatch is a put whose bytes do not hash to the digest the caller declared.
	ErrMismatch = errors.New("cas: bytes do not match the declared digest")
	// ErrConflict is a binding that disagrees with the live one; the first binding stays.
	ErrConflict = errors.New("cas: key is already bound to another digest")
	// ErrBadDigest is a digest or key that is not 64 lowercase hex digits.
	ErrBadDigest = errors.New("cas: not a sha256 hex digest")
)

// Options configure a Store.
type Options struct {
	// MaxBytes caps the bytes of blobs held; the least recently used are dropped past it.
	// Zero is DefaultMaxBytes.
	MaxBytes int64
}

// Stats are the counters a Store keeps; all but Bytes and Blobs only grow.
type Stats struct {
	Hits      int64 `json:"hits"`      // Get and Path that returned a verified blob
	Misses    int64 `json:"misses"`    // Get and Path that found nothing usable
	Puts      int64 `json:"puts"`      // blobs offered
	Dups      int64 `json:"dups"`      // puts of a blob already held
	Corrupt   int64 `json:"corrupt"`   // blobs that failed their hash on read and were removed
	Evictions int64 `json:"evictions"` // blobs dropped to stay under the cap
	Conflicts int64 `json:"conflicts"` // bindings refused because another one is live
	Bytes     int64 `json:"bytes"`     // bytes of blobs held now
	Blobs     int64 `json:"blobs"`     // blobs held now
}

// Store is a directory of blobs and bindings. It is safe for concurrent use.
type Store struct {
	dir string
	max int64

	mu    sync.Mutex
	index *lru.Cache[int64] // digest -> size; the recency order the eviction follows
	bytes int64
	blobs int64
	pins  map[string]int

	hits, misses, puts, dups, corrupt, evictions, conflicts atomic.Int64
}

// Valid reports whether s is a sha256 as 64 lowercase hex digits, the form of every
// digest and key the store takes.
func Valid(s string) bool {
	if len(s) != 2*digest.Full {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Open makes the store directory if needed, clears writes a crash left in tmp, indexes
// the blobs by file time (a hit refreshes it, so the order survives a restart), drops the
// bindings whose blob is gone and evicts down to the cap.
func Open(dir string, o Options) (*Store, error) {
	if o.MaxBytes <= 0 {
		o.MaxBytes = DefaultMaxBytes
	}
	for _, d := range []string{"cas", "ac", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o750); err != nil {
			return nil, fmt.Errorf("cas: %w", err)
		}
	}
	s := &Store{dir: dir, max: o.MaxBytes, index: lru.New[int64](math.MaxInt), pins: map[string]int{}}
	if ents, err := os.ReadDir(s.tmp()); err == nil {
		for _, e := range ents {
			_ = os.Remove(filepath.Join(s.tmp(), e.Name()))
		}
	}
	type blob struct {
		digest string
		size   int64
		mod    time.Time
	}
	var blobs []blob
	err := eachFile(filepath.Join(dir, "cas"), func(_, name string, info fs.FileInfo) {
		if Valid(name) {
			blobs = append(blobs, blob{name, info.Size(), info.ModTime()})
		}
	})
	if err != nil {
		return nil, fmt.Errorf("cas: %w", err)
	}
	sort.Slice(blobs, func(i, j int) bool { return blobs[i].mod.Before(blobs[j].mod) })
	for _, b := range blobs {
		s.index.Add(b.digest, b.size)
		s.bytes += b.size
		s.blobs++
	}
	s.dropOrphanBindings()
	s.mu.Lock()
	s.evictLocked()
	s.mu.Unlock()
	return s, nil
}

func (s *Store) tmp() string { return filepath.Join(s.dir, "tmp") }

func (s *Store) blobPath(d string) string { return filepath.Join(s.dir, "cas", d[:2], d) }

func (s *Store) bindPath(k string) string { return filepath.Join(s.dir, "ac", k[:2], k) }

// Put reads r to its end, keeps the bytes under their sha256 and returns the digest and
// size. A blob already held is not written again.
func (s *Store) Put(ctx context.Context, r io.Reader) (string, int64, error) {
	d, n, _, err := s.put(ctx, r, "", false)
	return d, n, err
}

// PutPinned is Put that also pins the blob before the store can evict it, so a caller
// that hands out its path (GOCACHEPROG) never loses it to the next put. release unpins.
func (s *Store) PutPinned(ctx context.Context, want string, r io.Reader) (d string, n int64, release func(), err error) {
	if want != "" && !Valid(want) {
		return "", 0, nil, ErrBadDigest
	}
	return s.put(ctx, r, want, true)
}

// PutVerified is Put for bytes that must hash to want: a mismatch writes nothing and
// returns ErrMismatch.
func (s *Store) PutVerified(ctx context.Context, want string, r io.Reader) (int64, error) {
	if !Valid(want) {
		return 0, ErrBadDigest
	}
	_, n, _, err := s.put(ctx, r, want, false)
	return n, err
}

func (s *Store) put(ctx context.Context, r io.Reader, want string, pin bool) (string, int64, func(), error) {
	if err := ctx.Err(); err != nil {
		return "", 0, nil, err
	}
	f, err := os.CreateTemp(s.tmp(), "w-*")
	if err != nil {
		return "", 0, nil, fmt.Errorf("cas: %w", err)
	}
	defer func() { _ = os.Remove(f.Name()) }() // a no-op once renamed
	d, n, err := digest.Reader(io.TeeReader(&ctxReader{ctx, r}, f))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", n, nil, fmt.Errorf("cas: write: %w", err)
	}
	if want != "" && d != want {
		return "", n, nil, fmt.Errorf("%w: got %s, declared %s", ErrMismatch, d, want)
	}
	s.puts.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, held := s.index.Peek(d); held {
		if _, err := os.Stat(s.blobPath(d)); err == nil {
			s.dups.Add(1)
			s.touchLocked(d)
			return d, n, s.pinLocked(d, pin), nil
		}
		s.forgetLocked(d) // indexed but gone from disk: write it again
	}
	dst := s.blobPath(d)
	if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
		return "", n, nil, fmt.Errorf("cas: %w", err)
	}
	if err := os.Rename(f.Name(), dst); err != nil {
		return "", n, nil, fmt.Errorf("cas: %w", err)
	}
	s.index.Add(d, n)
	s.bytes += n
	s.blobs++
	rel := s.pinLocked(d, pin)
	s.evictLocked()
	return d, n, rel, nil
}

// Path is the file holding the blob d, after its bytes were read and hashed. The file is
// never changed in place, only replaced by an identical one or removed by eviction (see
// Pin). A blob that fails its hash is removed and reported as ErrCorrupt.
func (s *Store) Path(ctx context.Context, d string) (string, int64, error) {
	rc, n, err := s.Get(ctx, d)
	if err != nil {
		return "", 0, err
	}
	_ = rc.Close()
	return s.blobPath(d), n, nil
}

// File is the path blob d has in the store, with no check that it is there or intact. It
// is for a caller that just put the blob and holds its pin; Path is the checked form.
func (s *Store) File(d string) string { return s.blobPath(d) }

// Get opens the blob d. The bytes were hashed first, on the same open file, so what the
// reader yields is what the digest names. ErrNotFound and ErrCorrupt are misses.
func (s *Store) Get(ctx context.Context, d string) (io.ReadCloser, int64, error) {
	if !Valid(d) {
		return nil, 0, ErrBadDigest
	}
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	f, err := os.Open(s.blobPath(d))
	if err != nil {
		s.misses.Add(1)
		s.mu.Lock()
		s.forgetLocked(d)
		s.mu.Unlock()
		return nil, 0, ErrNotFound
	}
	got, n, err := digest.Reader(&ctxReader{ctx, f})
	if err == nil && got != d {
		err = ErrCorrupt
	}
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = f.Close()
		s.misses.Add(1)
		if errors.Is(err, ErrCorrupt) {
			s.corrupt.Add(1)
			s.mu.Lock()
			_ = os.Remove(s.blobPath(d))
			s.forgetLocked(d)
			s.mu.Unlock()
		}
		return nil, 0, err
	}
	s.hits.Add(1)
	s.mu.Lock()
	s.touchLocked(d)
	s.mu.Unlock()
	return f, n, nil
}

// Remove deletes blob d, for a caller that keeps the blob as state, not as a cache
// (the artifact blobs: they are held with MaxBytes at its largest, so nothing is evicted, and
// the retention sweep removes what no version names). A pinned blob stays; it reports whether
// the blob is gone.
func (s *Store) Remove(d string) bool {
	if !Valid(d) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pins[d] > 0 {
		return false
	}
	err := os.Remove(s.blobPath(d))
	s.forgetLocked(d)
	return err == nil || errors.Is(err, fs.ErrNotExist)
}

// Has returns the digests of ds that are not in the store, in order. It checks that the
// file exists; Get and Path do the hashing.
func (s *Store) Has(ctx context.Context, ds []string) ([]string, error) {
	var missing []string
	for _, d := range ds {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !Valid(d) {
			return nil, ErrBadDigest
		}
		if _, err := os.Stat(s.blobPath(d)); err != nil {
			missing = append(missing, d)
		}
	}
	return missing, nil
}

// Bind records that key's output is the blob d. A key is written once: while its blob is
// held, a binding to another digest is refused with ErrConflict and counted, and the
// first one stays. Binding the same digest again is a no-op. A binding whose blob was
// evicted or removed is replaced. The blob must be in the store.
func (s *Store) Bind(ctx context.Context, key, d string) error {
	if !Valid(key) || !Valid(d) {
		return ErrBadDigest
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Stat(s.blobPath(d)); err != nil {
		return fmt.Errorf("%w: blob %s", ErrNotFound, d)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, err := s.readBinding(key); err == nil {
		if cur == d {
			return nil
		}
		if _, err := os.Stat(s.blobPath(cur)); err == nil {
			s.conflicts.Add(1)
			return fmt.Errorf("%w: %s", ErrConflict, key)
		}
	}
	return s.writeFile(s.bindPath(key), []byte(d))
}

// Lookup is the digest key is bound to. A binding that is unreadable, malformed or whose
// blob is gone is removed and is ErrNotFound: a binding never outlives its blob as an answer.
func (s *Store) Lookup(ctx context.Context, key string) (string, error) {
	if !Valid(key) {
		return "", ErrBadDigest
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.readBinding(key)
	if err == nil {
		if _, serr := os.Stat(s.blobPath(d)); serr == nil {
			return d, nil
		}
	}
	_ = os.Remove(s.bindPath(key))
	return "", ErrNotFound
}

func (s *Store) readBinding(key string) (string, error) {
	b, err := os.ReadFile(s.bindPath(key))
	if err != nil {
		return "", err
	}
	if d := string(b); Valid(d) {
		return d, nil
	}
	return "", ErrBadDigest
}

// writeFile lands data at path by temp file and rename.
func (s *Store) writeFile(path string, data []byte) error {
	f, err := os.CreateTemp(s.tmp(), "w-*")
	if err != nil {
		return fmt.Errorf("cas: %w", err)
	}
	_, werr := f.Write(data)
	if cerr := f.Close(); werr != nil || cerr != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("cas: write %s: %w", filepath.Base(path), errors.Join(werr, cerr))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("cas: %w", err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("cas: %w", err)
	}
	return nil
}

// Pin keeps blob d from eviction until the returned func is called, for a caller that
// handed out its path (GOCACHEPROG: DiskPath must exist until close). Pins count, so two
// pins need two releases. A pinned store may sit over its cap.
func (s *Store) Pin(d string) (release func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pinLocked(d, true)
}

// pinLocked pins d when pin is set and returns its release (nil when not); s.mu is held.
func (s *Store) pinLocked(d string, pin bool) func() {
	if !pin {
		return func() {}
	}
	s.pins[d]++
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			if s.pins[d]--; s.pins[d] <= 0 {
				delete(s.pins, d)
			}
			s.evictLocked() // what the pins held back may go now
			s.mu.Unlock()
		})
	}
}

// PathPinned is Path that pins the blob first, so it cannot be evicted between the check
// and the caller's use. release unpins; on an error there is nothing to release.
func (s *Store) PathPinned(ctx context.Context, d string) (path string, size int64, release func(), err error) {
	if !Valid(d) {
		return "", 0, nil, ErrBadDigest
	}
	release = s.Pin(d)
	path, size, err = s.Path(ctx, d)
	if err != nil {
		release()
		return "", 0, nil, err
	}
	return path, size, release, nil
}

// Stats is a snapshot of the counters and the size.
func (s *Store) Stats() Stats {
	s.mu.Lock()
	b, n := s.bytes, s.blobs
	s.mu.Unlock()
	return Stats{
		Hits: s.hits.Load(), Misses: s.misses.Load(), Puts: s.puts.Load(), Dups: s.dups.Load(),
		Corrupt: s.corrupt.Load(), Evictions: s.evictions.Load(), Conflicts: s.conflicts.Load(),
		Bytes: b, Blobs: n,
	}
}

// touchLocked makes d the most recent and refreshes its file time so a restart keeps the
// order. s.mu is held.
func (s *Store) touchLocked(d string) {
	if _, ok := s.index.Get(d); ok {
		now := time.Now()
		_ = os.Chtimes(s.blobPath(d), now, now)
	}
}

// forgetLocked drops d from the index; s.mu is held.
func (s *Store) forgetLocked(d string) {
	if n, ok := s.index.Peek(d); ok {
		s.bytes -= n
		s.blobs--
		s.index.Del(d)
	}
}

// evictLocked drops least recently used blobs until the store is within its cap, leaving
// pinned ones. s.mu is held.
func (s *Store) evictLocked() {
	if s.bytes <= s.max {
		return
	}
	var victims []string
	over := s.bytes - s.max
	s.index.Oldest(func(d string, n int64) bool {
		if s.pins[d] == 0 {
			victims = append(victims, d)
			over -= n
		}
		return over > 0
	})
	for _, d := range victims {
		_ = os.Remove(s.blobPath(d))
		s.forgetLocked(d)
		s.evictions.Add(1)
	}
}

// dropOrphanBindings removes bindings whose blob is not held, at Open.
func (s *Store) dropOrphanBindings() {
	_ = eachFile(filepath.Join(s.dir, "ac"), func(p, _ string, _ fs.FileInfo) {
		b, rerr := os.ReadFile(p) //nolint:gosec // a path the store built from its own directory listing
		cur := string(b)
		_, held := s.index.Peek(cur)
		if rerr != nil || !Valid(cur) || !held {
			_ = os.Remove(p)
		}
	})
}

// eachFile calls fn for every regular file in the two-level layout root/ab/<name>. A file
// or directory that vanishes while it is listed is skipped.
func eachFile(root string, fn func(path, name string, info fs.FileInfo)) error {
	shards, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, sh := range shards {
		if !sh.IsDir() {
			continue
		}
		ents, err := os.ReadDir(filepath.Join(root, sh.Name()))
		if err != nil {
			continue
		}
		for _, e := range ents {
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() {
				continue
			}
			fn(filepath.Join(root, sh.Name(), e.Name()), e.Name(), info)
		}
	}
	return nil
}

// ctxReader stops a long read when ctx is done.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c *ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}
