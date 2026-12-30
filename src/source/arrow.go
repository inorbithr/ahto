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

	"github.com/apache/arrow-go/v18/arrow/array"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/capbuf"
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
		return r.FindQuery(ctx, c, q.Get("text"), q.Get("exclude"))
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

// arrowSurface serves the full answers of FindFiles, GetActivity, ListFileStats and
// RunQuery as Arrow IPC streams: GET /arrow/v1/<repo>/files?commit=<id>&text=<text>,
// GET /arrow/v1/<repo>/activity?commit=<id>&path=<path>&bucket=<bucket>,
// GET /arrow/v1/<repo>/stats?commit=<id>&path=<path> and /arrow/v1/<repo>/query (see
// arrowQuery). All but query take a commit as the rpcs do; given a full commit id they
// carry the immutable cache headers and an ETag as /raw does.
//
// Each route reads as the rpc it streams, so with sign-in on the gateway authorizes that rpc
// of the repository in the path before the handler runs (arrowRoute).
func (s *Server) arrowSurface() protocol.Surface {
	return protocol.NewRoutedSurface("arrow", arrowPath, arrowRoute, func(g *protocol.Gateway) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { s.arrow(g, w, r) })
	})
}

// arrowTarget is the repository and the route name of an /arrow path, the handler seeing
// <repo>/<route>, with or without the leading slash.
func arrowTarget(r *http.Request) (repo, name string, err error) {
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	i := strings.LastIndex(rest, "/")
	name = rest[i+1:]
	if _, ok := arrowRoutes[name]; i <= 0 || (!ok && name != queryRoute) {
		return "", "", status.Error(codes.NotFound, "the path is not /arrow/v1/<repo>/ and one of files, activity, stats or query")
	}
	repo, err = url.PathUnescape(rest[:i])
	if err != nil {
		return "", "", status.Error(codes.InvalidArgument, "the repository in the path is not escaped right")
	}
	return repo, name, nil
}

// arrowRoute is the rpc an /arrow request reads and its request: the repository and the
// commit it names, or none for the free query, which spans repositories.
func arrowRoute(r *http.Request) (string, proto.Message, error) {
	repo, name, err := arrowTarget(r)
	if err != nil {
		return "", nil, err
	}
	commit := r.URL.Query().Get("commit")
	switch name {
	case "files":
		return Name + ".FindFiles", &sourcev1.FindFilesRequest{Repo: repo, Commit: commit}, nil
	case "activity":
		return Name + ".GetActivity", &sourcev1.GetActivityRequest{Repo: repo, Commit: commit}, nil
	case "stats":
		return Name + ".ListFileStats", &sourcev1.ListFileStatsRequest{Repo: repo, Commit: commit}, nil
	}
	return Name + ".RunQuery", &sourcev1.RunQueryRequest{}, nil
}

func (s *Server) arrow(g *protocol.Gateway, w http.ResponseWriter, r *http.Request) {
	repo, name, err := arrowTarget(r)
	if err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	route := arrowRoutes[name]
	allow := []string{http.MethodGet, http.MethodHead}
	if name == queryRoute {
		allow = append(allow, http.MethodPost)
	}
	if !slices.Contains(allow, r.Method) {
		w.Header().Set("Allow", strings.Join(allow, ", "))
		protocol.Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "the route does not take " + r.Method}.Write(w)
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
	etag, cache := "", (func(http.Header))(nil) // none for a commit that is not named in full
	if fixedCommit(r.URL.Query()) {
		etag, cache = s.etag(g, r, pinnedRepo(r, repo))
		etag = protocol.EncodedETag(etag, enc)
	}
	if etag != "" && matchETag(r.Header.Get("If-None-Match"), etag) {
		w.Header().Set("ETag", etag)
		cache(w.Header())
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
	// With sign-in on the repository is the one the grant was checked for.
	repoQ, err := st.repo(pinnedRepo(r, repo))
	if err != nil {
		protocol.FromError(err).Write(w)
		return
	}
	q := r.URL.Query()
	// The answer of a route never changes for one version of a repository, as the rpcs' answers in cached().
	// q.Encode sorts the parameters, so their order makes no second entry.
	key := name + "\x00" + st.version(repoQ.Row.RepoID) + "\x00" + repoQ.Row.RepoID + "\x00" + strconv.FormatBool(s.public.Load()) + "\x00" + q.Encode()
	cw := &cacheWriter{ResponseWriter: ew, cache: cache, etag: etag}
	if v, ok := st.arrows.get(key); ok {
		protocol.ArrowHeaders(w)
		_, _ = cw.Write(v.([]byte))
		return
	}
	whole := name == "stats" && headStats(ctx, repoQ, q)
	if whole {
		if b, ok := repoQ.KeptAnswer(name, q.Get("commit")); ok {
			st.arrows.add(key, b) // a list that fits is read from the file once
			protocol.ArrowHeaders(w)
			_, _ = cw.Write(b)
			return
		}
	}
	n, err := route(ctx, repoQ, q.Get("commit"), q)
	if err != nil {
		protocol.FromError(StatusOf(err)).Write(w)
		return
	}
	defer n.Release()
	rows, err := repoQ.Arrow(ctx, n)
	if err != nil {
		protocol.FromError(StatusOf(err)).Write(w)
		return
	}
	defer rows.Release()
	protocol.ArrowHeaders(w)
	// The stream goes out as it is written; a copy is kept for the cache while it fits.
	kept := &capbuf.Buffer{Max: arrowKept}
	if _, err := arrow.WriteIPC(io.MultiWriter(cw, kept), rows); err != nil {
		if !cw.wrote {
			protocol.FromError(StatusOf(err)).Write(w)
			return
		}
		// The status and some bytes are sent: the client sees a stream cut short.
		s.logger.Warn().Err(err).Str("path", r.URL.Path).Msg("source: an Arrow stream failed after it started")
		return
	}
	if !kept.Over() {
		st.arrows.add(key, kept.Bytes())
		if whole && s.warming.Load() {
			repoQ.KeepAnswer(name, q.Get("commit"), kept.Bytes())
		}
	}
}

// headStats is whether q asks the stats route for every file of r's head by its commit id, as the web
// app does: the one answer of the Arrow surface kept in a file, since it is 2 to 15 MB on a large
// repository, more than the memory of answers may give one.
func headStats(ctx context.Context, r *query.Repo, q url.Values) bool {
	if q.Get("path") != "" || !fixedCommit(q) {
		return false
	}
	at, err := atHead(ctx, r, git.OID(q.Get("commit")))
	return err == nil && at
}

// warmStats keeps the answer of headStats for r, unless it is kept already.
func (s *Server) warmStats(ctx context.Context, r *query.Repo) error {
	head, err := commitArg(ctx, r, "")
	if err != nil {
		return err
	}
	if _, ok := r.KeptAnswer("stats", string(head)); ok {
		return nil
	}
	n, err := r.StatsQuery(ctx, head, "")
	if err != nil {
		return err
	}
	defer n.Release()
	rows, err := r.Arrow(ctx, n)
	if err != nil {
		return err
	}
	defer rows.Release()
	b := &capbuf.Buffer{Max: arrowKept}
	if _, err := arrow.WriteIPC(b, rows); err != nil {
		return err
	}
	if !b.Over() {
		r.KeepAnswer("stats", string(head), b.Bytes())
	}
	return nil
}

// arrowEntries is how many answers of the Arrow routes a state keeps, and arrowKept the
// most bytes one may hold to be kept. Kept, the stats of linux answer from memory: the
// query took 1.04 s before the first byte on every call (demo, 2026-11-27).
const (
	arrowEntries = 16
	arrowKept    = 32 << 20
)

// arrowQuery serves RunQuery as Arrow: GET /arrow/v1/<repo>/query?sql=<sql>, or POST with
// the SQL as the body, and limit (rows) and timeout (such as 5s) as query parameters. The
// SQL runs over the views of the whole lake; the repository in the path must exist. It
// never logs the SQL, nor an error that may quote it.
func (s *Server) arrowQuery(w http.ResponseWriter, r *http.Request, repo string) {
	protocol.ServeArrowQuery(w, r, func(ctx context.Context, sql string, rows int, timeout time.Duration) (array.RecordReader, func(), error) {
		ctx, done, err := s.admitQuery(ctx, timeout)
		if err != nil {
			return nil, nil, err
		}
		st, release, err := s.acquire(ctx)
		if err != nil {
			done()
			return nil, nil, err
		}
		free := func() { release(); done() }
		if _, err := st.repo(repo); err != nil {
			free()
			return nil, nil, err
		}
		rr, err := s.workers.selectArrow(ctx, st.engine, sql, rows)
		if err != nil {
			free()
			return nil, nil, s.queryError(ctx, err)
		}
		return rr, free, nil
	}, func() {
		// The error may quote the SQL, so it is not logged.
		s.logger.Warn().Str("path", r.URL.Path).Msg("source: an Arrow query stream failed after it started")
	})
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
		t, ok := parseTime(v)
		if !ok {
			return rg, status.Errorf(codes.InvalidArgument, "%s %q is not RFC 3339 or Unix seconds", e.name, v)
		}
		*e.to = t
	}
	return rg, nil
}

// parseTime reads v as Unix seconds or RFC 3339, the time forms rangeParams takes.
func parseTime(v string) (time.Time, bool) {
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.Unix(n, 0), true
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	return t, err == nil
}
