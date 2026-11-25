package source

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"sync"

	"github.com/0x19/ahto/src/protocol"
)

// cacheEntries is how many answers a state keeps. The answers of GetTree, GetFile,
// ListHistory and GetCommit never change for one manifest, so the cache lives as long as
// the state.
const cacheEntries = 1024

// keptEntries is how many answers the server keeps across manifests (Server.kept): code
// scans and security analyses by commit, repository stats by snapshot. A new manifest
// that leaves a repository's snapshot as it was (a sync that found nothing new) reads
// none of them again.
const keptEntries = 256

// lru is a cache of answers that drops the least recently used.
type lru struct {
	mu    sync.Mutex
	max   int
	order *list.List // front is the most recent
	items map[string]*list.Element
}

type lruItem struct {
	key string
	val any
}

func newLRU(n int) *lru {
	return &lru{max: n, order: list.New(), items: map[string]*list.Element{}}
}

func (c *lru) get(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(el)
	return el.Value.(*lruItem).val, true
}

// getOrAdd is the value of key, mk's value added first when there is none.
func (c *lru) getOrAdd(key string, mk func() any) any {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.order.MoveToFront(el)
		return el.Value.(*lruItem).val
	}
	v := mk()
	c.put(key, v)
	return v
}

// del drops key.
func (c *lru) del(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.order.Remove(el)
		delete(c.items, key)
	}
}

func (c *lru) add(key string, val any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.put(key, val)
}

// put is add with c.mu held.
func (c *lru) put(key string, val any) {
	if el, ok := c.items[key]; ok {
		el.Value.(*lruItem).val = val
		c.order.MoveToFront(el)
		return
	}
	c.items[key] = c.order.PushFront(&lruItem{key: key, val: val})
	for c.order.Len() > c.max {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.items, last.Value.(*lruItem).key)
	}
}

// immutableRoutes are the REST routes whose answer never changes: they take a full
// commit id. Resolve, ListRepositories, GetUpkeep (its answer moves with as_of),
// RunQuery and WatchSnapshots are not among them.
var immutableRoutes = map[string]bool{
	"/v1/source/tree":          true,
	"/v1/source/file":          true,
	"/v1/source/history":       true,
	"/v1/source/commit":        true,
	"/v1/source/files/find":    true,
	"/v1/source/activity":      true,
	"/v1/source/syntax":        true,
	"/v1/source/files/stats":   true,
	"/v1/source/files/summary": true,
	"/v1/source/authors":       true,
	"/v1/source/blame":         true,
}

// restSurface is the gateway's REST surface with the immutable cache headers and an
// ETag on the answers of immutableRoutes.
func (s *Server) restSurface() protocol.Surface {
	return protocol.NewSurface(protocol.SurfaceREST, "/", func(g *protocol.Gateway) http.Handler {
		next := g.RESTHandler()
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || !immutableRoutes[r.URL.Path] {
				next.ServeHTTP(w, r)
				return
			}
			etag := s.etag(r)
			if matchETag(r.Header.Get("If-None-Match"), etag) {
				w.Header().Set("ETag", etag)
				w.Header().Set("Cache-Control", immutable)
				w.WriteHeader(http.StatusNotModified)
				return
			}
			next.ServeHTTP(&cacheWriter{ResponseWriter: w, etag: etag}, r)
		})
	})
}

// etag names a REST answer: the same request to the same lake and ahto version always
// gets the same answer.
func (s *Server) etag(r *http.Request) string {
	lakeID := ""
	if st := s.peek(); st != nil {
		lakeID = st.lakeID
	}
	sum := sha256.Sum256([]byte(s.version + "\x00" + lakeID + "\x00" + r.URL.RequestURI()))
	return `"` + hex.EncodeToString(sum[:16]) + `"`
}

// cacheWriter adds the cache headers to a 200 answer only, so an error is never cached.
type cacheWriter struct {
	http.ResponseWriter
	etag  string
	wrote bool
}

func (c *cacheWriter) WriteHeader(code int) {
	if !c.wrote {
		c.wrote = true
		if code == http.StatusOK {
			c.Header().Set("Cache-Control", immutable)
			c.Header().Set("ETag", c.etag)
		}
	}
	c.ResponseWriter.WriteHeader(code)
}

func (c *cacheWriter) Write(b []byte) (int, error) {
	if !c.wrote {
		c.WriteHeader(http.StatusOK)
	}
	return c.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the writer below.
func (c *cacheWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }
