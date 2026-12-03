package p2p

import (
	"iter"
	"maps"
	"slices"
	"sort"
	"unsafe"
)

// layered is an immutable map in two layers: the keys changed since the last fold sit in
// top, over a base that is shared, never written, by every snapshot since that fold. A
// snapshot after one entry so copies the small top, not the whole map; once top outgrows
// the square root of base the two fold into a new base. That keeps an append O(√n)
// amortized and a read two lookups at most.
//
// The base is never written, so it need not be a hash map: for the persons' nodes and
// credentials it is a sorted slice (strStore), 40 bytes a binding with no control bytes or
// spare slots, where a Go map takes about twice that (#485).
type layered[K comparable, V any] struct {
	base store[K, V]
	top  map[K]V
}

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

func (s strStore[K, V]) get(k K) (v V, ok bool) {
	if i, ok := sort.Find(len(s), func(i int) int { return cmpString(string(k), string(s[i].k)) }); ok {
		return s[i].v, true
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
	add := slices.Sorted(maps.Keys(top))
	n := make(strStore[K, V], 0, len(s)+len(add))
	i := 0
	for _, k := range add {
		for i < len(s) && s[i].k < k {
			n = append(n, s[i])
			i++
		}
		if i < len(s) && s[i].k == k {
			i++
		}
		n = append(n, strRec[K, V]{k, top[k]})
	}
	return append(n, s[i:]...)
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

// next is m with every key in changed set to val(k); m is not changed.
func (m layered[K, V]) next(changed map[K]struct{}, val func(K) V) layered[K, V] {
	if len(changed) == 0 {
		return m
	}
	if t := len(m.top) + len(changed); t > max(64, isqrt(m.baseLen())) {
		add := make(map[K]V, t)
		maps.Copy(add, m.top)
		for k := range changed {
			add[k] = val(k)
		}
		if m.base == nil {
			return layered[K, V]{base: mapStore[K, V](add)}
		}
		return layered[K, V]{base: m.base.fold(add)}
	}
	top := make(map[K]V, len(m.top)+len(changed))
	maps.Copy(top, m.top)
	for k := range changed {
		top[k] = val(k)
	}
	return layered[K, V]{base: m.base, top: top}
}

// layer is the layered map of every key in src, by val.
func layer[K comparable, S, V any](src map[K]S, val func(K) V) layered[K, V] {
	base := make(map[K]V, len(src))
	for k := range src {
		base[k] = val(k)
	}
	return layered[K, V]{base: mapStore[K, V](base)}
}

// layerSorted is layer with the base a sorted slice, for a string key.
func layerSorted[K ~string, S, V any](src map[K]S, val func(K) V) layered[K, V] {
	base := make(strStore[K, V], 0, len(src))
	for k := range src {
		base = append(base, strRec[K, V]{k, val(k)})
	}
	slices.SortFunc(base, func(a, b strRec[K, V]) int { return cmpString(string(a.k), string(b.k)) })
	return layered[K, V]{base: base}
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
