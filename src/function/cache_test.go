package function

import (
	"fmt"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"

	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
)

func cacheRecord(mem memory.Allocator, n int) arrow.RecordBatch {
	schema := arrow.NewSchema([]arrow.Field{{Name: "s", Type: arrow.BinaryTypes.String}}, nil)
	b := array.NewRecordBuilder(mem, schema)
	defer b.Release()
	for range n {
		b.Field(0).(*array.StringBuilder).Append(strings.Repeat("x", 100))
	}
	return b.NewRecordBatch()
}

// A MemoryCache with a byte bound drops the least recently used records and releases each
// one it lets go, so nothing leaks after Close.
func TestMemoryCacheEvictsAndReleases(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.DefaultAllocator)
	defer mem.AssertSize(t, 0)
	const bound = 80 << 10
	c := NewMemoryCacheBytes(bound)
	for i := range 64 {
		rec := cacheRecord(mem, 50) // about 5 KiB each
		if err := c.Put(t.Context(), Key{Function: "f", Input: fmt.Sprint(i)}, rec); err != nil {
			t.Fatal(err)
		}
		rec.Release()
		if b := c.Stats().Bytes; b > bound {
			t.Fatalf("after %d puts the cache holds %d bytes, bound %d", i+1, b, bound)
		}
	}
	if n := c.Len(); n == 0 || n >= 64 {
		t.Fatalf("Len = %d, want some but not all", n)
	}
	if _, ok, _ := c.Get(t.Context(), Key{Function: "f", Input: "0"}); ok {
		t.Error("the oldest record is still cached")
	}
	got, ok, _ := c.Get(t.Context(), Key{Function: "f", Input: "63"})
	if !ok {
		t.Fatal("the newest record is gone")
	}
	got.Release()
	// A record over an eighth of the bound is refused, and released.
	big := cacheRecord(mem, 600)
	_ = c.Put(t.Context(), Key{Function: "f", Input: "big"}, big)
	big.Release()
	if _, ok, _ := c.Get(t.Context(), Key{Function: "f", Input: "big"}); ok {
		t.Error("a record over an eighth of the bound was kept")
	}
	// A replaced key releases its old record.
	r2 := cacheRecord(mem, 10)
	_ = c.Put(t.Context(), Key{Function: "f", Input: "63"}, r2)
	r2.Release()
	c.Close()
}

// Every field of a Key makes a different entry.
func TestMemoryCacheKeyFields(t *testing.T) {
	c := NewMemoryCache()
	defer c.Close()
	rec := cacheRecord(memory.DefaultAllocator, 1)
	defer rec.Release()
	for _, k := range []Key{{Function: "a"}, {Version: "a"}, {Repo: "a"}, {Input: "a"}, {Args: "a"}} {
		_ = c.Put(t.Context(), k, rec)
	}
	if c.Len() != 5 {
		t.Fatalf("Len = %d, want 5", c.Len())
	}
}

// The built-in answer cache never holds more than its byte bound.
func TestBatchCacheByteBound(t *testing.T) {
	const bound = 32 << 10
	c := newBatchCache(4096, bound)
	for i := range 500 {
		c.put(fmt.Sprint("k", i), &functionv1.Batch{Rows: 1, Columns: []*functionv1.Column{{Name: strings.Repeat("c", 1000)}}})
		if b := c.c.Stats().Bytes; b > bound {
			t.Fatalf("after %d puts the cache holds %d bytes, bound %d", i+1, b, bound)
		}
	}
	if s := c.c.Stats(); s.Entries == 0 || s.Entries >= 500 {
		t.Fatalf("entries = %d", s.Entries)
	}
	if _, ok := c.get("k0"); ok {
		t.Error("the oldest answer is still cached")
	}
	if _, ok := c.get("k499"); !ok {
		t.Error("the newest answer is gone")
	}
}
