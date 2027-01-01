package source

// The code index answers the code kind of Search from memory: the text files of a
// repository's head, read once, and a small trigram filter per file. It gives the lines
// git grep gives (`git grep -I -n -i -F --and`, Runner.Grep), in the same order, in
// microseconds instead of a git process per call; a call that finds no index ready still
// runs git grep (ADR 0045).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"iter"
	"math/bits"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/sync/semaphore"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/query"
)

// codeIndexEntries is how many code indexes the server keeps: one per repository head,
// within lake.limits.search_memory.
const codeIndexEntries = 256

// binarySniff is how many leading bytes decide that a blob is binary, as git does
// (buffer_is_binary): a NUL among them.
const binarySniff = 8000

// lowered is the budget of bytes for the copies of files over freeRead that searches make (codeIndex.grep).
// A larger file takes all of it. Variables for the test.
var (
	lowerBytes int64 = wholeBytes
	lowered          = semaphore.NewWeighted(lowerBytes)
)

// errIndexTooBig stops a build whose text outgrows the search memory.
var errIndexTooBig = errors.New("code index: the head's text is larger than search_memory")

// codeIndex is the text of the files of one commit. text holds each distinct blob once;
// files are in git's path order, the order git grep reports them.
type codeIndex struct {
	text  []byte
	files []indexedFile
	// tooBig marks a commit whose text does not fit: Search keeps running git grep for it,
	// and the mark keeps a later call from reading the whole head again.
	tooBig bool
}

// indexedFile is one path: its blob's bytes in text, and a Bloom filter of the blob's
// ASCII-lowercased trigrams.
type indexedFile struct {
	path      string
	off, size int
	bloom     []uint64 // a power of two of bits; nil for a blob under 3 bytes
}

// cacheSize is the memory the index takes, for the byte bound of Server.codeIndexes.
func (x *codeIndex) cacheSize() int64 {
	n := int64(cap(x.text)) + 64
	for _, f := range x.files {
		n += int64(len(f.path)) + 48 + int64(len(f.bloom))*8
	}
	return n
}

// lowerASCII maps a byte to its ASCII lower case, the folding git grep -i does on fixed
// strings in the C locale.
var lowerASCII = func() (t [256]byte) {
	for i := range t {
		t[i] = byte(i)
		if 'A' <= i && i <= 'Z' {
			t[i] = byte(i + 'a' - 'A')
		}
	}
	return t
}()

// trigramBits says which bits of a filter of mask+1 bits a trigram sets: two, from one
// multiplicative hash.
func trigramBits(t uint32, mask uint32) (uint32, uint32) {
	h := t * 0x9E3779B1
	return (h >> 7) & mask, (h>>19 | h<<13) & mask
}

// indexBuilder holds the scratch of one build: a set of the 2^24 trigrams and the ones it
// touched for the current blob, so each blob's filter is sized to its distinct trigrams.
type indexBuilder struct {
	seen    []uint64
	touched []uint32
	limit   int64
}

func newIndexBuilder(limit int64) *indexBuilder {
	return &indexBuilder{seen: make([]uint64, 1<<24/64), limit: limit}
}

// bloom is the filter of b's lowercased trigrams: 4 bits per distinct trigram, at least 64.
func (ib *indexBuilder) bloom(b []byte) []uint64 {
	if len(b) < 3 {
		return nil
	}
	ib.touched = ib.touched[:0]
	t := uint32(lowerASCII[b[0]])<<8 | uint32(lowerASCII[b[1]])
	for _, c := range b[2:] {
		t = (t<<8 | uint32(lowerASCII[c])) & 0xFFFFFF
		if w, m := t/64, uint64(1)<<(t%64); ib.seen[w]&m == 0 {
			ib.seen[w] |= m
			ib.touched = append(ib.touched, t)
		}
	}
	n := max(64, 1<<bits.Len(uint(4*len(ib.touched)-1)))
	f := make([]uint64, n/64)
	mask := uint32(n - 1)
	for _, t := range ib.touched {
		a, b := trigramBits(t, mask)
		f[a/64] |= 1 << (a % 64)
		f[b/64] |= 1 << (b % 64)
		ib.seen[t/64] &^= 1 << (t % 64)
	}
	return f
}

// buildCodeIndex reads the text files of commit in the mirror at dir. It skips what git
// grep -I skips: symlinks, submodules, and blobs with a NUL in their first 8,000 bytes. A head whose
// text passes limit bytes, or has one file much too large for it, is a tooBig index.
func buildCodeIndex(ctx context.Context, runner *git.Runner, dir string, commit git.OID, limit int64, reserve func(int64) bool) (*codeIndex, error) {
	type entry struct {
		path string
		oid  git.OID
	}
	var entries []entry
	err := runner.EachListed(ctx, dir, commit, func(e git.Listed) error {
		switch string(e.Mode) {
		case "100644", "100755":
		default:
			return nil // git grep reads neither a symlink's target nor a submodule
		}
		if bytes.IndexByte(e.Path, '\n') >= 0 {
			return nil // git grep's line of it cannot be read back (Runner.Grep)
		}
		entries = append(entries, entry{string(e.Path), git.OID(e.OID)})
		return nil
	})
	if err != nil {
		return nil, err
	}
	stream, err := runner.OpenStream(ctx, dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = stream.Close() }()
	type blob struct {
		off, size int
		bloom     []uint64
		binary    bool
	}
	blobs := make(map[git.OID]*blob, len(entries))
	// ids yields each distinct blob of entries once; a pass makes its own set.
	ids := func() iter.Seq[git.OID] {
		seen := make(map[git.OID]struct{}, len(entries))
		return func(yield func(git.OID) bool) {
			for _, e := range entries {
				if _, ok := seen[e.oid]; ok {
					continue
				}
				seen[e.oid] = struct{}{}
				if !yield(e.oid) {
					return
				}
			}
		}
	}
	// A blob is held beside the text while it is copied, so one file may take an eighth of the limit, or 16 MB of a small
	// one: 96 MB with the default search memory. The largest text of the Linux kernel has 23.
	most := min(limit, max(limit/8, 16<<20))
	isBlob := func(info git.ObjectInfo) bool { return info.Type == "blob" && (limit <= 0 || info.Size <= most) }
	x := &codeIndex{}
	// The sizes are known before the bodies are read (git cat-file reports them), so the text
	// is allocated once at its largest size, not grown by append, which holds the old and the
	// new array together while it copies (#1088). Binary blobs are counted too (they are known
	// only when read), so the text may end shorter and is then copied once to its size. The
	// sum is not asked of reserve: a repository of assets would evict other indexes for room
	// its text never takes. Each blob asks for the text it keeps.
	var want int64
	var large []git.OID // blobs over that size: only the start is read
	if err := stream.Each(ctx, ids(), func(info git.ObjectInfo) bool {
		if isBlob(info) {
			want += info.Size
		} else if info.Type == "blob" {
			large = append(large, info.OID)
		}
		return false
	}, func(git.ObjectInfo, []byte) error { return nil }); err != nil {
		return nil, err
	}
	for _, id := range large {
		b, err := stream.Head(ctx, id, binarySniff)
		if err != nil {
			return nil, err
		}
		if bytes.IndexByte(b, 0) < 0 {
			return &codeIndex{tooBig: true}, nil
		}
	}
	// Blobs that are over the limit together may still hold little text. Their text is counted first, and nothing of it is held:
	// an index that does not fit then never takes the memory of one that does. The price is a second read of such a head.
	if limit > 0 && want > limit {
		want = 0
		err := stream.Each(ctx, ids(), isBlob, func(_ git.ObjectInfo, b []byte) error {
			if bytes.IndexByte(b[:min(len(b), binarySniff)], 0) < 0 {
				want += int64(len(b))
			}
			if want > limit {
				return errIndexTooBig
			}
			return nil
		})
		if errors.Is(err, errIndexTooBig) {
			return &codeIndex{tooBig: true}, nil
		}
		if err != nil {
			return nil, err
		}
	}
	if want > 0 {
		x.text = make([]byte, 0, want)
	}
	ib := newIndexBuilder(limit)
	err = stream.Each(ctx, ids(), isBlob,
		func(info git.ObjectInfo, b []byte) error {
			if b == nil {
				return nil
			}
			if bytes.IndexByte(b[:min(len(b), binarySniff)], 0) >= 0 {
				blobs[info.OID] = &blob{binary: true}
				return nil
			}
			if ib.limit > 0 && int64(len(x.text)+len(b)) > ib.limit {
				return errIndexTooBig
			}
			if reserve != nil && !reserve(int64(len(x.text)+len(b))) {
				return errIndexTooBig
			}
			blobs[info.OID] = &blob{off: len(x.text), size: len(b), bloom: ib.bloom(b)}
			x.text = append(x.text, b...)
			return nil
		})
	if errors.Is(err, errIndexTooBig) {
		return &codeIndex{tooBig: true}, nil
	}
	if err != nil {
		return nil, err
	}
	if cap(x.text)-len(x.text) > len(x.text)/8 {
		x.text = slices.Clone(x.text) // binary blobs left a wide gap: keep only the text
	}
	x.text = x.text[:len(x.text):len(x.text)]
	x.files = make([]indexedFile, 0, len(entries))
	for _, e := range entries {
		if b := blobs[e.oid]; b != nil && !b.binary {
			x.files = append(x.files, indexedFile{path: e.path, off: b.off, size: b.size, bloom: b.bloom})
		}
	}
	return x, nil
}

// textOf is the text of the file at path, found by a binary search of the files' path
// order; false when x is nil or holds no such text file.
func (x *codeIndex) textOf(path string) ([]byte, bool) {
	if x == nil {
		return nil, false
	}
	i, ok := slices.BinarySearchFunc(x.files, path, func(f indexedFile, p string) int { return strings.Compare(f.path, p) })
	if !ok {
		return nil, false
	}
	f := x.files[i]
	return x.text[f.off : f.off+f.size], true
}

// under is the files at or under path, all of them when path is "": one run of the path
// order, found by binary search, so the files outside it are never read.
func (x *codeIndex) under(path string) []indexedFile {
	if path == "" {
		return x.files
	}
	at := func(p string) (int, bool) {
		return slices.BinarySearchFunc(x.files, p, func(f indexedFile, p string) int { return strings.Compare(f.path, p) })
	}
	if i, ok := at(path); ok {
		return x.files[i : i+1]
	}
	lo, _ := at(path + "/")
	hi, _ := at(path + "0") // '0' is the byte after '/'
	return x.files[lo:hi]
}

// lowerWord is w with ASCII lower case, and false when git grep folds it differently (a
// byte outside ASCII) or it is empty (an empty pattern matches every line in git grep; not worth a copy).
func lowerWord(w string) ([]byte, bool) {
	b := []byte(w)
	for j, c := range b {
		if c >= 0x80 {
			return nil, false
		}
		b[j] = lowerASCII[c]
	}
	return b, len(b) > 0
}

func trigrams(tris []uint32, b []byte) []uint32 {
	for j := 0; j+3 <= len(b); j++ {
		tris = append(tris, uint32(b[j])<<16|uint32(b[j+1])<<8|uint32(b[j+2]))
	}
	return tris
}

// orWord is a word with alternatives: a file or a line holds it when it holds one of them.
type orWord struct {
	alts [][]byte
	tris [][]uint32 // of each alternative
}

func (o *orWord) mayBeIn(f *indexedFile) bool { return slices.ContainsFunc(o.tris, f.mayHold) }

func (o *orWord) in(line []byte) bool {
	return slices.ContainsFunc(o.alts, func(a []byte) bool { return bytes.Contains(line, a) })
}

// nextOf is where the first of keys starts in low at or after at, or -1. next holds where
// each was found last (-1 before the first look), so each key reads the text once.
func nextOf(low []byte, at int, keys [][]byte, next []int) int {
	best := len(low)
	for k, key := range keys {
		if next[k] < at {
			next[k] = len(low)
			if i := bytes.Index(low[at:], key); i >= 0 {
				next[k] = at + i
			}
		}
		best = min(best, next[k])
	}
	if best == len(low) {
		return -1
	}
	return best
}

// answers is whether grep answers these words as git grep does; there may be no index yet (nil), or none that fits.
func (x *codeIndex) answers(words []string) bool {
	if x == nil || x.tooBig {
		return false
	}
	for _, w := range words {
		for a := range strings.SplitSeq(w, query.Alt) {
			if _, ok := lowerWord(a); !ok {
				return false
			}
		}
	}
	return true
}

// grep finds the lines that hold every word (one of its alternatives, see query.Alt),
// ignoring ASCII case, in the files at or under path, in path and line order: the first max
// of them, and whether there are more. ok is false when the index cannot answer the same as
// git grep (a word with a byte outside ASCII); the caller runs git grep then.
func (x *codeIndex) grep(ctx context.Context, words []string, path string, max int) (lines []git.GrepLine, more, ok bool) {
	if x == nil || x.tooBig {
		return nil, false, false
	}
	if len(words) == 0 || max <= 0 {
		return nil, false, true
	}
	lw := make([][]byte, 0, len(words)) // the words with no alternative
	var ors []orWord
	longest := 0
	var tris []uint32
	for _, w := range words {
		if strings.Contains(w, query.Alt) {
			var o orWord
			for a := range strings.SplitSeq(w, query.Alt) {
				b, ok := lowerWord(a)
				if !ok {
					return nil, false, false
				}
				o.alts, o.tris = append(o.alts, b), append(o.tris, trigrams(nil, b))
			}
			ors = append(ors, o)
			continue
		}
		b, ok := lowerWord(w)
		if !ok {
			return nil, false, false
		}
		if len(lw) > 0 && len(b) > len(lw[longest]) {
			longest = len(lw)
		}
		lw = append(lw, b)
		tris = trigrams(tris, b)
	}
	// Lines are found by the longest word every line must hold, or, when each word has
	// alternatives, by the alternatives of the first one.
	var keys [][]byte
	var next []int
	if len(lw) == 0 {
		keys, next = ors[0].alts, make([]int, len(ors[0].alts))
	}
	var key []byte
	if len(lw) > 0 {
		key = lw[longest]
	}
	var low []byte
files:
	for fi, files := 0, x.under(path); fi < len(files); fi++ {
		f := &files[fi]
		if !f.mayHold(tris) {
			continue
		}
		for i := range ors {
			if !ors[i].mayBeIn(f) {
				continue files
			}
		}
		if fi%256 == 0 && ctx.Err() != nil {
			return lines, true, true
		}
		orig := x.text[f.off : f.off+f.size]
		copied := min(int64(f.size), lowerBytes)
		if f.size > freeRead { // large copies share a budget over all callers, and are not kept for the next file
			if lowered.Acquire(ctx, copied) != nil {
				return lines, true, true
			}
			low = make([]byte, 0, f.size)
		}
		low = append(low[:0], orig...)
		for i, c := range low {
			low[i] = lowerASCII[c]
		}
		for k := range next {
			next[k] = -1
		}
		line, from := 1, 0 // line is the number of the line that starts at byte from
		for at := 0; at < len(low); {
			var i int
			if keys == nil {
				if i = bytes.Index(low[at:], key); i >= 0 {
					i += at
				}
			} else {
				i = nextOf(low, at, keys, next)
			}
			if i < 0 {
				break
			}
			start := bytes.LastIndexByte(low[:i], '\n') + 1
			end := bytes.IndexByte(low[i:], '\n')
			if end < 0 {
				end = len(low)
			} else {
				end += i
			}
			if holdsAll(low[start:end], lw, longest) && holdsEach(low[start:end], ors) {
				line += bytes.Count(low[from:start], []byte{'\n'})
				from = start
				if len(lines) == max {
					if f.size > freeRead {
						lowered.Release(copied)
					}
					return lines, true, true
				}
				lines = append(lines, git.GrepLine{Path: f.path, Line: line, Text: git.LineText(bytes.TrimSuffix(orig[start:end], []byte{'\r'}), words)})
			}
			at = end + 1
		}
		if f.size > freeRead {
			lowered.Release(copied)
			low = nil
		}
	}
	return lines, false, true
}

// holdsAll says whether line holds every word but skip, which the caller found there.
func holdsAll(line []byte, words [][]byte, skip int) bool {
	for i, w := range words {
		if i != skip && !bytes.Contains(line, w) {
			return false
		}
	}
	return true
}

// holdsEach says whether line holds one alternative of every word of ors.
func holdsEach(line []byte, ors []orWord) bool {
	for i := range ors {
		if !ors[i].in(line) {
			return false
		}
	}
	return true
}

// mayHold says whether the file can hold every trigram: false only when it cannot.
func (f *indexedFile) mayHold(tris []uint32) bool {
	if len(tris) == 0 {
		return true
	}
	if f.bloom == nil {
		return false // under 3 bytes: no word of 3 bytes or more fits
	}
	mask := uint32(len(f.bloom)*64 - 1)
	for _, t := range tris {
		a, b := trigramBits(t, mask)
		if f.bloom[a/64]&(1<<(a%64)) == 0 || f.bloom[b/64]&(1<<(b%64)) == 0 {
			return false
		}
	}
	return true
}

// codeIndexKey names the index of repo at commit in Server.codeIndexes.
func codeIndexKey(repo string, commit git.OID) string {
	return "codeindex\x00" + repo + "\x00" + string(commit)
}

// index is the value of key in Server.codeIndexes when it is built; else it starts build
// (once, shared like a code scan, holding st) and returns nil, and the caller runs its
// slow path. wait makes it wait for the build instead, as Server.warm does. The code index
// and the search index share this cache and its byte bound (ADR 0045). slot names what key
// replaces: one slot keeps one entry, so a stored index drops the one before it (#482).
func (s *Server) index(ctx context.Context, st *state, key, slot, what string, wait bool, build func(ctx context.Context, rebuild bool) (any, error)) (any, error) {
	if s.codeIndexes == nil {
		return nil, nil
	}
	if v, ok := s.codeIndexes.get(key); ok {
		return v, nil
	}
	s.slotMu.Lock()
	evicted := s.slots[slot] == key // this slot held this very key once and the cache let it go
	s.slotMu.Unlock()
	st.users.Add(1)
	f, started := s.do(key, func(ctx context.Context, _ *flight) (any, error) {
		defer st.users.Done()
		var v any
		err := s.withHeavy(ctx, func() (err error) {
			v, err = build(ctx, evicted)
			return err
		})
		if err != nil {
			return nil, err
		}
		return v, nil
	}, func(v any) {
		s.codeIndexes.add(key, v)
		s.slotMu.Lock()
		old := s.slots[slot]
		if s.slots == nil {
			s.slots = map[string]string{}
		}
		s.slots[slot] = key
		s.slotMu.Unlock()
		if old != "" && old != key {
			s.codeIndexes.del(old)
		}
	})
	if !started {
		st.users.Done()
	} else if evicted {
		// The indexes a search needs do not all fit: the cache dropped this one and the next
		// answer waits for, or falls back from, a rebuild (#482).
		st := s.codeIndexes.c.Stats()
		s.logger.Warn().Str("index", what).Int64("held_bytes", st.Bytes).Int64("search_memory", s.settings.Limits.SearchBytes()).
			Msg("source: the code and search indexes do not fit in search_memory, one was evicted and is built again; raise lake.limits.search_memory")
	}
	if !wait {
		return nil, nil
	}
	return f.wait(ctx, what, nil)
}

// withHeavy runs fn holding the one slot of heavy startup work (Server.heavy), so it never
// runs beside a security warm, an index build or another warm. It returns the error of waiting
// for the slot when ctx ends first (fn does not run), else the error of fn. The slot is freed
// when fn returns or panics.
func (s *Server) withHeavy(ctx context.Context, fn func() error) error {
	release, err := s.acquireHeavy(ctx)
	if err != nil {
		return err
	}
	defer release()
	return fn()
}

// acquireHeavy waits for the one slot of heavy startup work (Server.heavy) and returns what
// frees it. Use withHeavy.
func (s *Server) acquireHeavy(ctx context.Context) (func(), error) {
	select {
	case s.heavy <- struct{}{}:
		return func() { <-s.heavy }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// indexLimit is the most bytes a build of an index of repo may hold: search_memory less
// what the other kind's index of the same repository holds, so the two never pass the bound
// between them, and at most codeIndexLimit (room for the paths and filters). It evicts
// nothing: the indexes held stay until the build really needs their room (indexReserver).
func (s *Server) indexLimit(repo, kind string) int64 {
	if s.codeIndexes == nil || s.codeIndexBytes <= 0 {
		return s.codeIndexLimit
	}
	same, _ := s.heldIndexes(repo, kind)
	return max(min(s.codeIndexLimit, s.codeIndexBytes-same), 1)
}

type heldIndex struct {
	key  string
	size int64
}

// heldIndexes is the bytes the other kind's index of repo holds, and the other indexes (of
// other repositories, and of repo's own kind, which the build replaces), oldest first.
func (s *Server) heldIndexes(repo, kind string) (same int64, others []heldIndex) {
	s.codeIndexes.c.Oldest(func(key string, v any) bool {
		k, r, _ := strings.Cut(key, "\x00")
		r, _, _ = strings.Cut(r, "\x00")
		if r == repo && k != kind {
			same += sizeOf(v)
		} else {
			others = append(others, heldIndex{key, sizeOf(v)})
		}
		return true
	})
	return same, others
}

// indexReserver is what a build calls with the text it holds so far, before it grows past
// what is known to fit. It evicts the oldest indexes of other repositories only as far as
// the real size needs, and says false when the build does not fit even with all of them
// gone: then the index is too_big before more memory is held. Indexes that fit together
// with the build stay. A rebuild (rebuild: the cache let this very index go once) evicts
// nothing: it fits in the room that is free or the index is too_big, so two indexes that do
// not fit together never push each other out again and again (#1225). Nil without a byte bound.
func (s *Server) indexReserver(repo, kind string, rebuild bool) func(int64) bool {
	if s.codeIndexes == nil || s.codeIndexBytes <= 0 {
		return nil
	}
	var fits int64 // the size already known to fit
	return func(total int64) bool {
		if total <= fits {
			return true
		}
		same, others := s.heldIndexes(repo, kind)
		held := same
		for _, h := range others {
			held += h.size
		}
		for _, h := range others {
			if held+total <= s.codeIndexBytes || rebuild {
				break
			}
			s.codeIndexes.del(h.key)
			held -= h.size
		}
		if held+total > s.codeIndexBytes {
			return false
		}
		fits = s.codeIndexBytes - held
		return true
	}
}

// codeIndex is the code index of r at commit when it is built, else nil (see index).
func (s *Server) codeIndex(ctx context.Context, st *state, r *query.Repo, commit git.OID, wait bool) (*codeIndex, error) {
	if s.codeIndexes == nil {
		return nil, nil
	}
	dir, err := st.engine.MirrorDir(r.Row.RepoID)
	if err != nil {
		return nil, err
	}
	var built atomic.Bool
	v, err := s.index(ctx, st, codeIndexKey(r.Row.RepoID, commit), "codeindex\x00"+r.Row.RepoID, "the code index of "+r.Row.DisplayName, wait, func(ctx context.Context, rebuild bool) (any, error) {
		built.Store(true)
		start := time.Now()
		x, err := buildCodeIndex(ctx, s.runner, dir, commit, s.indexLimit(r.Row.RepoID, "codeindex"), s.indexReserver(r.Row.RepoID, "codeindex", rebuild))
		if ctx.Err() == nil {
			s.builds.Record("code_index", r.Row.DisplayName, err)
		}
		if err != nil {
			// The git error names the mirror's directory: the log has it, the client not.
			if ctx.Err() == nil { // a build the process stopped is not a failure to report
				s.logger.Warn().Err(err).Str("repo", r.Row.RepoID).Msg("source: code index build failed")
			}
			return nil, fmt.Errorf("code index of %s failed", r.Row.DisplayName)
		}
		s.logger.Info().Str("repo", r.Row.DisplayName).Int("files", len(x.files)).Int("bytes", len(x.text)).
			Bool("too_big", x.tooBig).Dur("took", time.Since(start)).Msg("source: code index built")
		return x, nil
	})
	if v == nil || err != nil {
		return nil, err
	}
	if !built.Load() {
		s.recordServed(ctx, st, r, commit, "code_index")
	}
	return v.(*codeIndex), nil
}
