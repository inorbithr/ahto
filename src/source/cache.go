package source

import (
	"net/http"
	"net/url"

	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/digest"
	lrucache "github.com/inorbithr/ahto/src/internal/lru"
	"github.com/inorbithr/ahto/src/protocol"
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
type lru struct{ c *lrucache.Cache[any] }

func newLRU(n int) *lru { return &lru{c: lrucache.New[any](n)} }

func (c *lru) get(key string) (any, bool) { return c.c.Get(key) }

// getOrAdd is the value of key, mk's value added first when there is none.
func (c *lru) getOrAdd(key string, mk func() any) any { return c.c.GetOrAdd(key, mk) }

// del drops key.
func (c *lru) del(key string) { c.c.Del(key) }

func (c *lru) add(key string, val any) { c.c.Add(key, val) }

// immutableRoutes are the REST routes whose answer never changes when they are given
// full commit ids (fixedCommit). Resolve, ListRepositories, GetUpkeep (its answer moves with as_of),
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
			if r.Method != http.MethodGet || !immutableRoutes[r.URL.Path] || !fixedCommit(r.URL.Query()) {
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

// fixedCommit is whether a request names its commits by full id, so its answer never
// changes. A branch, a tag, HEAD, a short id or no commit moves with the next crawl.
func fixedCommit(q url.Values) bool {
	if _, _, err := git.ParseOID(q.Get("commit")); err != nil {
		return false
	}
	if from := q.Get("from_commit"); from != "" {
		if _, _, err := git.ParseOID(from); err != nil {
			return false
		}
	}
	return true
}

// etag names a REST answer: the same request to the same lake and ahto version always
// gets the same answer.
func (s *Server) etag(r *http.Request) string {
	lakeID := ""
	if st := s.peek(); st != nil {
		lakeID = st.lakeID
	}
	return `"` + digest.Hex(16, []byte(s.version+"\x00"+lakeID+"\x00"+r.URL.RequestURI())) + `"`
}

// cacheWriter adds the cache headers to a 200 answer only, so an error is never cached,
// and none when etag is empty.
type cacheWriter struct {
	http.ResponseWriter
	etag  string
	wrote bool
}

func (c *cacheWriter) WriteHeader(code int) {
	if !c.wrote {
		c.wrote = true
		if code == http.StatusOK && c.etag != "" {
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
	return c.ResponseWriter.Write(b) //nolint:gosec // G705: REST JSON or Arrow IPC, each served with its content type and nosniff
}

// Unwrap lets http.ResponseController reach the writer below.
func (c *cacheWriter) Unwrap() http.ResponseWriter { return c.ResponseWriter }
