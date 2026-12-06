package light

import (
	"context"
	"fmt"
	"net"
	"time"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// Health asks the health service of a running query service at addr whether it serves.
// It is the container health check of the full build (`ahto query-service --check`) and
// of the light build (`ahto health`). TLS and the CA are checked as for a query, unless
// o.SkipVerify is set (the check of a service on this host).
func Health(ctx context.Context, o Options) error {
	host, port, err := net.SplitHostPort(o.Addr)
	if err != nil {
		return err
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	creds, err := o.creds()
	if err != nil {
		return err
	}
	conn, err := grpc.NewClient(net.JoinHostPort(host, port), creds)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	r, err := healthpb.NewHealthClient(conn).Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		return err
	}
	if r.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		return fmt.Errorf("query-service: health is %s", r.GetStatus())
	}
	return nil
}
