package function

import (
	"context"

	"github.com/apache/arrow-go/v18/arrow"

	"github.com/inorbithr/ahto/src/internal/lru"
)

// Key is what a cached output is keyed by: a function, its version and one input id. The
// input id is a row's blob_oid or commit_oid for on_blob and on_commit, else a digest of
// the whole request. A new module is a new version, so its outputs are new keys.
type Key struct {
	Function string
	Version  string
	// Repo is the repository id the run read, so one repository's rows (a blob it does
	// not have, say) never answer another's.
	Repo  string
	Input string
	// Args is a digest of a row-keyed run's args, "" without any. The derive stage runs
	// with none; a caller that passes args to an on_blob function gets its own entries.
	Args string
}

// Cache holds the output rows of an input, so a function never runs twice on the same
// input. An input that gave no rows is cached as a record of none.
//
// MemoryCache is the only one so far; the lake's store, the function's own Parquet table
// keyed by the id column, comes with the crawl's derive stage (atlas/rfc/0007, Built).
type Cache interface {
	// Get returns the cached rows of k, retained for the caller, and whether there were any.
	Get(ctx context.Context, k Key) (arrow.RecordBatch, bool, error)
	// Put caches the rows of k. The cache retains rec; the caller still releases its own.
	Put(ctx context.Context, k Key, rec arrow.RecordBatch) error
}

// MemoryCache is a Cache in memory for on_call runs in one process and for tests. It is
// the one lru cache with a byte bound: it drops the least recently used entries past the
// bound and releases each record it lets go (atlas/rfc/0043).
type MemoryCache struct {
	c *lru.Cache[arrow.RecordBatch]
}

// NewMemoryCache returns an empty MemoryCache with no bound; it keeps every entry until Close.
func NewMemoryCache() *MemoryCache { return NewMemoryCacheBytes(0) }

// NewMemoryCacheBytes returns an empty MemoryCache that keeps at most n bytes of records
// (and keys); n of 0 or less is no bound. A record larger than an eighth of n is not kept.
func NewMemoryCacheBytes(n int64) *MemoryCache {
	return &MemoryCache{c: lru.NewWith(lru.Options[arrow.RecordBatch]{
		Bytes: n,
		Size:  func(r arrow.RecordBatch) int64 { return recordSize(r) },
		// Every way out of the cache (eviction, replace, refusal, Purge) gives back the
		// reference Put took.
		Evicted: func(_ string, r arrow.RecordBatch) { r.Release() },
	})}
}

// recordSize is the bytes of a record's buffers, children and dictionaries included. It is
// arrow/util.TotalRecordSize without that package, which needs a module ahto does not
// otherwise use (go-strcase).
func recordSize(r arrow.RecordBatch) int64 {
	var n int64
	for _, col := range r.Columns() {
		n += dataSize(col.Data())
	}
	return n
}

func dataSize(d arrow.ArrayData) int64 {
	var n int64
	for _, b := range d.Buffers() {
		if b != nil {
			n += int64(b.Len())
		}
	}
	for _, c := range d.Children() {
		n += dataSize(c)
	}
	if d.DataType().ID() == arrow.DICTIONARY {
		n += dataSize(d.Dictionary())
	}
	return n
}

// key joins the five fields with a byte that cannot appear in any of them.
func (k Key) key() string {
	return k.Function + "\x00" + k.Version + "\x00" + k.Repo + "\x00" + k.Input + "\x00" + k.Args
}

// Get implements Cache. It retains the record inside the cache's lock, so a concurrent
// eviction cannot release it first.
func (c *MemoryCache) Get(_ context.Context, k Key) (arrow.RecordBatch, bool, error) {
	var rec arrow.RecordBatch
	ok := c.c.GetFunc(k.key(), func(r arrow.RecordBatch) {
		r.Retain()
		rec = r
	})
	return rec, ok, nil
}

// Put implements Cache.
func (c *MemoryCache) Put(_ context.Context, k Key, rec arrow.RecordBatch) error {
	rec.Retain()
	c.c.Add(k.key(), rec)
	return nil
}

// Len is the number of cached inputs.
func (c *MemoryCache) Len() int { return c.c.Stats().Entries }

// Stats is what the cache holds and how it was used.
func (c *MemoryCache) Stats() lru.Stats { return c.c.Stats() }

// Close releases every entry.
func (c *MemoryCache) Close() { c.c.Purge() }
