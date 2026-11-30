package source

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
)

// arrowPath is where the Arrow surface is mounted.
const arrowPath = "/arrow/v1/"

// arrowRoutes are the named queries of the Arrow surface, by the last segment of the
// path. Each is the query of an rpc, so the surface streams every row the rpc pages.
var arrowRoutes = map[string]func(ctx context.Context, r *query.Repo, commit string, q url.Values) (query.Named, error){
	// The files of FindFiles: path, kind, mode, oid.
	"files": func(ctx context.Context, r *query.Repo, commit string, q url.Values) (query.Named, error) {
		c, err := commitArg(ctx, r, commit)
		if err != nil {
			return query.Named{}, err
		}
		return r.FindQuery(ctx, c, q.Get("text"))
	},
	// The buckets of GetActivity: start (Unix seconds), commits, authors, commit, author_ts
	// (Unix seconds) and first_commit. Takes path,
	// bucket, and since and until (RFC 3339 or Unix seconds).
	"activity": func(ctx context.Context, r *query.Repo, commit string, q url.Values) (query.Named, error) {
		c, err := commitArg(ctx, r, commit)
		if err != nil {
			return query.Named{}, err
		}
		rg, err := rangeParams(q)
		if err != nil {
			return query.Named{}, err
		}
		return r.ActivityQuery(ctx, c, q.Get("path"), q.Get("bucket"), rg)
	},
	// The files of ListFileStats, the code city: path, kind, size, lines, language,
	// commits, authors, last_commit, last_time (Unix seconds).
	"stats": func(ctx context.Context, r *query.Repo, commit string, q url.Values) (query.Named, error) {
		c, err := commitArg(ctx, r, commit)
		if err != nil {
			return query.Named{}, err
		}
		return r.StatsQuery(ctx, c, q.Get("path"))
	},
}

// queryRoute is the route of RunQuery on the Arrow surface. Its answer changes with the
// lake and its SQL may be long, so it takes POST too and is never cached.
const queryRoute = "query"

// maxQueryBytes is the largest SQL the query route reads from a POST body.
const maxQueryBytes = 1 << 20

// arrowSurface serves the full answers of FindFiles, GetActivity, ListFileStats and
// RunQuery as Arrow IPC streams: GET /arrow/v1/<repo>/files?commit=<id>&text=<text>,
// GET /arrow/v1/<repo>/activity?commit=<id>&path=<path>&bucket=<bucket>,
// GET /arrow/v1/<repo>/stats?commit=<id>&path=<path> and /arrow/v1/<repo>/query (see
// arrowQuery). All but query take a commit as the rpcs do; given a full commit id they
// carry the immutable cache headers and an ETag as /raw does.
func (s *Server) arrowSurface() protocol.Surface {
	return protocol.NewSurface("arrow", arrowPath, func(*protocol.Gateway) http.Handler { return http.HandlerFunc(s.arrow) })
}

func (s *Server) arrow(w http.ResponseWriter, r *http.Request) {
	// The handler sees <repo>/<route>, with or without the leading slash.
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	i := strings.LastIndex(rest, "/")
	name := rest[i+1:]
	route, ok := arrowRoutes[name]
	if i <= 0 || (!ok && name != queryRoute) {
		protocol.FromError(status.Error(codes.NotFound, "the path is not /arrow/v1/<repo>/ and one of files, activity, stats or query")).Write(w)
		return
	}
	allow := []string{http.MethodGet, http.MethodHead}
	if name == queryRoute {
		allow = append(allow, http.MethodPost)
	}
	if !slices.Contains(allow, r.Method) {
		w.Header().Set("Allow", strings.Join(allow, ", "))
		protocol.Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "the route does not take " + r.Method}.Write(w)
		return
	}
	repo, err := url.PathUnescape(rest[:i])
	if err != nil {
		protocol.FromError(status.Error(codes.InvalidArgument, "the repository in the path is not escaped right")).Write(w)
		return
	}
	if name == queryRoute {
		s.arrowQuery(w, r, repo)
		return
	}
	// The streams are large and compress about five times (sizes in atlas/rfc/0005,
	// "Compressed Arrow"), and the edge in front does not compress Arrow, so the gateway
	// does, with an ETag per coding.
	enc := protocol.Encoding(r)
	ew := protocol.Encode(w, enc)
	defer func() { _ = ew.Close() }()
	etag := ""
	if fixedCommit(r.URL.Query()) {
		etag = protocol.EncodedETag(s.etag(r), enc)
	}
	if etag != "" && matchETag(r.Header.Get("If-None-Match"), etag) {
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
	// The answer of a route never changes for one state, as the rpcs' answers in cached().
	// q.Encode sorts the parameters, so their order makes no second entry.
	key := name + "\x00" + repoQ.Row.RepoID + "\x00" + strconv.FormatBool(s.public.Load()) + "\x00" + q.Encode()
	cw := &cacheWriter{ResponseWriter: ew, etag: etag}
	if v, ok := st.arrows.get(key); ok {
		arrowHeaders(w)
		_, _ = cw.Write(v.([]byte))
		return
	}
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
	arrowHeaders(w)
	kw := &keepWriter{w: cw, max: arrowKept}
	if _, err := arrow.WriteIPC(kw, rows); err != nil {
		if !cw.wrote {
			protocol.FromError(grpcError(err)).Write(w)
			return
		}
		// The status and some bytes are sent: the client sees a stream cut short.
		s.logger.Warn().Err(err).Str("path", r.URL.Path).Msg("source: an Arrow stream failed after it started")
		return
	}
	if kw.buf != nil {
		st.arrows.add(key, kw.buf)
	}
}

// arrowHeaders marks an answer of the Arrow routes as an Arrow stream a browser never
// sniffs as another type.
func arrowHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", arrow.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

// arrowEntries is how many answers of the Arrow routes a state keeps, and arrowKept the
// most bytes one may hold to be kept. Kept, the stats of linux answer from memory: the
// query took 1.04 s before the first byte on every call (demo, 2026-11-27).
const (
	arrowEntries = 16
	arrowKept    = 32 << 20
)

// keepWriter writes to w and keeps a copy of what it wrote while that is at most max
// bytes; past it buf is nil. The stream still goes out as it is written.
type keepWriter struct {
	w    io.Writer
	max  int
	buf  []byte
	over bool
}

func (k *keepWriter) Write(b []byte) (int, error) {
	if !k.over {
		if len(k.buf)+len(b) > k.max {
			k.over, k.buf = true, nil
		} else {
			if k.buf == nil {
				k.buf = []byte{}
			}
			k.buf = append(k.buf, b...)
		}
	}
	return k.w.Write(b)
}

// arrowQuery serves RunQuery as Arrow: GET /arrow/v1/<repo>/query?sql=<sql>, or POST with
// the SQL as the body, and limit (rows) and timeout (such as 5s) as query parameters. The
// SQL runs over the views of the whole lake; the repository in the path must exist. It
// never logs the SQL, nor an error that may quote it.
func (s *Server) arrowQuery(w http.ResponseWriter, r *http.Request, repo string) {
	q := r.URL.Query()
	sql := q.Get("sql")
	if r.Method == http.MethodPost {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxQueryBytes+1))
		if err != nil {
			protocol.FromError(status.Error(codes.InvalidArgument, "reading the body failed")).Write(w)
			return
		}
		if len(body) > maxQueryBytes {
			protocol.FromError(status.Errorf(codes.InvalidArgument, "the query is over %d bytes", maxQueryBytes)).Write(w)
			return
		}
		sql = string(body)
	}
	limit, err := intParam(q, "limit")
	if err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	var timeout time.Duration
	if t := q.Get("timeout"); t != "" {
		if timeout, err = time.ParseDuration(t); err != nil {
			protocol.FromError(status.Errorf(codes.InvalidArgument, "timeout %q is not a duration such as 5s", t)).Write(w)
			return
		}
	}
	rows, timeout, err := query.SelectArgs(limit, timeout)
	if err != nil {
		protocol.FromError(grpcError(err)).Write(w)
		return
	}
	ctx, done, err := s.admitQuery(r.Context(), timeout)
	if err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	defer done()
	st, release, err := s.acquire(ctx)
	if err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	defer release()
	if _, err := st.repo(repo); err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	rr, err := st.engine.SelectArrow(ctx, sql, rows)
	if err != nil {
		protocol.FromError(s.queryError(ctx, err)).Write(w)
		return
	}
	defer rr.Release()
	arrowHeaders(w)
	w.Header().Set("Cache-Control", "no-store")
	ew := protocol.Encode(w, protocol.Encoding(r))
	defer func() { _ = ew.Close() }()
	if _, err := arrow.WriteIPC(ew, rr); err != nil {
		// The status is sent: the client sees a stream cut short. The error may quote the SQL.
		s.logger.Warn().Str("path", r.URL.Path).Msg("source: an Arrow query stream failed after it started")
	}
}

// rangeParams is the author-time window of the since and until query parameters, each
// RFC 3339 or Unix seconds; an absent one is open.
func rangeParams(q url.Values) (query.Range, error) {
	var rg query.Range
	for _, e := range []struct {
		name string
		to   *time.Time
	}{{"since", &rg.Since}, {"until", &rg.Until}} {
		v := q.Get(e.name)
		if v == "" {
			continue
		}
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			*e.to = time.Unix(n, 0)
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			return rg, status.Errorf(codes.InvalidArgument, "%s %q is not RFC 3339 or Unix seconds", e.name, v)
		}
		*e.to = t
	}
	return rg, nil
}

// intParam is the integer query parameter name, 0 when it is absent.
func intParam(q url.Values, name string) (int, error) {
	v := q.Get(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, status.Errorf(codes.InvalidArgument, "%s %q is not a number", name, v)
	}
	return n, nil
}
