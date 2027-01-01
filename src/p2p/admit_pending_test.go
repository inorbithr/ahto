package p2p

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	ma "github.com/multiformats/go-multiaddr"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// admitRig is a pair rig whose server counts the admits that reach the Admit hook, with one
// keyed request pending from the rig's joiner.
type admitRig struct {
	*pairRig
	srv    *Server
	called int
	roles  []string // the roles of the last request that reached Admit
	id     string
	key    string // the text form of the joiner's signing key
}

func newAdmitRig(t *testing.T) *admitRig {
	t.Helper()
	r := newPairRig(t)
	a := &admitRig{pairRig: r, id: iid(1)}
	a.srv = NewServer([]*Node{r.admin}, nil).WithOps(Ops{
		OpenInvite:  fakeOpen,
		RevokedPath: func(id string) string { return r.admin.n.ID + "-" + id + ".revoked" },
		Admit: func(_ context.Context, r *p2pv1.AdmitMemberRequest) (*p2pv1.AdmitMemberResponse, error) {
			a.called++
			a.roles = r.GetRoles()
			return &p2pv1.AdmitMemberResponse{}, nil
		},
	})
	a.srv.revoked = r.srv.revoked
	k := newAnswerKey(t)
	if _, err := pairWithKey(t, r, k, a.id); err != nil {
		t.Fatal(err)
	}
	pub, _ := KeyV2(k)
	a.key = EncodeSigningKey(pub[1:])
	r.settle(t) // the admin's handler is done: a test may swap the pairing clock
	return a
}

func (a *admitRig) admit(invite, key string) error {
	_, err := a.srv.AdmitMember(context.Background(), &p2pv1.AdmitMemberRequest{
		Network: "acme", PeerId: a.joiner.ID().String(), InviteId: invite, SigningKey: key,
	})
	return err
}

func wantReason(t *testing.T, what string, err error, code codes.Code, reason string) {
	t.Helper()
	if status.Code(err) != code || protocol.Reason(err) != reason {
		t.Fatalf("%s: %v (%s), want %s %s", what, err, protocol.Reason(err), code, reason)
	}
}

// AdmitMember reads the pending request itself: an expired request, an empty key, a key that
// is not the request's, an omitted invite id on a revoked invite, a second admit, an admit
// after a revoke and a missing node are all refused, and Admit never runs.
func TestAdmitMemberChecksThePendingRequest(t *testing.T) {
	t.Run("after expiry", func(t *testing.T) {
		a := newAdmitRig(t)
		a.admin.pair.mu.Lock()
		a.admin.pair.now = func() time.Time { return time.Now().Add(time.Hour) } // the expire tick reads it under mu
		a.admin.pair.mu.Unlock()
		wantReason(t, "expired request", a.admit(a.id, a.key), codes.FailedPrecondition, ReasonSigningKeyChanged)
		if a.called != 0 {
			t.Fatal("Admit ran")
		}
	})
	t.Run("empty key", func(t *testing.T) {
		a := newAdmitRig(t)
		wantReason(t, "no key echoed", a.admit(a.id, ""), codes.FailedPrecondition, ReasonSigningKeyChanged)
		wantReason(t, "wrong key", a.admit(a.id, EncodeSigningKey(make([]byte, SigningKeyLen))), codes.FailedPrecondition, ReasonSigningKeyChanged)
		if a.called != 0 {
			t.Fatal("Admit ran")
		}
	})
	t.Run("omitted invite id on a revoked invite", func(t *testing.T) {
		a := newAdmitRig(t)
		if _, err := a.srv.revoked.Add("acme", a.id, time.Now().Add(time.Hour), time.Now()); err != nil {
			t.Fatal(err)
		}
		wantReason(t, "revoked invite, id omitted", a.admit("", a.key), codes.FailedPrecondition, ReasonInviteRevoked)
		if a.called != 0 {
			t.Fatal("Admit ran")
		}
	})
	t.Run("twice", func(t *testing.T) {
		a := newAdmitRig(t)
		if err := a.admit(a.id, a.key); err != nil || a.called != 1 {
			t.Fatalf("first admit: %v (called %d)", err, a.called)
		}
		if rs, _, _ := a.admin.JoinRequests(); len(rs) != 0 {
			t.Fatalf("%d requests after the admit", len(rs))
		}
		wantReason(t, "second admit", a.admit(a.id, a.key), codes.FailedPrecondition, ReasonSigningKeyChanged)
		if a.called != 1 {
			t.Fatalf("Admit ran %d times", a.called)
		}
	})
	t.Run("after a revoke", func(t *testing.T) {
		a := newAdmitRig(t)
		if _, err := a.srv.RevokeInvite(context.Background(), &p2pv1.RevokeInviteRequest{Network: "acme", InviteId: a.id}); err != nil {
			t.Fatal(err)
		}
		wantReason(t, "key after revoke", a.admit(a.id, a.key), codes.FailedPrecondition, ReasonSigningKeyChanged)
		wantReason(t, "invite id after revoke", a.admit(a.id, ""), codes.FailedPrecondition, ReasonInviteRevoked)
		if a.called != 0 {
			t.Fatal("Admit ran")
		}
	})
	t.Run("node missing", func(t *testing.T) {
		a := newAdmitRig(t)
		srv := NewServer(nil, nil).WithOps(Ops{Admit: func(context.Context, *p2pv1.AdmitMemberRequest) (*p2pv1.AdmitMemberResponse, error) {
			a.called++
			return &p2pv1.AdmitMemberResponse{}, nil
		}})
		_, err := srv.AdmitMember(context.Background(), &p2pv1.AdmitMemberRequest{Network: "acme", PeerId: a.joiner.ID().String(), SigningKey: a.key})
		if err == nil || a.called != 0 {
			t.Fatalf("a key with no node to check it: %v (called %d)", err, a.called)
		}
	})
	t.Run("the request's key and invite pass", func(t *testing.T) {
		a := newAdmitRig(t)
		if err := a.admit("", a.key); err != nil || a.called != 1 { // the invite id is read from the request
			t.Fatalf("admit: %v (called %d)", err, a.called)
		}
	})
}

// upgradedConn is the part of a network.Conn that InterceptUpgraded reads.
type upgradedConn struct {
	network.Conn
	id  peer.ID
	dir network.Direction
}

func (c upgradedConn) RemotePeer() peer.ID           { return c.id }
func (c upgradedConn) RemoteMultiaddr() ma.Multiaddr { return ma.StringCast("/ip4/203.0.113.9/tcp/1") }
func (c upgradedConn) Stat() network.ConnStats {
	return network.ConnStats{Stats: network.Stats{Direction: c.dir}}
}

// The race: a stranger passes InterceptSecured while an invite is live, the invite ends before
// InterceptUpgraded, and the stranger is refused, not accepted unregistered. A member, and an
// outbound connection, still pass.
func TestGaterRefusesAStrangerWhenTheInviteEndsBetweenTheTwoHooks(t *testing.T) {
	r := newPairRig(t)
	g := r.admin.g
	id := iid(1)
	r.live(t, id, time.Minute)
	stranger := randomID(t)
	if !g.InterceptSecured(network.DirInbound, stranger, nil) {
		t.Fatal("the secured gate refused a stranger while an invite is live")
	}
	r.admin.pair.expireInvite(id) // the invite ends between the two hooks
	if ok, _ := g.InterceptUpgraded(upgradedConn{id: stranger, dir: network.DirInbound}); ok {
		t.Fatal("the stranger was accepted with no live invite")
	}
	if r.admin.pair.lookup(stranger) != nil {
		t.Error("the stranger is a pairing connection")
	}
	if ok, _ := g.InterceptUpgraded(upgradedConn{id: stranger, dir: network.DirOutbound}); !ok {
		t.Error("an outbound connection was refused")
	}
	if ok, _ := g.InterceptUpgraded(upgradedConn{id: r.admin.ID(), dir: network.DirInbound}); !ok {
		t.Error("a member was refused") // the node's own id is on its log
	}
}

// A refused add changes nothing: the table, and the watchers' channel, are as they were.
func TestPairingAddRefusedLeavesTheTable(t *testing.T) {
	p := newPairing("acme")
	far := time.Now().Add(time.Hour)
	for range MaxJoinPerInvite {
		p.add(JoinRequest{Peer: randomID(t), InviteID: iid(1), Expires: far})
	}
	_, ch, _ := p.list(nil)
	if p.add(JoinRequest{Peer: randomID(t), InviteID: iid(1), Expires: far}) {
		t.Fatal("a fourth request was taken")
	}
	select {
	case <-ch:
		t.Error("a refused add woke the watchers")
	default:
	}
	if rs, _, _ := p.list(nil); len(rs) != MaxJoinPerInvite {
		t.Errorf("%d listed", len(rs))
	}
}

// An admin's reason is capped and made printable before it reaches the joiner's error.
func TestReadAnswerCleansTheReason(t *testing.T) {
	long := append([]byte{1}, []byte("bad\x1b[2Jreason\n\xff"+strings.Repeat("x", 500))...)
	_, err := readAnswer(strings.NewReader(string(AppendFrame(nil, long))), 0)
	if err == nil {
		t.Fatal("no error")
	}
	got := err.Error()
	if len(got) > maxReasonLen+len("p2p join: refused: ") || strings.ContainsAny(got, "\x1b\n") || !strings.Contains(got, "bad?[2Jreason??") {
		t.Fatalf("reason %q", got)
	}
}

// The rig's joiner announced as a phone (device kind 1): its admit reaches the log with the
// client role, so the dial loop leaves it alone; an admit with no request is not a phone.
func TestAdmitMemberGivesAPhoneTheClientRole(t *testing.T) {
	a := newAdmitRig(t)
	if err := a.admit(a.id, a.key); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.roles, []string{RoleMember, RoleClient}) {
		t.Errorf("phone roles = %v, want member and client", a.roles)
	}
	a.roles = nil
	if _, err := a.srv.AdmitMember(context.Background(), &p2pv1.AdmitMemberRequest{Network: "acme", PeerId: randomID(t).String()}); err != nil {
		t.Fatal(err)
	}
	if len(a.roles) != 0 {
		t.Errorf("an admit with no request got roles %v", a.roles)
	}
}
