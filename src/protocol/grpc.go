package protocol

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/dynamicpb"
)

// newPassthrough makes the gRPC server of the gRPC surface: it has no service of its
// own and hands every method to pass.
func (g *Gateway) newPassthrough() *grpc.Server {
	return grpc.NewServer(grpc.UnknownServiceHandler(g.pass), grpc.MaxRecvMsgSize(MaxBodyBytes))
}

// pass serves one gRPC call on the gateway's own port: it finds the method in the
// catalog, so protocol.rpcs applies, and forwards it with Invoke. The answers go back
// as they come and a failure keeps its status and details. Request metadata is not
// forwarded.
func (g *Gateway) pass(_ any, stream grpc.ServerStream) error {
	name, _ := grpc.Method(stream.Context())
	rpc, ok := g.table.Load().methods[name]
	if !ok {
		return status.Errorf(codes.Unimplemented, "the gateway has no method %s", name)
	}
	req := dynamicpb.NewMessage(rpc.Method.Input())
	if err := stream.RecvMsg(req); err != nil {
		return err
	}
	call, err := g.Invoke(stream.Context(), SurfaceGRPC, rpc, req)
	if err != nil {
		return err
	}
	defer call.Close()
	for {
		out, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := stream.SendMsg(out); err != nil {
			return err
		}
	}
}

// isGRPC reports whether a request is a gRPC call: HTTP/2 with a gRPC content type.
func isGRPC(r *http.Request) bool {
	return r.ProtoMajor == 2 && strings.HasPrefix(r.Header.Get("Content-Type"), "application/grpc")
}
