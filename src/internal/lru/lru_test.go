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
