package light

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/apache/arrow-go/v18/arrow/array"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/inorbithr/ahto/sdk/go"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/internal/jsonval"
	"github.com/inorbithr/ahto/src/internal/selectlimits"
	"github.com/inorbithr/ahto/src/protocol"
)

// Name is the backend name of the source service (source.Name; a test keeps them equal).
const Name = "source"

const (
	arrowPath  = "/arrow/v1/"
	queryRoute = "query"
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
	return protocol.Local{Name: Name, Desc: &sourcev1.SourceService_ServiceDesc, Impl: s, Files: files, Times: selectlimits.CallTimes()}, nil
}

// Surfaces is the Arrow surface, which replaces none of the others.
func (s *Service) Surfaces() []protocol.Surface {
	if a, ok := s.sel.(ArrowSelector); ok {
		return []protocol.Surface{protocol.NewRoutedSurface("arrow", arrowPath, arrowRoute, func(*protocol.Gateway) http.Handler {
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
		out.Rows = append(out.Rows, jsonval.List(row))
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
		msg.Rows = append(msg.Rows, jsonval.List(row))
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

// arrowRoute is the rpc the Arrow surface of this build reads: RunQuery, which the gateway
// authorizes before serveArrow answers.
func arrowRoute(*http.Request) (string, proto.Message, error) {
	return Name + ".RunQuery", &sourcev1.RunQueryRequest{}, nil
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
	protocol.ServeArrowQuery(w, r, func(ctx context.Context, sql string, rows int, timeout time.Duration) (array.RecordReader, func(), error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		rr, err := a.SelectArrow(ctx, sql, rows)
		if err != nil {
			cancel()
			return nil, nil, fail(ctx, err)
		}
		return rr, cancel, nil
	}, nil)
}
