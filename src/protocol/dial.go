package protocol

import (
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"

	"github.com/inorbithr/ahto/sdk/go/client"
)

// Dial is a gRPC client of the gateway at addr (host:port): over TLS with creds, or plain
// gRPC (h2c) when creds is nil, taking answers up to MaxLocalMsgBytes, with opts as further
// dial options. The CLI calls its own gateway this way, and a gateway calls a peer's gateway
// this way (RFC 0030). It is client.Connect; the CLI adds the key and the retries
// (clientidem.DialOptions).
func Dial(addr string, creds credentials.TransportCredentials, opts ...grpc.DialOption) (*grpc.ClientConn, error) {
	return client.Connect(addr, creds, opts...)
}
