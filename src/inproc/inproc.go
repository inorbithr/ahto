// Package inproc joins a gRPC server and a client of it in memory, with no port: the
// gateway's local services, and a command that serves one service in its own process.
package inproc

import (
	"context"
	"net"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
)

// Pipe is a server and a client connection to it. Register services on Server, then
// call Serve.
type Pipe struct {
	Server *grpc.Server
	Conn   *grpc.ClientConn
	lis    *bufconn.Listener
}

// New makes the server with opts and the client connection.
func New(opts ...grpc.ServerOption) (*Pipe, error) {
	lis := bufconn.Listen(1 << 20)
	conn, err := grpc.NewClient("passthrough:///in-process",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	return &Pipe{Server: grpc.NewServer(opts...), Conn: conn, lis: lis}, nil
}

// Serve serves the registered services until Close.
func (p *Pipe) Serve() { go func() { _ = p.Server.Serve(p.lis) }() }

// Close closes the connection and stops the server.
func (p *Pipe) Close() {
	_ = p.Conn.Close()
	p.Server.Stop()
}
