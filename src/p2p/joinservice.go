package p2p

import (
	"bytes"
	"context"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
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
