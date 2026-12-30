package monitor

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
)

const (
	maxGRPCAnswer  = 4 << 10
	maxGRPCHeaders = 16 << 10
)

var errOneConnection = errors.New("monitor: a check makes one connection")

// cause keeps the first error of a check's connection, which the library drops for a status
// of its own.
type cause struct {
	mu  sync.Mutex
	err error
}

func (c *cause) note(err error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err == nil {
		c.err = err
	}
	return err
}

func (c *cause) first() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

var errTLS = errors.New("monitor: the TLS handshake failed")

// tlsStep is the library's TLS with the reason of a failure noted.
type tlsStep struct {
	credentials.TransportCredentials
	why *cause
}

func (t tlsStep) ClientHandshake(ctx context.Context, name string, c net.Conn) (net.Conn, credentials.AuthInfo, error) {
	conn, info, err := t.TransportCredentials.ClientHandshake(ctx, name, c)
	if err != nil {
		_ = t.why.note(errors.Join(err, errTLS))
	}
	return conn, info, err
}

func (t tlsStep) Clone() credentials.TransportCredentials {
	return tlsStep{t.TransportCredentials.Clone(), t.why}
}

// probeGRPC asks the server of it for its health, once, on one fresh connection made by d.
// The library has no say in where it connects: the dialer knows the host and the port and
// ignores what it is handed, so no resolver, no unix socket and no proxy of the environment
// can lead elsewhere, and a second connection, which the library makes by itself after some
// failures, is refused.
func (p *NetProber) probeGRPC(ctx context.Context, it *Item, d *net.Dialer) Result {
	useTLS, host, port, service, ok := it.grpcTarget()
	if !ok {
		return Result{Class: ClassOther}
	}
	addr, why, once := net.JoinHostPort(host, port), &cause{}, make(chan struct{}, 1)
	creds := insecure.NewCredentials()
	if useTLS { // checked against the host of the authority
		creds = tlsStep{credentials.NewTLS(&tls.Config{RootCAs: p.roots, MinVersion: tls.VersionTLS12}), why}
	}
	conn, err := grpc.NewClient("passthrough:///monitor", grpc.WithTransportCredentials(creds), grpc.WithAuthority(addr),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			select {
			case once <- struct{}{}:
			default:
				return nil, errOneConnection
			}
			c, err := d.DialContext(ctx, "tcp", addr)
			if err != nil {
				return nil, why.note(err)
			}
			return c, nil
		}),
		// The library stops connecting after 20 seconds of its own; a check may wait longer. Never
		// the same limit as the check's: the two would race for the reason.
		grpc.WithConnectParams(grpc.ConnectParams{Backoff: backoff.DefaultConfig, MinConnectTimeout: time.Duration(it.TimeoutMS)*time.Millisecond + 5*time.Second}),
		grpc.WithNoProxy(), grpc.WithDisableRetry(), grpc.WithDisableServiceConfig(), grpc.WithMaxHeaderListSize(maxGRPCHeaders),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxGRPCAnswer)), grpc.WithUserAgent("ahto-monitor"))
	if err != nil {
		return Result{Class: ClassOther}
	}
	defer func() { _ = conn.Close() }()
	start := time.Now()
	ans, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{Service: service})
	r := Result{LatencyMS: since(start)}
	switch {
	case err == nil && ans.GetStatus() == healthpb.HealthCheckResponse_SERVING:
		r.OK = true
		return judge(it, r)
	case err == nil:
		r.Class = ClassStatus
	default:
		r.Class = classifyGRPC(ctx, why.first(), err)
	}
	return r
}

// classifyGRPC names why a call failed: by the connection's own error when it has one.
func classifyGRPC(ctx context.Context, conn, call error) uint8 {
	if conn != nil {
		if c := classify(conn); c != ClassOther || !errors.Is(conn, errTLS) {
			return c
		}
		return ClassTLS
	}
	if ctx.Err() != nil {
		return ClassTimeout
	}
	switch status.Code(call) {
	case codes.NotFound, codes.Unimplemented, codes.Unauthenticated, codes.PermissionDenied:
		return ClassStatus
	}
	return ClassOther
}
