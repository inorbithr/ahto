package source

import (
	"net/http"
	"net/url"

	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/digest"
	lrucache "github.com/inorbithr/ahto/src/internal/lru"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
)

// cacheEntries is how many answers a state keeps. The answers of GetTree, GetFile,
// ListHistory and GetCommit never change for one manifest, so the cache lives as long as
// the state.
const cacheEntries = 1024

// keptEntries is how many answers the server keeps across manifests (Server.kept): code
// scans and security analyses by commit, repository stats by Version, file answers by
// Version and commit. A new manifest that leaves a repository's Version as it was (a
// sync that found nothing new, a crawl of another repository) reads none of them again.
const keptEntries = 1024

// bigScanBytes holds the largest code scan: query.MaxCodeFindings and what its workers still had.
const bigScanBytes = 48 << 20

// lru is a cache of answers that drops the least recently used, past n entries or past
// bytes of memory together (bytes of 0 or less: no byte bound; answer_memory, RFC 0043).
type lru struct{ c *lrucache.Cache[any] }

func newLRU(n int, bytes int64) *lru {
	return &lru{c: lrucache.NewWith(lrucache.Options[any]{Entries: n, Bytes: bytes, Size: sizeOf})}
}

// newWholeLRU is newLRU that keeps a value as heavy as all of bytes, for a cache of a few
// large values: newLRU refuses a value over an eighth of bytes, and a refused code index
// is built again by every search.
func newWholeLRU(n int, bytes int64) *lru {
	return &lru{c: lrucache.NewWith(lrucache.Options[any]{Entries: n, Bytes: bytes, MaxValue: bytes, Size: sizeOf})}
}

// unknownSize is what a value of a type sizeOf does not know is taken to weigh.
const unknownSize = 512

// sizer is a cached value that knows its own size, for a type that is not a proto message.
type sizer interface{ cacheSize() int64 }

// sizeOf is the bytes an answer takes: a proto message by its wire size, bytes and a
// string by their length, a slice of those (the pieces of a time-lapse) by the sum, a
// sizer by its word, anything else unknownSize.
func sizeOf(v any) int64 {
	switch v := v.(type) {
	case proto.Message:
		return int64(proto.Size(v))
	case []byte:
		return int64(len(v))
	case string:
		return int64(len(v))
	case sizer:
		return v.cacheSize()
	case *query.CodeScan:
		return unknownSize + findingsSize(v.Findings)
	case []any:
		var n int64
		for _, e := range v {
			n += sizeOf(e)
		}
		return n
	case []*sourcev1.StreamTimeLapseResponse:
		var n int64
		for _, m := range v {
			n += int64(proto.Size(m))
		}
		return n
	}
	return unknownSize
}

func (c *lru) get(key string) (any, bool) { return c.c.Get(key) }

// getOrAdd is the value of key, mk's value added first when there is none.
func (c *lru) getOrAdd(key string, mk func() any) any { return c.c.GetOrAdd(key, mk) }

// del drops key.
func (c *lru) del(key string) { c.c.Del(key) }

func (c *lru) add(key string, val any) { c.c.Add(key, val) }

// immutableRoutes are the REST routes whose answer never changes when they are given
// full commit ids (fixedCommit) and the repository's history was never cut (etag).
// Resolve, ListRepositories, GetUpkeep (its answer moves with as_of), RunQuery and
// WatchSnapshots are not among them.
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
//
// With sign-in on, a conditional request goes through the call.
func (s *Server) restSurface() protocol.Surface {
	return protocol.NewInvokingSurface(protocol.SurfaceREST, "/", func(g *protocol.Gateway) http.Handler {
		next := g.RESTHandler()
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || !immutableRoutes[r.URL.Path] || !fixedCommit(r.URL.Query()) {
				next.ServeHTTP(w, r)
				return
			}
			etag, cache := s.etag(g, r, r.URL.Query().Get("repo"))
			if etag != "" && !g.Authorizing() && matchETag(r.Header.Get("If-None-Match"), etag) {
				w.Header().Set("ETag", etag)
				cache(w.Header())
				w.WriteHeader(http.StatusNotModified)
				return
			}
			next.ServeHTTP(&cacheWriter{ResponseWriter: w, cache: cache, etag: etag}, r)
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

// etag names a REST answer about repo, and cache sets how long a browser may keep it. The same request to the same lake
// and ahto version always gets the same answer, but for a repository whose history a crawl with a depth cut: a later
// crawl brings older commits of the same commit id. Its answers have its Version in the name, and are asked for again.
//
// So are those of a repository this state does not name: the call may find it by the commit (repoOf), or in a newer
// state. Their name has the state's position, and without a state they have none. cache looks when the answer is
// written, so at the state that answered or a later one, and at the sign-in that let r in.
func (s *Server) etag(g *protocol.Gateway, r *http.Request, repo string) (etag string, cache func(http.Header)) {
	cache = func(h http.Header) {
		if q := s.peek().known(repo); q != nil && !q.MayGrow() {
			g.SetImmutable(r.Context(), h)
			return
		}
		g.SetRevalidate(r.Context(), h)
	}
	st := s.peek()
	if st == nil || st.engine == nil { // no lake yet, one that cannot be read, or closing: the call says so
		return "", cache
	}
	version := ""
	if q := st.known(repo); q == nil {
		version = "\x00" + st.engine.Snapshot()
	} else if q.MayGrow() {
		version = "\x00" + q.Version()
	}
	return `"` + digest.Hex(16, []byte(s.version+"\x00"+st.lakeID+"\x00"+r.URL.RequestURI()+version)) + `"`, cache
}

// known is the repository that name selects in this state, nil when it selects none.
func (st *state) known(name string) *query.Repo {
	if st == nil || st.catalog == nil {
		return nil
	}
	row, err := st.catalog.Select(name, "repo")
	if err != nil {
		return nil
	}
	return st.repos[row.RepoID]
}

// cacheWriter adds the cache headers to a 200 answer only, so an error is never cached:
// what cache sets, nothing when it is nil, and an ETag when there is one.
type cacheWriter struct {
	http.ResponseWriter
	cache func(http.Header) // sets how long the answer may be kept
	etag  string
	wrote bool
}

func (c *cacheWriter) WriteHeader(code int) {
	if !c.wrote {
		c.wrote = true
		if code == http.StatusOK && c.cache != nil {
			c.cache(c.Header())
		}
		if code == http.StatusOK && c.etag != "" {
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
