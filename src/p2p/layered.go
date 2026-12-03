package p2p

import (
	"iter"
	"maps"
	"slices"
	"unsafe"
)

// layered is a map in two layers: the keys changed since the last fold sit in top, over a
// base that is never written once made, so every snapshot since that fold shares it. The
// state writes its own layered maps through set; a snapshot takes them through share,
// which hands out the same top and marks it shared, so the next set copies the small top
// first (copy on write) and the snapshot keeps what it was given. Once top outgrows the
// square root of base the two fold into a new base. That keeps an append O(√n) amortized
// and a read two lookups at most.
//
// The base need not be a hash map: for string keys it is a sorted slice (strStore), the
// key and the value with no control bytes or spare slots, where a Go map takes about twice
// that (#485).
type layered[K comparable, V any] struct {
	base   store[K, V]
	top    map[K]V
	shared bool // top is a snapshot's too: copy it before writing
}

// sorted is an empty layered map whose base is a sorted slice.
func sorted[K ~string, V any]() layered[K, V] { return layered[K, V]{base: &strStore[K, V]{}} }

// dense is an empty layered map by a number from 1, whose base is a slab.
func dense[V any]() layered[uint32, V] { return layered[uint32, V]{base: &slab[V]{}} }

// store is the base of a layered map: read only after it is made, replaced whole by fold.
type store[K comparable, V any] interface {
	get(k K) (V, bool)
	all() iter.Seq2[K, V]
	size() int
	// fold is a new store of every key here, changed to the value top gives where it has one.
	fold(top map[K]V) store[K, V]
}

// mapStore is a store in a hash map.
type mapStore[K comparable, V any] map[K]V

func (m mapStore[K, V]) get(k K) (V, bool)    { v, ok := m[k]; return v, ok }
func (m mapStore[K, V]) all() iter.Seq2[K, V] { return maps.All(m) }
func (m mapStore[K, V]) size() int            { return len(m) }
func (m mapStore[K, V]) fold(top map[K]V) store[K, V] {
	n := maps.Clone(m)
	if n == nil {
		n = make(mapStore[K, V], len(top))
	}
	maps.Copy(n, top)
	return n
}

// strStore is a store in columns sorted by key, found by binary search: one arena holding
// every key's bytes, the offsets of the keys in it (4 B each, not a 16 B string header), and
// the values in the same order. Only a store's builder writes it, before it is shared (#505).
type strStore[K ~string, V any] struct {
	arena []byte
	off   []uint32 // len(vals)+1 offsets into arena, once there is a key
	vals  []V
}

// strs is an empty strStore with room for n keys of about size bytes together.
func strs[K ~string, V any](n, size int) *strStore[K, V] {
	return &strStore[K, V]{arena: make([]byte, 0, size), off: make([]uint32, 1, n+1), vals: make([]V, 0, n)}
}

// add puts k and v after the rest; k must come after every key already here.
func (s *strStore[K, V]) add(k K, v V) {
	if len(s.off) == 0 {
		s.off = append(s.off, 0)
	}
	s.arena = append(s.arena, k...)
	s.off = append(s.off, uint32(len(s.arena))) //nolint:gosec // a key table is under 4 GB
	s.vals = append(s.vals, v)
}

// seal is s with its arena cut to the keys in it, once all are added.
func (s *strStore[K, V]) seal() *strStore[K, V] {
	if cap(s.arena) > len(s.arena) {
		s.arena = append(make([]byte, 0, len(s.arena)), s.arena...)
	}
	return s
}

// key is the i-th key, a string into the arena: it allocates nothing and is never written.
func (s *strStore[K, V]) key(i int) K {
	b := s.arena[s.off[i]:s.off[i+1]]
	if len(b) == 0 {
		return ""
	}
	return K(unsafe.String(&b[0], len(b))) //nolint:gosec // the arena is never written once shared
}

// index is the place of k, or where it would go. It is a lower-bound binary search with one
// string compare a step and no closure: it is on the Authorize path.
func (s *strStore[K, V]) index(k K) (int, bool) {
	lo, hi := 0, len(s.vals)
	for lo < hi {
		h := int(uint(lo+hi) >> 1)
		if string(s.arena[s.off[h]:s.off[h+1]]) < string(k) {
			lo = h + 1
		} else {
			hi = h
		}
	}
	return lo, lo < len(s.vals) && string(s.arena[s.off[lo]:s.off[lo+1]]) == string(k)
}

func (s *strStore[K, V]) get(k K) (v V, ok bool) {
	if i, ok := s.index(k); ok {
		return s.vals[i], true
	}
	return v, false
}

func (s *strStore[K, V]) all() iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		for i, v := range s.vals {
			if !yield(s.key(i), v) {
				return
			}
		}
	}
}

func (s *strStore[K, V]) size() int { return len(s.vals) }

func (s *strStore[K, V]) fold(top map[K]V) store[K, V] {
	n, size := len(s.vals), len(s.arena)
	for k := range top {
		if _, ok := s.index(k); !ok {
			n, size = n+1, size+len(k)
		}
	}
	out := strs[K, V](n, size)
	for k, v := range merge(s, top) {
		out.add(k, v)
	}
	return out
}

// merge walks s and top by key, in order, top's value where both have a key.
func merge[K ~string, V any](s *strStore[K, V], top map[K]V) iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		i := 0
		for _, k := range slices.Sorted(maps.Keys(top)) {
			for ; i < len(s.vals) && s.key(i) < k; i++ {
				if !yield(s.key(i), s.vals[i]) {
					return
				}
			}
			if i < len(s.vals) && s.key(i) == k {
				i++
			}
			if !yield(k, top[k]) {
				return
			}
		}
		for ; i < len(s.vals); i++ {
			if !yield(s.key(i), s.vals[i]) {
				return
			}
		}
	}
}

// slabN is the records in one chunk of a slab: a power of two.
const slabN = 256

// slab is a store of fixed-size records by a dense number from 1, in chunks of slabN: no key
// at all, a read is two index steps, and a fold copies the chunk table and the chunks it
// changes, not the records (#505).
type slab[V any] struct {
	chunks [][]V
	n      int
}

// slabOf is a slab of vs, numbered from 1 in order.
func slabOf[V any](vs []V) *slab[V] {
	s := &slab[V]{n: len(vs)}
	for len(vs) > 0 {
		c := make([]V, min(slabN, len(vs)), slabN)
		copy(c, vs)
		s.chunks, vs = append(s.chunks, c), vs[len(c):]
	}
	return s
}

func (s *slab[V]) get(k uint32) (v V, ok bool) {
	i := int(k) - 1
	if i < 0 || i >= s.n {
		return v, false
	}
	return s.chunks[i/slabN][i%slabN], true
}

// at is the record of k in place, nil for none; the caller must not write it.
func (s *slab[V]) at(k uint32) *V {
	i := int(k) - 1
	if i < 0 || i >= s.n {
		return nil
	}
	return &s.chunks[i/slabN][i%slabN]
}

func (s *slab[V]) all() iter.Seq2[uint32, V] {
	return func(yield func(uint32, V) bool) {
		for i := range s.n {
			if !yield(uint32(i+1), s.chunks[i/slabN][i%slabN]) { //nolint:gosec // a dense number
				return
			}
		}
	}
}

func (s *slab[V]) size() int { return s.n }

// fold writes top into a new slab. A record past the end goes in the spare room of the last
// chunk, which no reader of s looks at; one before it goes in a copy of its chunk.
func (s *slab[V]) fold(top map[uint32]V) store[uint32, V] {
	out := &slab[V]{chunks: slices.Clone(s.chunks), n: s.n}
	copied := map[int]bool{}
	for _, k := range slices.Sorted(maps.Keys(top)) {
		i := int(k) - 1
		for i >= out.n {
			if out.n%slabN == 0 {
				out.chunks = append(out.chunks, make([]V, 0, slabN))
			}
			c := len(out.chunks) - 1
			out.chunks[c] = append(out.chunks[c], *new(V))
			out.n++
			copied[c] = true
		}
		c := i / slabN
		if !copied[c] {
			out.chunks[c], copied[c] = slices.Clone(out.chunks[c]), true
			out.chunks[c] = slices.Grow(out.chunks[c], slabN-len(out.chunks[c]))
		}
		out.chunks[c][i%slabN] = top[k]
	}
	return out
}

// inOrder walks m by key, in order: the checkpoint writes its maps so.
func inOrder[K ~string, V any](m layered[K, V]) iter.Seq2[K, V] {
	base, ok := m.base.(*strStore[K, V])
	if !ok { // not sorted: sort a copy
		base = &strStore[K, V]{}
		if m.base != nil {
			for _, k := range slices.Sorted(maps.Keys(maps.Collect(m.base.all()))) {
				v, _ := m.base.get(k)
				base.add(k, v)
			}
		}
	}
	return merge(base, m.top)
}

// baseLen is the number of keys in the base.
func (m layered[K, V]) baseLen() int {
	if m.base == nil {
		return 0
	}
	return m.base.size()
}

// baseGet is the value of k in the base alone.
func (m layered[K, V]) baseGet(k K) (v V, ok bool) {
	if m.base == nil {
		return v, false
	}
	return m.base.get(k)
}

// get is the value of k, top first.
func (m layered[K, V]) get(k K) (V, bool) {
	if v, ok := m.top[k]; ok {
		return v, true
	}
	return m.baseGet(k)
}

// all walks every key once, top first.
func (m layered[K, V]) all() iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		for k, v := range m.top {
			if !yield(k, v) {
				return
			}
		}
		if m.base == nil {
			return
		}
		for k, v := range m.base.all() {
			if _, ok := m.top[k]; !ok && !yield(k, v) {
				return
			}
		}
	}
}

// len is the number of keys.
func (m layered[K, V]) len() int {
	n := m.baseLen()
	for k := range m.top {
		if _, ok := m.baseGet(k); !ok {
			n++
		}
	}
	return n
}

// set makes v the value of k. A top the last share handed out is copied first, so the
// snapshot that holds it does not see the write.
func (m *layered[K, V]) set(k K, v V) {
	if m.shared || m.top == nil {
		top := make(map[K]V, len(m.top)+1)
		maps.Copy(top, m.top)
		m.top, m.shared = top, false
	}
	m.top[k] = v
}

// share is m for a snapshot: top folds into a new base once it outgrows the square root of
// base, and is marked shared, so m's next set copies it rather than writing the
// snapshot's.
func (m *layered[K, V]) share() layered[K, V] {
	if len(m.top) > max(64, isqrt(m.baseLen())) {
		if m.base == nil {
			m.base = mapStore[K, V](m.top)
		} else {
			m.base = m.base.fold(m.top)
		}
		m.top = nil
	}
	m.shared = true
	return *m
}

// getString is get for a map by string with a []byte key, without converting it: the
// conversion stays inside the index expressions, where it does not allocate.
func getString[V any](m layered[string, V], k []byte) (V, bool) {
	if v, ok := m.top[string(k)]; ok {
		return v, true
	}
	if len(k) == 0 {
		return m.baseGet("")
	}
	return m.baseGet(unsafe.String(&k[0], len(k))) //nolint:gosec // read only, and not kept
}

// isqrt is the integer square root of n ≥ 0.
func isqrt(n int) int {
	r := 0
	for b := 1 << 30; b > 0; b >>= 2 {
		if r+b <= n {
			n -= r + b
			r = r>>1 + b
		} else {
			r >>= 1
		}
	}
	return r
}

// grantArena hands out the grant lists of principals restored from a checkpoint out of
// shared blocks, each list the exact size, so none takes a size class's spare bytes (#505).
// A list is clipped, so appending to it copies it out of the block.
type grantArena struct{ cur []roleGrant }

func (a *grantArena) take(n int) []roleGrant {
	if n > grantBlock/4 {
		return make([]roleGrant, n)
	}
	if cap(a.cur)-len(a.cur) < n {
		a.cur = make([]roleGrant, 0, grantBlock)
	}
	l := len(a.cur)
	a.cur = a.cur[:l+n]
	return a.cur[l : l+n : l+n]
}

// grantBlock is the grants in one block of a grantArena.
const grantBlock = 1024
