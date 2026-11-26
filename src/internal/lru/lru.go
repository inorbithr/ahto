// Package lru is the one bounded in-memory cache: a map that drops the oldest entry once
// it holds more than its capacity. Get and Add move an entry to the front (least
// recently used goes first); Peek and AddIfAbsent leave the order alone, so a cache that
// only uses those drops in insertion order. It is safe for concurrent use.
package lru

import (
	"container/list"
	"sync"
)

// Cache keeps at most max entries of V by string key.
type Cache[V any] struct {
	mu    sync.Mutex
	max   int
	order *list.List // front is the most recent
	items map[string]*list.Element
}

type item[V any] struct {
	key string
	val V
}

// New is an empty cache that keeps n entries.
func New[V any](n int) *Cache[V] {
	return &Cache[V]{max: n, order: list.New(), items: map[string]*list.Element{}}
}

// Get is the value of key, which becomes the most recent.
func (c *Cache[V]) Get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		var zero V
		return zero, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*item[V]).val, true
}

// Peek is Get without touching the order.
func (c *Cache[V]) Peek(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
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
	if el, ok := c.items[key]; ok {
		c.order.MoveToFront(el)
		return el.Value.(*item[V]).val
	}
	v := mk()
	c.put(key, v)
	return v
}

// Add sets key to val and makes it the most recent, dropping the oldest entries over
// the capacity.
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
		c.order.Remove(el)
		delete(c.items, key)
	}
}

// Oldest calls fn for each entry from the least recent to the most recent until fn
// returns false. fn runs with the lock held and must not call the cache. A caller that
// bounds the cache by something other than the entry count (bytes) uses it to pick what
// to Del.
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

// put is Add with c.mu held.
func (c *Cache[V]) put(key string, val V) {
	if el, ok := c.items[key]; ok {
		el.Value.(*item[V]).val = val
		c.order.MoveToFront(el)
		return
	}
	c.items[key] = c.order.PushFront(&item[V]{key: key, val: val})
	for c.order.Len() > c.max {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.items, last.Value.(*item[V]).key)
	}
}
