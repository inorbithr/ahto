// Package base implements ahto.base.v1.BaseService, the service the gateway always
// carries. It answers from inside the process, so a gateway with no backend in its
// config still has tools to list and a stream to try.
package base

import (
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	basev1 "github.com/0x19/ahto/src/pb/ahto/base/v1"
)

// Limits of Watch.
const (
	DefaultWatchCount    = 3
	MaxWatchCount        = 100
	DefaultWatchInterval = 100 * time.Millisecond
	MaxWatchInterval     = 10 * time.Second
)

// Service is the BaseService server.
type Service struct {
	basev1.UnimplementedBaseServiceServer

	// Version and Environment are what GetInfo answers.
	Version, Environment string
	// Backends answers ListServices. Nil means no backends.
	Backends func() []*basev1.Backend
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

func (s *Service) now() string {
	now := time.Now
	if s.Now != nil {
		now = s.Now
	}
	return now().UTC().Format(time.RFC3339Nano)
}

// Ping echoes the message with the server time.
func (s *Service) Ping(_ context.Context, req *basev1.PingRequest) (*basev1.PingResponse, error) {
	return &basev1.PingResponse{Message: req.GetMessage(), Time: s.now()}, nil
}

// GetInfo returns the version and the environment of the gateway.
func (s *Service) GetInfo(context.Context, *basev1.GetInfoRequest) (*basev1.GetInfoResponse, error) {
	return &basev1.GetInfoResponse{Version: s.Version, Environment: s.Environment}, nil
}

// ListServices returns the backends of the gateway and whether each is ready.
func (s *Service) ListServices(context.Context, *basev1.ListServicesRequest) (*basev1.ListServicesResponse, error) {
	var backends []*basev1.Backend
	if s.Backends != nil {
		backends = s.Backends()
	}
	return &basev1.ListServicesResponse{Backends: backends}, nil
}

// Watch sends count ticks, one per interval, and ends.
func (s *Service) Watch(req *basev1.WatchRequest, stream grpc.ServerStreamingServer[basev1.WatchResponse]) error {
	count := int(req.GetCount())
	interval := time.Duration(req.GetIntervalMs()) * time.Millisecond
	if count == 0 {
		count = DefaultWatchCount
	}
	if interval == 0 {
		interval = DefaultWatchInterval
	}
	if count < 0 || count > MaxWatchCount {
		return status.Errorf(codes.InvalidArgument, "count must be between 1 and %d", MaxWatchCount)
	}
	if interval < 0 || interval > MaxWatchInterval {
		return status.Errorf(codes.InvalidArgument, "interval_ms must be between 1 and %d", MaxWatchInterval.Milliseconds())
	}
	ctx := stream.Context()
	for i := 1; i <= count; i++ {
		if i > 1 {
			select {
			case <-ctx.Done():
				return status.FromContextError(ctx.Err()).Err()
			case <-time.After(interval):
			}
		}
		if err := stream.Send(&basev1.WatchResponse{Sequence: int32(i), Time: s.now()}); err != nil { //nolint:gosec // i is at most MaxWatchCount
			return err
		}
	}
	return nil
}
