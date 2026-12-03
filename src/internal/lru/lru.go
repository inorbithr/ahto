// Package lru is the one bounded in-memory cache: a map that drops the oldest entry once
// it holds more than its capacity, counted in entries, in bytes, or both (RFC 0043 D2).
// Get and Add move an entry to the front (least recently used goes first); Peek and
// AddIfAbsent leave the order alone, so a cache that only uses those drops in insertion
// order. It is safe for concurrent use.
package lru

import (
	"container/list"
	"sync"
)

// Overhead is the bytes an entry costs beyond its key and value: the list element, the
// item and the map slot, roughly.
const Overhead = 64

// Options bound a cache. A bound of zero or less is no bound of that kind.
type Options[V any] struct {
	// Entries is the most entries the cache keeps.
	Entries int
	// Bytes is the most bytes the cache keeps, each entry weighed as its key, Size of its
	// value and Overhead. A value heavier than MaxValue is not kept, so one huge answer
	// never flushes every small one.
	Bytes int64
	// MaxValue is the heaviest entry kept when Bytes bounds the cache; 0 or less is an
	// eighth of Bytes. A cache of a few large values (one code index per repository head)
	// sets it to Bytes, or it would refuse each of them and its callers rebuild them.
	MaxValue int64
	// Size weighs a value; nil weighs every value as 0, so only keys and Overhead count.
	Size func(V) int64
	// Evicted is called with each value the cache lets go: dropped as the oldest, replaced
	// under its key, deleted, purged, or refused as too heavy. It runs with the lock held
	// and must not call the cache.
	Evicted func(key string, val V)
}

// Stats is what a cache holds and how it was used.
type Stats struct {
	Entries      int
	Bytes        int64
	Hits, Misses uint64
}

// Cache keeps entries of V by string key within its Options.
type Cache[V any] struct {
	mu     sync.Mutex
	o      Options[V]
	bytes  int64
	hits   uint64
	misses uint64
	order  *list.List // front is the most recent
	items  map[string]*list.Element
}

type item[V any] struct {
	key    string
	val    V
	weight int64
}

// New is an empty cache that keeps n entries.
func New[V any](n int) *Cache[V] { return NewWith(Options[V]{Entries: n}) }

// NewWith is an empty cache with the bounds of o.
func NewWith[V any](o Options[V]) *Cache[V] {
	return &Cache[V]{o: o, order: list.New(), items: map[string]*list.Element{}}
}

// Get is the value of key, which becomes the most recent.
func (c *Cache[V]) Get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.lookup(key)
	if !ok {
		var zero V
		return zero, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*item[V]).val, true
}

// GetFunc is Get that calls fn with the value while the lock is still held, so fn can
// take a reference (retain a buffer) before a concurrent eviction releases it. fn must
// not call the cache.
func (c *Cache[V]) GetFunc(key string, fn func(V)) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.lookup(key)
	if !ok {
		return false
	}
	c.order.MoveToFront(el)
	fn(el.Value.(*item[V]).val)
	return true
}

// Peek is Get without touching the order.
func (c *Cache[V]) Peek(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.lookup(key)
	if !ok {
		var zero V
		return zero, false
	}
	return el.Value.(*item[V]).val, true
}

// GetOrAdd is the value of key, mk's value added first when there is none. mk runs with
// the lock held.
func (c *Cache[V]) GetOrAdd(key string, mk func() V) V {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.lookup(key); ok {
		c.order.MoveToFront(el)
		return el.Value.(*item[V]).val
	}
	v := mk()
	c.put(key, v)
	return v
}

// Add sets key to val and makes it the most recent, dropping the oldest entries over
// the bounds.
func (c *Cache[V]) Add(key string, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.put(key, val)
}

// AddIfAbsent is Add that leaves an existing key, its value and its place, as they are.
func (c *Cache[V]) AddIfAbsent(key string, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.items[key]; ok {
		return
	}
	c.put(key, val)
}

// Del drops key.
func (c *Cache[V]) Del(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.remove(el)
	}
}

// Purge drops every entry.
func (c *Cache[V]) Purge() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for el := c.order.Back(); el != nil; el = c.order.Back() {
		c.remove(el)
	}
}

// Stats is the cache's size now and its hits and misses so far.
func (c *Cache[V]) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return Stats{Entries: c.order.Len(), Bytes: c.bytes, Hits: c.hits, Misses: c.misses}
}

// Oldest calls fn for each entry from the least recent to the most recent until fn
// returns false. fn runs with the lock held and must not call the cache. A caller that
// bounds the cache by something the cache does not know (pinned blobs) uses it to pick
// what to Del.
func (c *Cache[V]) Oldest(fn func(key string, val V) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for el := c.order.Back(); el != nil; el = el.Prev() {
		it := el.Value.(*item[V])
		if !fn(it.key, it.val) {
			return
		}
	}
}

// lookup is the element of key, counted as a hit or a miss, with c.mu held.
func (c *Cache[V]) lookup(key string) (*list.Element, bool) {
	el, ok := c.items[key]
	if ok {
		c.hits++
	} else {
		c.misses++
	}
	return el, ok
}

// weigh is what an entry costs against Bytes.
func (c *Cache[V]) weigh(key string, val V) int64 {
	w := int64(len(key)) + Overhead
	if c.o.Size != nil {
		w += c.o.Size(val)
	}
	return w
}

// remove drops el and hands its value to Evicted, with c.mu held.
func (c *Cache[V]) remove(el *list.Element) {
	it := el.Value.(*item[V])
	c.order.Remove(el)
	delete(c.items, it.key)
	c.bytes -= it.weight
	if c.o.Evicted != nil {
		c.o.Evicted(it.key, it.val)
	}
}

// put is Add with c.mu held.
func (c *Cache[V]) put(key string, val V) {
	w := c.weigh(key, val)
	if c.o.Bytes > 0 && w > c.maxValue() {
		// Too heavy to keep: an older value under key would now be stale, so it goes too.
		if el, ok := c.items[key]; ok {
			c.remove(el)
		}
		if c.o.Evicted != nil {
			c.o.Evicted(key, val)
		}
		return
	}
	if el, ok := c.items[key]; ok {
		it := el.Value.(*item[V])
		old := it.val
		c.bytes += w - it.weight
		it.val, it.weight = val, w
		c.order.MoveToFront(el)
		if c.o.Evicted != nil {
			c.o.Evicted(key, old)
		}
	} else {
		c.items[key] = c.order.PushFront(&item[V]{key: key, val: val, weight: w})
		c.bytes += w
	}
	for c.order.Len() > 1 && c.over() {
		c.remove(c.order.Back())
	}
}

// maxValue is the heaviest entry put keeps when Bytes bounds the cache.
func (c *Cache[V]) maxValue() int64 {
	if c.o.MaxValue > 0 {
		return c.o.MaxValue
	}
	return c.o.Bytes / 8
}

// over says whether the cache holds more than its bounds, with c.mu held.
func (c *Cache[V]) over() bool {
	return (c.o.Entries > 0 && c.order.Len() > c.o.Entries) ||
		(c.o.Bytes > 0 && c.bytes > c.o.Bytes)
}
