package p2p

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// joinRequestList is rs as the service reports them.
func joinRequestList(rs []JoinRequest) []*p2pv1.JoinRequest {
	out := make([]*p2pv1.JoinRequest, len(rs))
	for i, r := range rs {
		out[i] = &p2pv1.JoinRequest{
			PeerId: r.Peer.String(), Name: r.Name, DeviceKind: p2pv1.DeviceKind(r.Kind), InviteId: r.InviteID,
			CompareCode: r.Code, SigningKey: EncodeSigningKey(r.SigningKey), KeyId: AnswerKeyID(r.SigningKey), Received: timestamppb.New(r.Received), Expires: timestamppb.New(r.Expires),
		}
	}
	return out
}

// ListJoinRequests lists the join requests waiting on this node. They are in memory only.
func (s *Server) ListJoinRequests(_ context.Context, req *p2pv1.ListJoinRequestsRequest) (*p2pv1.ListJoinRequestsResponse, error) {
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	defer nd.leave()
	rs, _, _ := nd.JoinRequests()
	return &p2pv1.ListJoinRequestsResponse{Requests: joinRequestList(rs)}, nil
}

// WatchJoinRequests sends the waiting requests, then the whole list again at each change: a
// request arrives, is admitted, revoked or expires. It is woken by the change, not polled, and
// ends when the caller goes away or the node is replaced.
func (s *Server) WatchJoinRequests(req *p2pv1.WatchJoinRequestsRequest, stream grpc.ServerStreamingServer[p2pv1.WatchJoinRequestsResponse]) error {
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return err
	}
	defer nd.leave()
	gone, ok := s.watching(nd.Node)
	if !ok {
		return nodeRestarted()
	}
	ctx := stream.Context()
	var (
		last []JoinRequest
		sent bool
	)
	for {
		rs, changed, next := nd.JoinRequests()
		if !sent || !sameRequests(last, rs) {
			if err := stream.Send(&p2pv1.WatchJoinRequestsResponse{Requests: joinRequestList(rs)}); err != nil {
				return err
			}
			last, sent = rs, true
		}
		var expiry <-chan time.Time
		var t *time.Timer
		if !next.IsZero() {
			t = time.NewTimer(time.Until(next))
			expiry = t.C
		}
		select {
		case <-ctx.Done():
			if t != nil {
				t.Stop()
			}
			return nil
		case <-gone:
			if t != nil {
				t.Stop()
			}
			return nodeRestarted()
		case <-changed:
		case <-expiry:
		}
		if t != nil {
			t.Stop()
		}
	}
}

func sameRequests(a, b []JoinRequest) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].Received.Equal(b[i].Received) || a[i].Peer != b[i].Peer || a[i].InviteID != b[i].InviteID || a[i].Code != b[i].Code ||
			a[i].Name != b[i].Name || a[i].Kind != b[i].Kind || !bytes.Equal(a[i].SigningKey, b[i].SigningKey) || !a[i].Expires.Equal(b[i].Expires) {
			return false
		}
	}
	return true
}

// maxAnnounceAddrs is the most bootstrap addresses of an invite AnnounceJoin tries.
const maxAnnounceAddrs = 4

// AnnounceJoin sends this node's join request to the admin its invite names (Node.Announce, the
// one join path the phone library uses too) and answers the compare code. Its request is never
// logged here.
func (s *Server) AnnounceJoin(ctx context.Context, req *p2pv1.AnnounceJoinRequest) (*p2pv1.AnnounceJoinResponse, error) {
	if s.ops.OpenInvite == nil {
		return nil, status.Error(codes.Unimplemented, "this gateway cannot join networks")
	}
	if req.GetInvite() == "" || req.GetName() == "" {
		return nil, status.Error(codes.InvalidArgument, "invite and name are required")
	}
	kind := req.GetDeviceKind()
	if kind <= p2pv1.DeviceKind_DEVICE_KIND_UNSPECIFIED || int(kind) >= len(DeviceKinds) {
		return nil, status.Error(codes.InvalidArgument, "device_kind is required")
	}
	if !ValidJoinName(req.GetName()) {
		return nil, protocol.ReasonStatus(codes.InvalidArgument, ReasonJoinNameRefused, "the name is not valid: at most 64 bytes of NFC text with no control character", nil)
	}
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return nil, s.notRunning(ctx, req.GetNetwork(), err)
	}
	defer nd.leave()
	if live, named := nd.g.policy.Load().standing(nd.h.ID()); named && live {
		return nil, protocol.ReasonStatus(codes.AlreadyExists, ReasonAlreadyMember, "this node is a member of the network already", nil)
	}
	info, err := s.ops.OpenInvite(req.GetInvite(), nd.fingerprint(), time.Now())
	if err != nil || info.Network != req.GetNetwork() || !ValidInviteID(info.ID) {
		reason := ReasonInviteUnknown
		if err != nil && !info.Expires.IsZero() && !time.Now().Before(info.Expires) {
			reason = ReasonInviteExpired
		}
		return nil, protocol.ReasonStatus(codes.InvalidArgument, reason, "the invite does not open: "+reason, nil)
	}
	// One deadline for the whole call and at most maxAnnounceAddrs addresses: an invite cannot
	// make the call dial for minutes.
	ctx, cancel := context.WithTimeout(ctx, PairingLife)
	defer cancel()
	var last error
	for i, a := range info.Bootstrap {
		if i >= maxAnnounceAddrs {
			break
		}
		ai, err := peer.AddrInfoFromString(a)
		if err != nil {
			continue
		}
		err = nd.h.Connect(ctx, *ai)
		var res JoinResult
		if err == nil {
			res, err = nd.announce(ctx, ai.ID, req.GetInvite(), info.ID, req.GetName(), uint8(kind), nil, info.Expires) //nolint:gosec // kind is below len(DeviceKinds)
		}
		var ref joinRefusal
		switch {
		case err == nil:
			return &p2pv1.AnnounceJoinResponse{CompareCode: res.Code, AdminPeerId: res.Admin.String()}, nil
		case errors.As(err, &ref):
			return nil, joinReasonStatus(string(ref))
		case ctx.Err() != nil:
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		last = err
	}
	msg := "no admin in the invite answered"
	if last != nil {
		msg += ": " + last.Error()
	}
	return nil, protocol.ReasonStatus(codes.Unavailable, ReasonAdminUnreachable, msg, nil)
}

// notRunning is err for a network this node does not run: a network the saved settings hold
// is one JoinNetwork saved and the gateway has not started, so the caller restarts it.
func (s *Server) notRunning(ctx context.Context, network string, err error) error {
	if s.ops.Saved != nil {
		if saved, e := s.ops.Saved(ctx); e == nil {
			for _, n := range saved.Networks {
				if n.ID == network {
					return protocol.ReasonStatus(codes.FailedPrecondition, ReasonNetworkNotRunning,
						"the network is saved but not started: restart the gateway, then announce again", map[string]string{"restart_required": "true"})
				}
			}
		}
	}
	return err
}

// joinReasonStatus is an admin's refusal as a typed status: the codes follow JoinNetwork's
// (a bad invite is INVALID_ARGUMENT) and the admin's limits are RESOURCE_EXHAUSTED. A reason
// this build does not know is reported as join_refused, never repeated.
func joinReasonStatus(reason string) error {
	code := codes.InvalidArgument
	switch reason {
	case ReasonJoinRateLimited, ReasonJoinRequestsFull:
		code = codes.ResourceExhausted
	case ReasonPairingClosed:
		code = codes.FailedPrecondition
	case ReasonInviteExpired, ReasonInviteUnknown, ReasonInviteRevoked, ReasonCommitMismatch, ReasonJoinNameRefused,
		ReasonJoinFrameRefused, ReasonSigningKeyInvalid, ReasonSigningProofInvalid:
	default:
		reason = "join_refused"
	}
	return protocol.ReasonStatus(code, reason, "the admin refused the join: "+reason, nil)
}

// GetJoinStatus is where this node's join request stands (Node.JoinStatus).
func (s *Server) GetJoinStatus(ctx context.Context, req *p2pv1.GetJoinStatusRequest) (*p2pv1.GetJoinStatusResponse, error) {
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return nil, err
	}
	defer nd.leave()
	st, code, admin, announced, checked := nd.JoinStatus(ctx)
	out := &p2pv1.GetJoinStatusResponse{State: p2pv1.JoinState(st), CompareCode: code}
	if st != JoinNone {
		out.AdminPeerId = admin.String()
		out.Announced = timestamppb.New(announced)
		if !checked.IsZero() {
			out.Checked = timestamppb.New(checked)
		}
	}
	return out, nil
}

// DeclineJoinRequest declines the waiting join request of a peer: the revoke entry is signed
// into the log (Ops.Revoke, the code `ahto p2p revoke` runs), so the joiner's next status reads
// declined, and the request leaves the list.
func (s *Server) DeclineJoinRequest(ctx context.Context, req *p2pv1.DeclineJoinRequestRequest) (*p2pv1.DeclineJoinRequestResponse, error) {
	nd, id, err := s.revokeTarget(req)
	if err != nil {
		return nil, err
	}
	defer nd.leave()
	if live, named := nd.g.policy.Load().standing(id); named && live {
		return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonAlreadyMember, "the peer is admitted already: revoke it instead", nil)
	}
	pend, ok := nd.pair.pending(req.GetPeerId(), "")
	if !ok {
		return nil, protocol.ReasonStatus(codes.NotFound, ReasonJoinRequestUnknown, "no join request of this peer is waiting", nil)
	}
	idx, err := s.revokePeer(ctx, nd.Node, id, func() { nd.pair.drop(req.GetPeerId(), pend.InviteID) })
	if err != nil {
		return nil, err
	}
	return &p2pv1.DeclineJoinRequestResponse{PeerId: req.GetPeerId(), EntryIndex: idx}, nil
}

// RevokeMember removes a live member of the network's membership log: the revoke entry is
// signed into the log and the running node reads it at once, so the member's connections close
// and the connected members get the entry. A peer the identity log admits is refused: that log
// decides first, so an entry in this one would remove nothing.
func (s *Server) RevokeMember(ctx context.Context, req *p2pv1.RevokeMemberRequest) (*p2pv1.RevokeMemberResponse, error) {
	nd, id, err := s.revokeTarget(req)
	if err != nil {
		return nil, err
	}
	defer nd.leave()
	if id == nd.h.ID() {
		return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonOwnNode, "this is the node's own peer ID: a node does not remove itself", nil)
	}
	pol := nd.g.policy.Load()
	if pol.v2 != nil {
		if _, live, _ := pol.v2.admits(id, time.Now()); live {
			return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonIdentityMember, "the identity log admits this peer: revoke it there", nil)
		}
	}
	if pol.log == nil || !pol.member(id) {
		return nil, protocol.ReasonStatus(codes.NotFound, ReasonMemberUnknown, "the membership log names no live member with this peer ID", nil)
	}
	idx, err := s.revokePeer(ctx, nd.Node, id, nil)
	if err != nil {
		return nil, err
	}
	return &p2pv1.RevokeMemberResponse{PeerId: req.GetPeerId(), EntryIndex: idx}, nil
}

// revokeTarget is the running node and the peer a revoke names, on the admin that can sign it.
// The caller leaves the node (nd.leave) when the error is nil.
func (s *Server) revokeTarget(req interface {
	GetNetwork() string
	GetPeerId() string
}) (held, peer.ID, error) {
	if s.ops.Revoke == nil {
		return held{}, "", status.Error(codes.Unimplemented, "this gateway cannot sign a revoke entry")
	}
	if req.GetNetwork() == "" || req.GetPeerId() == "" {
		return held{}, "", status.Error(codes.InvalidArgument, "network and peer_id are required")
	}
	id, err := peer.Decode(req.GetPeerId())
	if err != nil {
		return held{}, "", status.Errorf(codes.InvalidArgument, "peer_id: %v", err)
	}
	nd, err := s.node(req.GetNetwork())
	if err != nil {
		return held{}, "", err
	}
	if !nd.admin {
		nd.leave()
		return held{}, "", protocol.ReasonStatus(codes.FailedPrecondition, ReasonNotAdmin, "this node does not hold the network's CA key", nil)
	}
	return nd, id, nil
}

// revokePeer signs the revoke entry of id into nd's log, runs signed (nil for nothing), and has
// the node read its log: it closes the peer's connections and syncs with the connected members.
func (s *Server) revokePeer(ctx context.Context, nd *Node, id peer.ID, signed func()) (int64, error) {
	idx, err := s.ops.Revoke(ctx, nd.n.ID, id)
	if err != nil {
		return 0, opError(err)
	}
	if signed != nil {
		signed()
	}
	if _, err := nd.ReloadLog(); err != nil {
		return 0, status.Errorf(codes.Internal, "the revoke entry is signed, but the node could not read its log: %v", err)
	}
	return idx, nil
}
