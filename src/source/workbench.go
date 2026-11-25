package source

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/0x19/ahto/src/adapters/duckdb"
	"github.com/0x19/ahto/src/lake"
	sourcev1 "github.com/0x19/ahto/src/pb/ahto/source/v1"
	"github.com/0x19/ahto/src/query"
)

// The rpcs of the developer workbench boards (atlas/prd/0002, atlas/rfc/0005 section of
// 2026-11-23): the code city, the authors of a path, its upkeep, its blame and read-only
// SQL.

// ListFileStats lists the files of a commit with their history counts.
func (s *Server) ListFileStats(ctx context.Context, req *sourcev1.ListFileStatsRequest) (*sourcev1.ListFileStatsResponse, error) {
	limit, err := limitArg(req.GetLimit())
	if err != nil {
		return nil, err
	}
	return cached(ctx, s, "ListFileStats", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.ListFileStatsResponse, error) {
		commit, err := commitArg(req.GetCommit())
		if err != nil {
			return nil, err
		}
		files, total, err := r.FileStats(ctx, commit, req.GetPath(), limit)
		if err != nil {
			return nil, err
		}
		out := &sourcev1.ListFileStatsResponse{Total: total, Files: make([]*sourcev1.FileStat, 0, len(files))}
		for _, f := range files {
			out.Files = append(out.Files, fileStat(f))
		}
		return out, nil
	})
}

// GetFileSummary sums up the files of a commit under a path.
func (s *Server) GetFileSummary(ctx context.Context, req *sourcev1.GetFileSummaryRequest) (*sourcev1.GetFileSummaryResponse, error) {
	top := int(req.GetTop())
	switch {
	case top == 0:
		top = defaultTop
	case top < 0 || top > maxTop:
		return nil, status.Errorf(codes.InvalidArgument, "top %d is outside 0 to %d", top, maxTop)
	}
	return cached(ctx, s, "GetFileSummary", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.GetFileSummaryResponse, error) {
		commit, err := commitArg(req.GetCommit())
		if err != nil {
			return nil, err
		}
		sum, err := r.FileSummary(ctx, commit, req.GetPath(), top)
		if err != nil {
			return nil, err
		}
		out := &sourcev1.GetFileSummaryResponse{Files: sum.Files, Bytes: sum.Bytes, Lines: sum.Lines, Folders: sum.Folders,
			Top: make([]*sourcev1.FileStat, 0, len(sum.Top))}
		for _, f := range sum.Top {
			out.Top = append(out.Top, fileStat(f))
		}
		return out, nil
	})
}

// defaultTop and maxTop bound GetFileSummary's top.
const defaultTop, maxTop = 10, 50

// ListAuthors lists the authors of the commits that change a path.
func (s *Server) ListAuthors(ctx context.Context, req *sourcev1.ListAuthorsRequest) (*sourcev1.ListAuthorsResponse, error) {
	return cached(ctx, s, "ListAuthors", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.ListAuthorsResponse, error) {
		commit, err := commitArg(req.GetCommit())
		if err != nil {
			return nil, err
		}
		authors, err := r.Authors(ctx, commit, req.GetPath())
		if err != nil {
			return nil, err
		}
		return &sourcev1.ListAuthorsResponse{Authors: owners(authors, s.public.Load())}, nil
	})
}

// GetUpkeep says whether a path is still kept up, from the authors ListAuthors lists.
func (s *Server) GetUpkeep(ctx context.Context, req *sourcev1.GetUpkeepRequest) (*sourcev1.GetUpkeepResponse, error) {
	asOf := time.Now().UTC().Truncate(time.Second)
	if req.GetAsOf() != nil {
		if err := req.GetAsOf().CheckValid(); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "as_of: %v", err)
		}
		asOf = req.GetAsOf().AsTime()
	}
	authors, err := s.ListAuthors(ctx, &sourcev1.ListAuthorsRequest{Repo: req.GetRepo(), Commit: req.GetCommit(), Path: req.GetPath()})
	if err != nil {
		return nil, err
	}
	in := make([]query.Owner, 0, len(authors.GetAuthors()))
	for _, a := range authors.GetAuthors() {
		in = append(in, query.Owner{Name: &a.Name, Email: &a.Email, Commits: a.GetCommits(),
			First: unix(a.GetFirstTime()), Last: unix(a.GetLastTime())})
	}
	u := query.UpkeepOf(in, asOf)
	out := &sourcev1.GetUpkeepResponse{LastChange: unixTime(u.Last), MonthsIdle: lake.Int32(u.MonthsIdle),
		ActiveAuthors: owners(u.Active, s.public.Load()), Authors: lake.Int32(u.Authors), AsOf: timestamppb.New(asOf)}
	return out, nil
}

// GetBlame blames a file at a commit with git on the repository's mirror. The answer is
// cached like the lake's, since the commit fixes it.
func (s *Server) GetBlame(ctx context.Context, req *sourcev1.GetBlameRequest) (*sourcev1.GetBlameResponse, error) {
	return cached(ctx, s, "GetBlame", req.GetRepo(), req, func(st *state, r *query.Repo) (*sourcev1.GetBlameResponse, error) {
		commit, err := commitArg(req.GetCommit())
		if err != nil {
			return nil, err
		}
		o, err := r.Lookup(ctx, commit, req.GetPath())
		if err != nil {
			return nil, err
		}
		if o.Kind != "file" && o.Kind != "exec" && o.Kind != "symlink" {
			return nil, status.Errorf(codes.InvalidArgument, "%s at %s is a %s; only a file is blamed", o.Path, commit, o.Kind)
		}
		dir, err := st.lake.MirrorDir(r.Row.RepoID)
		if err != nil {
			return nil, err
		}
		b, err := s.runner.Blame(ctx, dir, commit, o.Path)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			// The git error names the mirror's directory: the log has it, the client not.
			s.logger.Warn().Err(err).Str("repo", r.Row.RepoID).Msg("source: git blame failed")
			return nil, status.Errorf(codes.Internal, "git blame of %s at %s failed on the mirror", o.Path, commit)
		}
		hide := s.public.Load()
		out := &sourcev1.GetBlameResponse{Hunks: make([]*sourcev1.BlameHunk, 0, len(b.Hunks)), Commits: make([]*sourcev1.BlameCommit, 0, len(b.Commits))}
		for _, h := range b.Hunks {
			out.Hunks = append(out.Hunks, &sourcev1.BlameHunk{Commit: string(h.Commit), Path: h.Path,
				OriginalLine: lake.Int32(h.OrigLine), Line: lake.Int32(h.Line), Lines: lake.Int32(h.Lines)})
		}
		for _, c := range b.Commits {
			out.Commits = append(out.Commits, &sourcev1.BlameCommit{Commit: string(c.OID), Author: c.Author, Email: email(c.AuthorEmail, hide),
				AuthorTime: timestamppb.New(time.Unix(c.AuthorTime, 0)), Subject: hidden(c.Summary, hide), Boundary: c.Boundary,
				Previous: string(c.Previous), PreviousPath: c.PreviousPath})
		}
		return out, nil
	})
}

// RunQuery runs one read-only SELECT over the views of the lake. It is never cached, and
// neither it nor the gateway logs the SQL.
func (s *Server) RunQuery(ctx context.Context, req *sourcev1.RunQueryRequest) (*sourcev1.RunQueryResponse, error) {
	rows, timeout, err := selectArgs(req.GetLimit(), req.GetTimeout())
	if err != nil {
		return nil, err
	}
	st, release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, truncated, err := st.engine.Select(ctx, req.GetSql(), rows)
	if err != nil {
		return nil, s.queryError(ctx, err)
	}
	out := &sourcev1.RunQueryResponse{Columns: res.Columns, Truncated: truncated, Rows: make([]*structpb.ListValue, 0, len(res.Rows))}
	for _, row := range res.Rows {
		out.Rows = append(out.Rows, listValue(row))
	}
	return out, nil
}

// StreamQuery streams the rows of one read-only SELECT as RunQuery runs it, chunk rows to
// a message, as DuckDB reads them. Like RunQuery it is never cached and never logged.
func (s *Server) StreamQuery(req *sourcev1.StreamQueryRequest, stream grpc.ServerStreamingServer[sourcev1.StreamQueryResponse]) error {
	rows, timeout, err := selectArgs(req.GetLimit(), req.GetTimeout())
	if err != nil {
		return err
	}
	chunk, err := chunkArg(req.GetChunk(), 500, 5000)
	if err != nil {
		return err
	}
	ctx := stream.Context()
	st, release, err := s.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	msg := &sourcev1.StreamQueryResponse{}
	var sendErr error
	truncated, err := st.engine.SelectEach(ctx, req.GetSql(), rows, func(cols []string) error {
		msg.Columns = cols
		return nil
	}, func(row []any) error {
		msg.Rows = append(msg.Rows, listValue(row))
		msg.Sent++
		if len(msg.Rows) < chunk {
			return nil
		}
		if sendErr = stream.Send(msg); sendErr != nil {
			return sendErr
		}
		msg = &sourcev1.StreamQueryResponse{Sent: msg.Sent}
		return s.ctx.Err()
	})
	switch {
	case sendErr != nil:
		return sendErr
	case err != nil:
		return s.queryError(ctx, err)
	}
	msg.Truncated, msg.Done = truncated, true
	return stream.Send(msg)
}

// selectArgs are the row limit and the timeout of a query a client sends, checked as
// query.SelectArgs checks them.
func selectArgs(limit int32, d *durationpb.Duration) (int, time.Duration, error) {
	var timeout time.Duration
	if d != nil {
		if err := d.CheckValid(); err != nil {
			return 0, 0, status.Errorf(codes.InvalidArgument, "timeout: %v", err)
		}
		timeout = d.AsDuration()
	}
	rows, timeout, err := query.SelectArgs(int(limit), timeout)
	if err != nil {
		return 0, 0, grpcError(err)
	}
	return rows, timeout, nil
}

// listValue is one row of a query as a list of JSON values.
func listValue(row []any) *structpb.ListValue {
	l := &structpb.ListValue{Values: make([]*structpb.Value, len(row))}
	for i, v := range row {
		l.Values[i] = jsonValue(v)
	}
	return l
}

// queryError is the status of a failed query a client sent: the deadline when the
// timeout ran out, else the engine's own message, as an invalid argument since the
// query is the client's. Outside public mode an error DuckDB names in parts keeps its
// text and carries a QueryError detail with where it points; in public mode it says
// only its kind.
func (s *Server) queryError(ctx context.Context, err error) error {
	var qe *query.QueryError
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "the query ran past its timeout")
	case errors.As(err, &qe) && s.public.Load():
		if qe.Kind == "parser" {
			return status.Error(codes.InvalidArgument, "the query does not parse (parser error)")
		}
		return status.Errorf(codes.InvalidArgument, "the query failed (%s error)", qe.Kind)
	case errors.As(err, &qe):
		msg, d := qe.Error(), &sourcev1.QueryError{Kind: qe.Kind, Message: qe.Message, Length: int32(qe.Length)} //nolint:gosec // a query is far below 2^31
		if qe.Position >= 0 {
			msg += fmt.Sprintf(" (at character %d)", qe.Position)
			d.Position = proto.Int32(int32(qe.Position)) //nolint:gosec // as above
		}
		st, derr := status.New(codes.InvalidArgument, msg).WithDetails(d)
		if derr != nil {
			return status.Error(codes.InvalidArgument, msg)
		}
		return st.Err()
	case errors.Is(err, query.ErrInvalid), errors.Is(err, context.Canceled), errors.Is(err, duckdb.ErrArrowNotBuilt):
		return grpcError(err)
	case s.public.Load():
		return status.Error(codes.InvalidArgument, "the query failed")
	}
	return status.Error(codes.InvalidArgument, "the query failed: "+err.Error())
}

func owners(in []query.Owner, hide bool) []*sourcev1.Owner {
	out := make([]*sourcev1.Owner, 0, len(in))
	for _, o := range in {
		out = append(out, &sourcev1.Owner{Name: deref(o.Name), Email: email(deref(o.Email), hide), Commits: o.Commits,
			FirstTime: unixTime(o.First), LastTime: unixTime(o.Last)})
	}
	return out
}

// email is an author's email address, empty when hide is set.
func email(addr string, hide bool) string {
	if hide {
		return ""
	}
	return addr
}

// unixTime is a time in Unix seconds as a timestamp, nil for nil.
func unixTime(ts *int64) *timestamppb.Timestamp {
	if ts == nil {
		return nil
	}
	return timestamppb.New(time.Unix(*ts, 0))
}

// unix is a timestamp in Unix seconds, nil for nil.
func unix(t *timestamppb.Timestamp) *int64 {
	if t == nil {
		return nil
	}
	u := t.AsTime().Unix()
	return &u
}

// maxExact is the largest integer a JSON number holds exactly.
const maxExact = 1 << 53

// jsonValue is a value DuckDB returned as JSON: a time in RFC 3339, bytes in base64, an
// integer beyond 2^53 or a float that is not finite as a string, a list or a struct as
// JSON, and anything else as its text.
func jsonValue(v any) *structpb.Value {
	switch x := v.(type) {
	case nil:
		return structpb.NewNullValue()
	case bool:
		return structpb.NewBoolValue(x)
	case string:
		return structpb.NewStringValue(x)
	case []byte:
		return structpb.NewStringValue(base64.StdEncoding.EncodeToString(x))
	case time.Time:
		return structpb.NewStringValue(x.UTC().Format(time.RFC3339Nano))
	case float32:
		return float(float64(x))
	case float64:
		return float(x)
	case *big.Int:
		if x.IsInt64() {
			return integer(x.Int64())
		}
		return structpb.NewStringValue(x.String())
	case []any:
		l := &structpb.ListValue{Values: make([]*structpb.Value, len(x))}
		for i, e := range x {
			l.Values[i] = jsonValue(e)
		}
		return structpb.NewListValue(l)
	case map[string]any:
		st := &structpb.Struct{Fields: make(map[string]*structpb.Value, len(x))}
		for k, e := range x {
			st.Fields[k] = jsonValue(e)
		}
		return structpb.NewStructValue(st)
	}
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return integer(rv.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if u := rv.Uint(); u <= maxExact {
			return structpb.NewNumberValue(float64(u))
		}
		return structpb.NewStringValue(fmt.Sprint(rv.Uint()))
	case reflect.Map:
		st := &structpb.Struct{Fields: make(map[string]*structpb.Value, rv.Len())}
		for it := rv.MapRange(); it.Next(); {
			st.Fields[fmt.Sprint(it.Key().Interface())] = jsonValue(it.Value().Interface())
		}
		return structpb.NewStructValue(st)
	}
	return structpb.NewStringValue(fmt.Sprint(v))
}

func integer(n int64) *structpb.Value {
	if n > maxExact || n < -maxExact {
		return structpb.NewStringValue(fmt.Sprint(n))
	}
	return structpb.NewNumberValue(float64(n))
}

func float(f float64) *structpb.Value {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return structpb.NewStringValue(fmt.Sprint(f))
	}
	return structpb.NewNumberValue(f)
}
