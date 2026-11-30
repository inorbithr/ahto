package p2p

import (
	"iter"
	"maps"
)

// layered is an immutable map in two layers: the keys changed since the last fold sit in
// top, over a base that is shared, never written, by every snapshot since that fold. A
// snapshot after one entry so copies the small top, not the whole map; once top outgrows
// the square root of base the two fold into a new base. That keeps an append O(√n)
// amortized and a read two lookups at most.
type layered[K comparable, V any] struct{ base, top map[K]V }

// get is the value of k, top first.
func (m layered[K, V]) get(k K) (V, bool) {
	if v, ok := m.top[k]; ok {
		return v, true
	}
	v, ok := m.base[k]
	return v, ok
}

// all walks every key once, top first.
func (m layered[K, V]) all() iter.Seq2[K, V] {
	return func(yield func(K, V) bool) {
		for k, v := range m.top {
			if !yield(k, v) {
				return
			}
		}
		for k, v := range m.base {
			if _, ok := m.top[k]; !ok && !yield(k, v) {
				return
			}
		}
	}
}

// len is the number of keys.
func (m layered[K, V]) len() int {
	n := len(m.base)
	for k := range m.top {
		if _, ok := m.base[k]; !ok {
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
	if t := len(m.top) + len(changed); t > max(64, isqrt(len(m.base))) {
		base := maps.Clone(m.base)
		if base == nil {
			base = make(map[K]V, t)
		}
		maps.Copy(base, m.top)
		for k := range changed {
			base[k] = val(k)
		}
		return layered[K, V]{base: base}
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
	return layered[K, V]{base: base}
}

// getString is get for a map by string with a []byte key, without converting it: the
// conversion stays inside the index expressions, where it does not allocate.
func getString[V any](m layered[string, V], k []byte) (V, bool) {
	if v, ok := m.top[string(k)]; ok {
		return v, true
	}
	v, ok := m.base[string(k)]
	return v, ok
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
