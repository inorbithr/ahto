package function

import (
	"context"
	"sync"

	"github.com/apache/arrow-go/v18/arrow"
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

// MemoryCache is a Cache in memory, for tests and for on_call runs in one process. It
// keeps every entry until Close.
type MemoryCache struct {
	mu sync.Mutex
	m  map[Key]arrow.RecordBatch
}

// NewMemoryCache returns an empty MemoryCache.
func NewMemoryCache() *MemoryCache { return &MemoryCache{m: map[Key]arrow.RecordBatch{}} }

// Get implements Cache.
func (c *MemoryCache) Get(_ context.Context, k Key) (arrow.RecordBatch, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rec, ok := c.m[k]
	if ok {
		rec.Retain()
	}
	return rec, ok, nil
}

// Put implements Cache.
func (c *MemoryCache) Put(_ context.Context, k Key, rec arrow.RecordBatch) error {
	rec.Retain()
	c.mu.Lock()
	defer c.mu.Unlock()
	if old, ok := c.m[k]; ok {
		old.Release()
	}
	c.m[k] = rec
	return nil
}

// Len is the number of cached inputs.
func (c *MemoryCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// Close releases every entry.
func (c *MemoryCache) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, rec := range c.m {
		rec.Release()
		delete(c.m, k)
	}
}
