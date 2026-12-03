package lru

import (
	"fmt"
	"sync"
	"testing"
)

func keys(c *Cache[int]) string {
	s := ""
	for el := c.order.Front(); el != nil; el = el.Next() {
		s += el.Value.(*item[int]).key
	}
	return s
}

func TestOrder(t *testing.T) {
	type op struct {
		do, key string
		val     int
	}
	for _, tc := range []struct {
		name string
		max  int
		ops  []op
		want string // keys, most recent first
	}{
		{"capacity drops the oldest", 2, []op{{"add", "a", 1}, {"add", "b", 2}, {"add", "c", 3}}, "cb"},
		{"get moves to front", 2, []op{{"add", "a", 1}, {"add", "b", 2}, {"get", "a", 0}, {"add", "c", 3}}, "ca"},
		{"update moves to front", 2, []op{{"add", "a", 1}, {"add", "b", 2}, {"add", "a", 9}, {"add", "c", 3}}, "ca"},
		{"peek keeps the order", 2, []op{{"add", "a", 1}, {"add", "b", 2}, {"peek", "a", 0}, {"add", "c", 3}}, "cb"},
		{"add if absent keeps place and value", 2, []op{{"add", "a", 1}, {"add", "b", 2}, {"absent", "a", 9}, {"add", "c", 3}}, "cb"},
		{"add if absent inserts", 2, []op{{"absent", "a", 1}, {"absent", "b", 2}, {"absent", "c", 3}}, "cb"},
		{"del frees a slot", 2, []op{{"add", "a", 1}, {"add", "b", 2}, {"del", "a", 0}, {"add", "c", 3}}, "cb"},
		{"del of a missing key", 1, []op{{"del", "x", 0}, {"add", "a", 1}}, "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := New[int](tc.max)
			for _, o := range tc.ops {
				switch o.do {
				case "add":
					c.Add(o.key, o.val)
				case "get":
					c.Get(o.key)
				case "peek":
					c.Peek(o.key)
				case "absent":
					c.AddIfAbsent(o.key, o.val)
				case "del":
					c.Del(o.key)
				}
			}
			if got := keys(c); got != tc.want {
				t.Errorf("order %q, want %q", got, tc.want)
			}
			if len(c.items) != c.order.Len() || c.order.Len() > tc.max {
				t.Errorf("items %d, list %d, max %d", len(c.items), c.order.Len(), tc.max)
			}
		})
	}
}

func TestValues(t *testing.T) {
	c := New[int](2)
	c.Add("a", 1)
	c.Add("a", 2)
	if v, ok := c.Get("a"); !ok || v != 2 {
		t.Errorf("Get = %d, %v; want the update", v, ok)
	}
	c.AddIfAbsent("a", 3)
	if v, _ := c.Peek("a"); v != 2 {
		t.Errorf("AddIfAbsent replaced the value: %d", v)
	}
	if v, ok := c.Get("zz"); ok || v != 0 {
		t.Errorf("a miss gave %d, %v", v, ok)
	}
	made := 0
	mk := func() int { made++; return made }
	if first, again := c.GetOrAdd("d", mk), c.GetOrAdd("d", mk); first != 1 || again != 1 || made != 1 {
		t.Errorf("GetOrAdd made %d values, want 1", made)
	}
	c.GetOrAdd("e", mk)
	if _, ok := c.Peek("a"); ok {
		t.Error("GetOrAdd did not evict over the capacity")
	}
	c.Del("d")
	if _, ok := c.Get("d"); ok {
		t.Error("Del kept the entry")
	}
}

func TestConcurrent(t *testing.T) {
	c := New[int](8)
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				k := fmt.Sprint(i % 20)
				c.Add(k, i)
				c.Get(k)
				c.Peek(k)
				c.GetOrAdd(k, func() int { return i })
				c.AddIfAbsent(k, i)
				if i%7 == 0 {
					c.Del(k)
				}
			}
		}()
	}
	wg.Wait()
	if c.order.Len() > 8 || len(c.items) != c.order.Len() {
		t.Errorf("after races: items %d, list %d", len(c.items), c.order.Len())
	}
}

func TestOldest(t *testing.T) {
	c := New[int](10)
	c.Add("a", 1)
	c.Add("b", 2)
	c.Add("c", 3)
	c.Get("a") // a is now the most recent
	var order string
	c.Oldest(func(k string, _ int) bool { order += k; return true })
	if order != "bca" {
		t.Errorf("order %q, want bca", order)
	}
	order = ""
	c.Oldest(func(k string, _ int) bool { order += k; return false })
	if order != "b" {
		t.Errorf("stop after one: %q", order)
	}
}

// TestBytes is RFC 0043 D2: a byte bound evicts the least recent entries until the bytes
// fit, a value over an eighth of the bound is never kept, and every value the cache lets
// go reaches Evicted exactly once.
func TestBytes(t *testing.T) {
	const w = Overhead + 1 + 100 // one-letter key, value size 100
	gone := map[string]int{}
	c := NewWith(Options[int]{
		Bytes:   16 * w,
		Size:    func(v int) int64 { return int64(v) },
		Evicted: func(k string, _ int) { gone[k]++ },
	})
	all := "abcdefghijklmnop"
	for _, k := range all {
		c.Add(string(k), 100)
	}
	if s := c.Stats(); s.Entries != 16 || s.Bytes != 16*w {
		t.Fatalf("full: %+v", s)
	}
	c.Get("a") // a is now the most recent; b is the oldest
	c.Add("q", 100)
	if _, ok := c.Peek("b"); ok || gone["b"] != 1 {
		t.Fatalf("b not evicted: %v", gone)
	}
	// One entry twice the size (exactly an eighth of the bound) pushes out c and d.
	c.Add("r", 2*w-Overhead-1)
	if gone["c"] != 1 || gone["d"] != 1 || gone["e"] != 0 || c.Stats().Bytes > 16*w {
		t.Fatalf("after r: %v %+v", gone, c.Stats())
	}
	// Too heavy: never kept, handed straight back, and the stale value under its key goes.
	c.Add("e", 2*w)
	if _, ok := c.Peek("e"); ok || gone["e"] != 2 {
		t.Fatalf("heavy e: %v", gone)
	}
	// A replaced value is let go; the new one is weighed.
	before := c.Stats().Bytes
	c.Add("f", 50)
	if gone["f"] != 1 || c.Stats().Bytes != before-50 {
		t.Fatalf("replace f: %v %d", gone, c.Stats().Bytes)
	}
	before = c.Stats().Bytes
	c.Del("g")
	if gone["g"] != 1 || c.Stats().Bytes != before-w {
		t.Fatalf("del g: %v %+v", gone, c.Stats())
	}
	c.Purge()
	if s := c.Stats(); s.Entries != 0 || s.Bytes != 0 {
		t.Fatalf("purge: %+v", s)
	}
	for k, n := range gone {
		if n > 2 || (n == 2 && k != "e" && k != "f") {
			t.Fatalf("%s evicted %d times", k, n)
		}
	}
}

// TestBothBounds: the count and the byte bound each hold, whichever is reached first.
func TestBothBounds(t *testing.T) {
	c := NewWith(Options[int]{Entries: 3, Bytes: 1 << 20, Size: func(v int) int64 { return int64(v) }})
	for i := range 5 {
		c.Add(fmt.Sprint(i), 1)
	}
	if keys(c) != "432" {
		t.Fatalf("count bound: %q", keys(c))
	}
	c.Add("big", 1<<17-200) // the bytes, not the count, now force 2 and 3 out
	c.Add("big2", 1<<17-200)
	if s := c.Stats(); s.Bytes > 1<<20 || s.Entries > 3 {
		t.Fatalf("bounds: %+v", s)
	}
}

// TestStats counts hits and misses on every read.
func TestStats(t *testing.T) {
	c := New[int](4)
	c.Add("a", 1)
	c.Get("a")
	c.Peek("a")
	c.Get("x")
	c.GetOrAdd("y", func() int { return 2 })
	c.GetOrAdd("y", func() int { return 3 })
	if s := c.Stats(); s.Hits != 3 || s.Misses != 2 || s.Entries != 2 {
		t.Fatalf("stats %+v", s)
	}
}

// TestGetFunc runs fn under the lock on a hit, moves the entry to the front, and counts
// the hit; a miss does not call fn.
func TestGetFunc(t *testing.T) {
	c := New[int](2)
	c.Add("a", 1)
	c.Add("b", 2)
	got := 0
	if !c.GetFunc("a", func(v int) { got = v }) || got != 1 {
		t.Fatalf("GetFunc a = %d", got)
	}
	if c.GetFunc("x", func(int) { t.Fatal("fn called on a miss") }) {
		t.Fatal("GetFunc x hit")
	}
	c.Add("c", 3) // b is now the oldest
	if keys(c) != "ca" {
		t.Fatalf("order %q", keys(c))
	}
	if s := c.Stats(); s.Hits != 1 || s.Misses != 1 {
		t.Fatalf("stats %+v", s)
	}
}

// TestMaxValue: MaxValue raises the heaviest entry kept above an eighth of Bytes, and a
// value over MaxValue is still refused.
func TestMaxValue(t *testing.T) {
	const bound = 1000
	c := NewWith(Options[int]{Bytes: bound, MaxValue: bound, Size: func(v int) int64 { return int64(v) }})
	c.Add("half", bound/2)
	if _, ok := c.Peek("half"); !ok {
		t.Fatal("a value of half the bound was refused under MaxValue = Bytes")
	}
	c.Add("over", bound)
	if _, ok := c.Peek("over"); ok {
		t.Fatal("a value over MaxValue was kept")
	}
	if _, ok := c.Peek("half"); !ok {
		t.Fatal("a refused value pushed out the one kept")
	}
}
