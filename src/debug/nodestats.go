package debug

import (
	"context"
	"errors"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/nodestats"
)

// SetNodeStats gives the server the collector GetNodeStats answers from; without one the
// call answers UNAVAILABLE.
func (s *Server) SetNodeStats(c *nodestats.Collector) { s.stats.Store(c) }

// GetNodeStats answers the signed snapshot (atlas/rfc/0037). It does not read the debug
// store, so it is not held by public and remote mode the way the other calls are; it
// follows the p2p service instead: with sign-in on the gateway makes it admin only, and
// without sign-in a public gateway or one taking remote clients refuses it here as well.
func (s *Server) GetNodeStats(ctx context.Context, req *debugv1.GetNodeStatsRequest) (*debugv1.GetNodeStatsResponse, error) {
	if (s.public.Load() || s.remote.Load()) && !s.signIn.Load() {
		return nil, status.Error(codes.PermissionDenied, "node stats need a sign-in or a loopback gateway")
	}
	c := s.stats.Load()
	if c == nil {
		return nil, status.Error(codes.Unavailable, "this node has no key to sign stats with")
	}
	d, err := c.Snapshot(ctx, nodestats.Window(req.GetWindowSeconds()))
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return nil, status.FromContextError(err).Err()
	case err != nil:
		return nil, internal(err)
	}
	return &debugv1.GetNodeStatsResponse{Schema: d.Schema, Body: d.Body, Fingerprint: d.Fingerprint, Key: d.Key, Signature: d.Signature}, nil
}
