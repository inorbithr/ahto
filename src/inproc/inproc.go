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

// Pipe is a server and two client connections to it. Register services on the Pipe (it
// is a grpc.ServiceRegistrar), then call Serve. Conn goes through bufconn, an in-memory
// HTTP/2 connection; Direct calls a unary handler in the caller's goroutine and sends
// streams to Conn. Callers use Direct unless they need the transport itself.
type Pipe struct {
	Server *grpc.Server
	Conn   *grpc.ClientConn
	Direct *Direct
	lis    *bufconn.Listener
}

// authority is the target of Conn, and the :authority its server reads.
const authority = "in-process"

// Option sets up the server, for Conn and Direct alike.
type Option func(*config)

type config struct {
	maxRecv int
	unary   []grpc.UnaryServerInterceptor
}

// MaxRecvMsgSize is the largest request the server takes, grpc.MaxRecvMsgSize.
func MaxRecvMsgSize(n int) Option { return func(c *config) { c.maxRecv = n } }

// ChainUnaryInterceptor adds unary interceptors, grpc.ChainUnaryInterceptor.
func ChainUnaryInterceptor(ints ...grpc.UnaryServerInterceptor) Option {
	return func(c *config) { c.unary = append(c.unary, ints...) }
}

// New makes the server with opts and the client connections.
func New(opts ...Option) (*Pipe, error) {
	c := config{maxRecv: DefaultMaxRecv}
	for _, o := range opts {
		o(&c)
	}
	lis := bufconn.Listen(1 << 20)
	conn, err := grpc.NewClient("passthrough:///"+authority,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, err
	}
	server := grpc.NewServer(grpc.MaxRecvMsgSize(c.maxRecv), grpc.ChainUnaryInterceptor(c.unary...))
	return &Pipe{Server: server, Conn: conn, Direct: newDirect(conn, c), lis: lis}, nil
}

// RegisterService registers the service on the server and its unary methods on Direct.
// A service registered on Server alone is served too; Direct sends its calls to Conn.
func (p *Pipe) RegisterService(sd *grpc.ServiceDesc, impl any) {
	p.Server.RegisterService(sd, impl)
	p.Direct.register(sd, impl)
}

// Serve serves the registered services until Close.
func (p *Pipe) Serve() { go func() { _ = p.Server.Serve(p.lis) }() }

// Close closes the connections and stops the server.
func (p *Pipe) Close() {
	p.Direct.close()
	_ = p.Conn.Close()
	p.Server.Stop()
}
