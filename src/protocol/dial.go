package protocol

import (
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
)

// Dial is a gRPC client of the gateway at addr (host:port): over TLS with creds, or plain
// gRPC (h2c) when creds is nil, taking answers up to MaxLocalMsgBytes, with opts as further dial options. The CLI calls its
// own gateway this way, and a gateway calls a peer's gateway this way (RFC 0030).
func Dial(addr string, creds credentials.TransportCredentials, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	if creds == nil {
		creds = insecure.NewCredentials()
	}
	return grpc.NewClient(addr,
		append([]grpc.DialOption{grpc.WithTransportCredentials(creds),
			grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(MaxLocalMsgBytes))}, opts...)...)
}
