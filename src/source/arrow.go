package source

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/0x19/ahto/src/adapters/arrow"
	"github.com/0x19/ahto/src/protocol"
	"github.com/0x19/ahto/src/query"
)

// arrowPath is where the Arrow surface is mounted.
const arrowPath = "/arrow/v1/"

// arrowRoutes are the named queries of the Arrow surface, by the last segment of the
// path. Each is the query of an rpc, so the surface streams every row the rpc pages.
var arrowRoutes = map[string]func(ctx context.Context, r *query.Repo, commit string, q url.Values) (query.Named, error){
	// The files of FindFiles: path, kind, mode, oid.
	"files": func(ctx context.Context, r *query.Repo, commit string, q url.Values) (query.Named, error) {
		c, err := commitArg(commit)
		if err != nil {
			return query.Named{}, err
		}
		return r.FindQuery(ctx, c, q.Get("text"))
	},
	// The buckets of GetActivity: start (Unix seconds), commits, authors.
	"activity": func(ctx context.Context, r *query.Repo, commit string, q url.Values) (query.Named, error) {
		c, err := commitArg(commit)
		if err != nil {
			return query.Named{}, err
		}
		return r.ActivityQuery(ctx, c, q.Get("path"), q.Get("bucket"))
	},
}

// arrowSurface serves the full answers of FindFiles and GetActivity as Arrow IPC
// streams: GET /arrow/v1/<repo>/files?commit=<id>&text=<text> and
// GET /arrow/v1/<repo>/activity?commit=<id>&path=<path>&bucket=<bucket>. They take a
// full commit id, so they carry the immutable cache headers and an ETag as /raw does.
func (s *Server) arrowSurface() protocol.Surface {
	return protocol.NewSurface("arrow", arrowPath, func(*protocol.Gateway) http.Handler { return http.HandlerFunc(s.arrow) })
}

func (s *Server) arrow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		protocol.Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "the route does not take " + r.Method}.Write(w)
		return
	}
	// The handler sees <repo>/<route>, with or without the leading slash.
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	i := strings.LastIndex(rest, "/")
	route, ok := arrowRoutes[rest[i+1:]]
	if i <= 0 || !ok {
		protocol.FromError(status.Error(codes.NotFound, "the path is not /arrow/v1/<repo>/files or /arrow/v1/<repo>/activity")).Write(w)
		return
	}
	repo, err := url.PathUnescape(rest[:i])
	if err != nil {
		protocol.FromError(status.Error(codes.InvalidArgument, "the repository in the path is not escaped right")).Write(w)
		return
	}
	etag := s.etag(r)
	if matchETag(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", immutable)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	ctx := r.Context()
	st, release, err := s.acquire(ctx)
	if err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	defer release()
	repoQ, err := st.repo(repo)
	if err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	q := r.URL.Query()
	n, err := route(ctx, repoQ, q.Get("commit"), q)
	if err != nil {
		protocol.FromError(grpcError(err)).Write(w)
		return
	}
	defer n.Release()
	rows, err := repoQ.Arrow(ctx, n)
	if err != nil {
		protocol.FromError(grpcError(err)).Write(w)
		return
	}
	defer rows.Release()
	w.Header().Set("Content-Type", arrow.ContentType)
	cw := &cacheWriter{ResponseWriter: w, etag: etag}
	if _, err := arrow.WriteIPC(cw, rows); err != nil {
		if !cw.wrote {
			protocol.FromError(grpcError(err)).Write(w)
			return
		}
		// The status and some bytes are sent: the client sees a stream cut short.
		s.logger.Warn().Err(err).Str("path", r.URL.Path).Msg("source: an Arrow stream failed after it started")
	}
}
