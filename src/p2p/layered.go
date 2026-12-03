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
func sorted[K ~string, V any]() layered[K, V] { return layered[K, V]{base: strStore[K, V](nil)} }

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

// strRec is one key and value of a strStore.
type strRec[K ~string, V any] struct {
	k K
	v V
}

// strStore is a store in a slice sorted by key, found by binary search.
type strStore[K ~string, V any] []strRec[K, V]

func cmpString(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// get is a lower-bound binary search with one string compare a step and no closure: it is
// on the Authorize path, twice (the binding, then its person).
func (s strStore[K, V]) get(k K) (v V, ok bool) {
	lo, hi := 0, len(s)
	for lo < hi {
		h := int(uint(lo+hi) >> 1)
		if s[h].k < k {
			lo = h + 1
		} else {
			hi = h
		}
	}
	if lo < len(s) && s[lo].k == k {
		return s[lo].v, true
	}
	return v, false
}

func (s strStore[K, V]) all() iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		for _, r := range s {
			if !yield(r.k, r.v) {
				return
			}
		}
	}
}

func (s strStore[K, V]) size() int { return len(s) }

func (s strStore[K, V]) fold(top map[K]V) store[K, V] {
	n := make(strStore[K, V], 0, len(s)+len(top))
	for k, v := range merge(s, top) {
		n = append(n, strRec[K, V]{k, v})
	}
	return n
}

// merge walks s and top by key, in order, top's value where both have a key.
func merge[K ~string, V any](s strStore[K, V], top map[K]V) iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		i := 0
		for _, k := range slices.Sorted(maps.Keys(top)) {
			for ; i < len(s) && s[i].k < k; i++ {
				if !yield(s[i].k, s[i].v) {
					return
				}
			}
			if i < len(s) && s[i].k == k {
				i++
			}
			if !yield(k, top[k]) {
				return
			}
		}
		for ; i < len(s); i++ {
			if !yield(s[i].k, s[i].v) {
				return
			}
		}
	}
}

// inOrder walks m by key, in order: the checkpoint writes its maps so.
func inOrder[K ~string, V any](m layered[K, V]) iter.Seq2[K, V] {
	base, ok := m.base.(strStore[K, V])
	if !ok && m.base != nil { // not sorted: sort a copy
		for k, v := range m.base.all() {
			base = append(base, strRec[K, V]{k, v})
		}
		slices.SortFunc(base, func(a, b strRec[K, V]) int { return cmpString(string(a.k), string(b.k)) })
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
