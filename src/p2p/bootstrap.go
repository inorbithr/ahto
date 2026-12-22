package p2p

import (
	"context"
	"fmt"
	"slices"

	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// The ErrorInfo reasons of SetNetworkBootstrap, domain protocol.ErrorDomain.
const (
	// ReasonBootstrapInvalid: an address does not parse, does not end in /p2p/<peer id>, or
	// is this node's own peer ID in the network (INVALID_ARGUMENT).
	ReasonBootstrapInvalid = "bootstrap_invalid"
	// ReasonBootstrapNotFound: an address to remove is not in the network's list (NOT_FOUND).
	ReasonBootstrapNotFound = "bootstrap_not_found"
)

// SetNetworkBootstrap adds or removes bootstrap peers of one saved network. The command line
// owns the saved settings file, so Ops.SetBootstrap does the change; this checks the request.
// Bootstrap peers are dialed at start, so the answer says restart_required (Reload does not
// restart a node for a changed bootstrap list).
func (s *Server) SetNetworkBootstrap(ctx context.Context, req *p2pv1.SetNetworkBootstrapRequest) (*p2pv1.SetNetworkBootstrapResponse, error) {
	if s.ops.SetBootstrap == nil {
		return nil, status.Error(codes.Unimplemented, "this gateway cannot change a network's bootstrap")
	}
	if id := req.GetNetwork(); id == "" || !validID(id) {
		return nil, status.Error(codes.InvalidArgument, "network is required, and is a network id")
	}
	if len(req.GetAdd()) == 0 && len(req.GetRemove()) == 0 {
		return nil, status.Error(codes.InvalidArgument, "add or remove at least one address")
	}
	s.rl.mu.Lock() // as LeaveNetwork: a reload never reads a half-written file
	defer s.rl.mu.Unlock()
	res, err := s.ops.SetBootstrap(ctx, req)
	if err != nil {
		return nil, opError(err)
	}
	return res, nil
}

// ChangeBootstrap is the bootstrap list cur after removing remove and adding add. Each
// address must parse and end in /p2p/<peer id>, and not be self (this node's peer ID in the
// network, "" when it has no key yet). Adding an address cur holds is a no-op; removing one
// it does not hold is NOT_FOUND. cur is not changed. The order of cur is kept.
func ChangeBootstrap(cur, add, remove []string, self peer.ID) ([]string, error) {
	for _, a := range slices.Concat(add, remove) {
		ai, err := peer.AddrInfoFromString(a)
		if err != nil {
			return nil, CodedReason(codes.InvalidArgument, ReasonBootstrapInvalid, fmt.Errorf("p2p: bootstrap %q is not a multiaddress ending in /p2p/<peer id>: %w", a, err))
		}
		if self != "" && ai.ID == self {
			return nil, CodedReason(codes.InvalidArgument, ReasonBootstrapInvalid, fmt.Errorf("p2p: bootstrap %q is this node's own peer ID in the network", a))
		}
	}
	next := slices.Clone(cur)
	for _, a := range remove {
		i := slices.Index(next, a)
		if i < 0 {
			return nil, CodedReason(codes.NotFound, ReasonBootstrapNotFound, fmt.Errorf("p2p: bootstrap %q is not in the network's list", a))
		}
		next = slices.Delete(next, i, i+1)
	}
	for _, a := range add {
		if !slices.Contains(next, a) {
			next = append(next, a)
		}
	}
	return next, nil
}
