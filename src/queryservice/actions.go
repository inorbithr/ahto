package queryservice

import (
	"context"
	"strings"

	"github.com/apache/arrow-go/v18/arrow/flight"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/light"
	"github.com/inorbithr/ahto/src/query"
)

// Typed calls (#830): Flight DoAction types light.ActionPrefix+<rpc>, for the rpcs in
// light.Typed. The body is the request of the rpc, the one result its response. The
// service holds a source.Server, started without its syncer (StartReader), and calls the
// method of SourceService through the service descriptor, so the answer is the full
// build's: one implementation, no copy of blame or the schema here. The service is
// read-only: the allow list holds no rpc that writes.

// actions is the Flight server of the service: the Flight SQL server, plus the typed calls.
type actions struct {
	flight.FlightServer
	s *Service
}

func (a actions) ListActions(e *flight.Empty, stream flight.FlightService_ListActionsServer) error {
	if err := a.FlightServer.ListActions(e, stream); err != nil {
		return err
	}
	for _, n := range light.Typed {
		if err := stream.Send(&flight.ActionType{Type: light.ActionPrefix + n, Description: "typed read-only call of source." + n}); err != nil {
			return err
		}
	}
	return nil
}

func (a actions) DoAction(cmd *flight.Action, stream flight.FlightService_DoActionServer) error {
	rpc, ok := strings.CutPrefix(cmd.GetType(), light.ActionPrefix)
	if !ok {
		return a.FlightServer.DoAction(cmd, stream)
	}
	body, err := a.s.typed(stream.Context(), rpc, cmd.GetBody())
	if err != nil {
		return err
	}
	return stream.Send(&flight.Result{Body: body})
}

// typed runs one typed call: the rpc's handler on the source server, under the time of
// a statement.
func (s *Service) typed(ctx context.Context, rpc string, body []byte) ([]byte, error) {
	var found *grpc.MethodDesc
	for _, n := range light.Typed {
		if n != rpc {
			continue
		}
		for i := range sourcev1.SourceService_ServiceDesc.Methods {
			if m := &sourcev1.SourceService_ServiceDesc.Methods[i]; m.MethodName == rpc {
				found = m
			}
		}
	}
	if found == nil {
		return nil, status.Errorf(codes.Unimplemented, "%q is not a typed call of this service", rpc)
	}
	_, timeout, err := query.SelectArgs(s.opts.Rows, s.opts.Timeout)
	if err != nil {
		return nil, s.fail(err)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := found.Handler(s.src, ctx, func(m any) error { return proto.Unmarshal(body, m.(proto.Message)) }, nil)
	if err != nil {
		if _, ok := status.FromError(err); !ok {
			log.Warn().Err(err).Str("rpc", rpc).Msg("query-service: a typed call failed")
			return nil, status.Error(codes.Internal, "the call failed")
		}
		return nil, err
	}
	return proto.Marshal(out.(proto.Message))
}
