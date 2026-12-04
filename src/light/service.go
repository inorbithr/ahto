package light

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/inorbithr/ahto/sdk/go"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/arrow"
	"github.com/inorbithr/ahto/src/internal/selectlimits"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the backend name of the source service (source.Name; a test keeps them equal).
const Name = "source"

// Rpcs are the rpcs of SourceService the light build answers. Every other rpc needs the
// engine in process, so the gateway of a light build allows only these (Policy).
var Rpcs = []string{"source.RunQuery", "source.StreamQuery"}

const (
	arrowPath     = "/arrow/v1/"
	queryRoute    = "query"
	maxQueryBytes = 1 << 20
)

// Service is SourceService with RunQuery and StreamQuery over a Selector. Every other rpc
// answers Unimplemented.
type Service struct {
	sourcev1.UnimplementedSourceServiceServer
	sel Selector
}

// NewService returns the service over sel.
func NewService(sel Selector) *Service { return &Service{sel: sel} }

// Local is the service as a backend of the gateway.
func (s *Service) Local() (protocol.Local, error) {
	files, err := pb.Files()
	if err != nil {
		return protocol.Local{}, err
	}
	return protocol.Local{Name: Name, Desc: &sourcev1.SourceService_ServiceDesc, Impl: s, Files: files}, nil
}

// Surfaces is the Arrow surface, which replaces none of the others.
func (s *Service) Surfaces() []protocol.Surface {
	if a, ok := s.sel.(ArrowSelector); ok {
		return []protocol.Surface{protocol.NewSurface("arrow", arrowPath, func(*protocol.Gateway) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { serveArrow(a, w, r) })
		})}
	}
	return nil
}

func args(limit int32, timeout interface{ AsDuration() time.Duration }) (int, time.Duration, error) {
	var d time.Duration
	if timeout != nil {
		d = timeout.AsDuration()
	}
	rows, d, err := selectlimits.Check(int(limit), d)
	if err != nil {
		return 0, 0, status.Error(codes.InvalidArgument, err.Error())
	}
	return rows, d, nil
}

// fail is err as a status: the service's own status passes, a deadline is DeadlineExceeded.
func fail(ctx context.Context, err error) error {
	if _, ok := status.FromError(err); ok {
		return err
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return status.Error(codes.DeadlineExceeded, "the query ran past its timeout")
	}
	return status.Error(codes.Unavailable, err.Error())
}

func listValue(row []any) *structpb.ListValue {
	l := &structpb.ListValue{Values: make([]*structpb.Value, len(row))}
	for i, v := range row {
		sv, err := structpb.NewValue(v)
		if err != nil {
			sv = structpb.NewStringValue(strings.TrimSpace(err.Error()))
		}
		l.Values[i] = sv
	}
	return l
}

// RunQuery runs one read-only SELECT on the query service.
func (s *Service) RunQuery(ctx context.Context, req *sourcev1.RunQueryRequest) (*sourcev1.RunQueryResponse, error) {
	rows, timeout, err := args(req.GetLimit(), req.GetTimeout())
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, truncated, err := Select(ctx, s.sel, req.GetSql(), rows)
	if err != nil {
		return nil, fail(ctx, err)
	}
	out := &sourcev1.RunQueryResponse{Columns: res.Columns, Types: res.Types, Truncated: truncated, Rows: make([]*structpb.ListValue, 0, len(res.Rows))}
	for _, row := range res.Rows {
		out.Rows = append(out.Rows, listValue(row))
	}
	return out, nil
}

// StreamQuery streams the rows of one read-only SELECT, chunk rows to a message, the last
// message with Done set.
func (s *Service) StreamQuery(req *sourcev1.StreamQueryRequest, stream grpc.ServerStreamingServer[sourcev1.StreamQueryResponse]) error {
	rows, timeout, err := args(req.GetLimit(), req.GetTimeout())
	if err != nil {
		return err
	}
	chunk := int(req.GetChunk())
	switch {
	case chunk == 0:
		chunk = 500
	case chunk < 0 || chunk > 5000:
		return status.Errorf(codes.InvalidArgument, "chunk %d is outside 0 to 5000", chunk)
	}
	ctx, cancel := context.WithTimeout(stream.Context(), timeout)
	defer cancel()
	msg := &sourcev1.StreamQueryResponse{}
	truncated, err := s.sel.SelectEach(ctx, req.GetSql(), rows, func(cols, types []string) error {
		msg.Columns, msg.Types = cols, types
		return nil
	}, func(row []any) error {
		msg.Rows = append(msg.Rows, listValue(row))
		msg.Sent++
		if len(msg.Rows) < chunk {
			return nil
		}
		if err := stream.Send(msg); err != nil {
			return err
		}
		msg = &sourcev1.StreamQueryResponse{Sent: msg.Sent}
		return nil
	})
	if err != nil {
		return fail(ctx, err)
	}
	msg.Truncated, msg.Done = truncated, true
	return stream.Send(msg)
}

// serveArrow serves /arrow/v1/<repo>/query: the SQL from ?sql= or a POST body, as an
// Arrow IPC stream. The service holds one lake, so the repository in the path is not
// checked.
func serveArrow(a ArrowSelector, w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/")
	i := strings.LastIndex(rest, "/")
	if i <= 0 || rest[i+1:] != queryRoute {
		protocol.FromError(status.Error(codes.NotFound, "the path is /arrow/v1/<repo>/query in this build")).Write(w)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, HEAD, POST")
		protocol.Problem{Status: http.StatusMethodNotAllowed, Code: "method_not_allowed", Message: "the route does not take " + r.Method}.Write(w)
		return
	}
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
	rows, timeout, err := selectlimits.Check(limit, timeout)
	if err != nil {
		protocol.FromError(status.Error(codes.InvalidArgument, err.Error())).Write(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	rr, err := a.SelectArrow(ctx, sql, rows)
	if err != nil {
		protocol.FromError(fail(ctx, err)).Write(w)
		return
	}
	defer rr.Release()
	w.Header().Set("Content-Type", arrow.ContentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	ew := protocol.Encode(w, protocol.Encoding(r))
	defer func() { _ = ew.Close() }()
	_, _ = arrow.WriteIPC(ew, rr) // the status is sent; a cut stream is the client's to see
}

// intParam is the integer query parameter name, 0 when absent.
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
