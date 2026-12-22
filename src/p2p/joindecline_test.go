package p2p

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// withRevoke gives the rig's server the Revoke op the gateway has.
func (r *pairRig) withRevoke() {
	r.srv.ops.Revoke = revokeOp(r.sa, Network{ID: "acme", CA: r.ca}, r.cakey)
}

// revokeOp is the Revoke op the gateway has: it signs the revoke entry into the log file of s,
// under the file's lock, as a running node saves the same file.
func revokeOp(s Settings, net Network, key crypto.PrivKey) func(context.Context, string, peer.ID) (int64, error) {
	path := s.LogPath(net)
	return func(_ context.Context, _ string, id peer.ID) (idx int64, err error) {
		err = WithLogLock(path, func() error {
			l, err := LoadLog(path, net.ID, nil, "")
			if err != nil {
				return err
			}
			e, err := l.Add(key, Entry{Action: ActRevoke, Peer: id.String()})
			if err != nil {
				return err
			}
			idx = int64(e.Index) //nolint:gosec // a log index
			return l.Save(path)
		})
		return idx, err
	}
}

func reasonOf(t *testing.T, err error) (codes.Code, string) {
	t.Helper()
	st, ok := status.FromError(err)
	if !ok {
		t.Fatalf("not a status: %v", err)
	}
	for _, d := range st.Details() {
		if ei, ok := d.(interface{ GetReason() string }); ok {
			return st.Code(), ei.GetReason()
		}
	}
	return st.Code(), ""
}

// An admin declines a waiting request: the entry is signed, the request leaves the list, and
// the joiner's next status reads declined.
func TestDeclineJoinRequest(t *testing.T) {
	r := newPairRig(t)
	r.hold = true
	r.withRevoke()
	id := iid(1)
	text := r.live(t, id, time.Minute)
	if _, err := r.announce(t, text, id); err != nil {
		t.Fatal(err)
	}
	if rs, _, _ := r.admin.JoinRequests(); len(rs) != 1 {
		t.Fatalf("%d requests waiting, want 1", len(rs))
	}
	joiner := r.joiner.ID().String()
	// Typed refusals first: a peer nobody heard from, and a node that holds no CA key.
	_, err := r.srv.DeclineJoinRequest(t.Context(), &p2pv1.DeclineJoinRequestRequest{Network: "acme", PeerId: randomID(t).String()})
	if c, reason := reasonOf(t, err); c != codes.NotFound || reason != ReasonJoinRequestUnknown {
		t.Errorf("unknown peer: %v %q", c, reason)
	}
	res, err := r.srv.DeclineJoinRequest(t.Context(), &p2pv1.DeclineJoinRequestRequest{Network: "acme", PeerId: joiner})
	if err != nil {
		t.Fatal(err)
	}
	if res.GetPeerId() != joiner || res.GetEntryIndex() < 2 {
		t.Errorf("answer %v", res)
	}
	if rs, _, _ := r.admin.JoinRequests(); len(rs) != 0 {
		t.Errorf("%d requests still waiting", len(rs))
	}
	r.settle(t)
	r.connect(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if st, _, _, _, _ := r.joiner.JoinStatus(ctx); st != JoinDeclined {
		t.Errorf("the joiner reads %v, want declined", st)
	}
	// A second decline finds no request.
	_, err = r.srv.DeclineJoinRequest(t.Context(), &p2pv1.DeclineJoinRequestRequest{Network: "acme", PeerId: joiner})
	if c, reason := reasonOf(t, err); c != codes.NotFound || reason != ReasonJoinRequestUnknown {
		t.Errorf("second decline: %v %q", c, reason)
	}
}

// A peer the log admitted already is not declined.
func TestDeclineJoinRequestAdmitted(t *testing.T) {
	r := newPairRig(t)
	r.hold = true
	r.withRevoke()
	id := iid(1)
	text := r.live(t, id, time.Minute)
	if _, err := r.announce(t, text, id); err != nil {
		t.Fatal(err)
	}
	net := Network{ID: "acme", CA: r.ca}
	l, err := LoadLog(r.sa.LogPath(net), net.ID, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	admit(t, l, r.cakey, r.joiner.ID(), "Ada")
	if err := l.Save(r.sa.LogPath(net)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.admin.ReloadLog(); err != nil {
		t.Fatal(err)
	}
	_, err = r.srv.DeclineJoinRequest(t.Context(), &p2pv1.DeclineJoinRequestRequest{Network: "acme", PeerId: r.joiner.ID().String()})
	if c, reason := reasonOf(t, err); c != codes.FailedPrecondition || reason != ReasonAlreadyMember {
		t.Errorf("admitted peer: %v %q", c, reason)
	}
}

// A joiner that lost its record (a restart) announces again at once: the same invite and name
// replace its waiting request. Another name or invite still meets the limit.
func TestReannounceSameRequest(t *testing.T) {
	r := newPairRig(t)
	r.hold = true
	id := iid(1)
	text := r.live(t, id, time.Minute)
	first, err := r.announce(t, text, id)
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.announce(t, text, id)
	if err != nil {
		t.Fatalf("the same request again: %v", err)
	}
	rs, _, _ := r.admin.JoinRequests()
	if len(rs) != 1 || rs[0].Code != second.Code {
		t.Fatalf("waiting %v, want one request with code %s (first %s)", rs, second.Code, first.Code)
	}
	r.name = "Another name"
	_, err = r.announce(t, text, id)
	if err == nil || !strings.Contains(err.Error(), ReasonJoinRateLimited) {
		t.Errorf("another name: %v, want %s", err, ReasonJoinRateLimited)
	}
	r.name = ""
	other := iid(2)
	text2 := r.live(t, other, time.Minute)
	_, err = r.announce(t, text2, other)
	if err == nil || !strings.Contains(err.Error(), ReasonJoinRateLimited) {
		t.Errorf("another invite: %v, want %s", err, ReasonJoinRateLimited)
	}
}
