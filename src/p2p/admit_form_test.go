package p2p

import (
	"context"
	"slices"
	"testing"

	"github.com/libp2p/go-libp2p/core/peer"
	"google.golang.org/grpc/codes"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
)

// admitText is admit with the peer id as the caller wrote it.
func (a *admitRig) admitText(peerID, invite, key string) error {
	_, err := a.srv.AdmitMember(context.Background(), &p2pv1.AdmitMemberRequest{
		Network: "acme", PeerId: peerID, InviteId: invite, SigningKey: key,
	})
	return err
}

// cidText is the joiner's peer id in its other text form, a CIDv1.
func (a *admitRig) cidText(t *testing.T) string {
	t.Helper()
	id := a.joiner.ID()
	text := peer.ToCid(id).String()
	if d, err := peer.Decode(text); err != nil || d != id || text == id.String() {
		t.Fatalf("%q is not a second text form of %s: %v", text, id, err)
	}
	return text
}

func (a *admitRig) wantUntouched(t *testing.T) {
	t.Helper()
	if a.called != 0 {
		t.Errorf("Admit ran %d times", a.called)
	}
	if rs, _, _ := a.admin.JoinRequests(); len(rs) != 1 {
		t.Errorf("%d requests waiting, want 1", len(rs))
	}
}

// The waiting request of a peer is found whatever the caller sent with it: an invite id that is
// not the request's is refused, and never read as a peer with no request.
func TestAdmitMemberRefusesAnotherInviteID(t *testing.T) {
	for _, c := range []struct {
		name string
		key  bool
		cid  bool
	}{{"no key", false, false}, {"the request's key", true, false}, {"no key, CID form", false, true}, {"the request's key, CID form", true, true}} {
		t.Run(c.name, func(t *testing.T) {
			a := newAdmitRig(t)
			id, key := a.joiner.ID().String(), ""
			if c.cid {
				id = a.cidText(t)
			}
			if c.key {
				key = a.key
			}
			// Any typed refusal will do; which reason names a wrong invite id is the fix's choice.
			if err := a.admitText(id, iid(9), key); err == nil {
				t.Error("admitted under an invite id that is not the request's")
			}
			a.wantUntouched(t)
		})
	}
}

// A peer id has two text forms; both name the same peer, so both find its request.
func TestAdmitMemberReadsBothPeerIDForms(t *testing.T) {
	for _, form := range []string{"base58", "CID"} {
		text := func(t *testing.T, a *admitRig) string {
			if form == "CID" {
				return a.cidText(t)
			}
			return a.joiner.ID().String()
		}
		for _, own := range []bool{true, false} {
			invite := func(a *admitRig) string {
				if own {
					return a.id
				}
				return ""
			}
			name := form + ", invite id omitted"
			if own {
				name = form + ", invite id sent"
			}
			t.Run(name+", no key", func(t *testing.T) {
				a := newAdmitRig(t)
				wantReason(t, "no key echoed", a.admitText(text(t, a), invite(a), ""), codes.FailedPrecondition, ReasonSigningKeyChanged)
				a.wantUntouched(t)
			})
			t.Run(name+", the request's key", func(t *testing.T) {
				a := newAdmitRig(t)
				if err := a.admitText(text(t, a), invite(a), a.key); err != nil || a.called != 1 {
					t.Fatalf("admit: %v (called %d)", err, a.called)
				}
				if !slices.Equal(a.roles, []string{RoleMember, RoleClient}) {
					t.Errorf("phone roles = %v, want member and client", a.roles)
				}
				if rs, _, _ := a.admin.JoinRequests(); len(rs) != 0 {
					t.Errorf("%d requests after the admit", len(rs))
				}
			})
		}
	}
}

// DeclineJoinRequest finds the request by either form too, and takes it off the list.
func TestDeclineJoinRequestReadsBothPeerIDForms(t *testing.T) {
	for _, form := range []string{"base58", "CID"} {
		t.Run(form, func(t *testing.T) {
			a := newAdmitRig(t)
			a.withRevoke()
			a.srv.ops.Revoke = a.pairRig.srv.ops.Revoke
			id := a.joiner.ID().String()
			if form == "CID" {
				id = a.cidText(t)
			}
			if _, err := a.srv.DeclineJoinRequest(t.Context(), &p2pv1.DeclineJoinRequestRequest{Network: "acme", PeerId: id}); err != nil {
				t.Fatal(err)
			}
			if rs, _, _ := a.admin.JoinRequests(); len(rs) != 0 {
				t.Errorf("%d requests still waiting", len(rs))
			}
		})
	}
}

// With no waiting request an admit stays a human act, in either form of the peer id.
func TestAdmitMemberWithNoRequestTakesBothForms(t *testing.T) {
	a := newAdmitRig(t)
	other := randomID(t)
	for i, text := range []string{other.String(), peer.ToCid(other).String()} {
		if err := a.admitText(text, "", ""); err != nil || a.called != i+1 {
			t.Errorf("%s: %v (called %d)", text, err, a.called)
		}
	}
	if len(a.roles) != 0 {
		t.Errorf("an admit with no request got roles %v", a.roles)
	}
	if rs, _, _ := a.admin.JoinRequests(); len(rs) != 1 {
		t.Errorf("%d requests waiting, want the joiner's", len(rs))
	}
}

// A peer may wait under two invites. Each is admitted under its own invite id, the older too:
// an id is only another invite's when none of the peer's requests has it.
func TestAdmitMemberFindsTheOlderOfTwoRequests(t *testing.T) {
	a := newAdmitRig(t)
	rs, _, _ := a.admin.JoinRequests()
	if len(rs) != 1 {
		t.Fatalf("%d requests waiting, want 1", len(rs))
	}
	newer := rs[0]
	newer.InviteID = iid(2)
	if !a.admin.pair.add(newer) {
		t.Fatal("the second request was not taken")
	}
	wantReason(t, "the older invite, no key", a.admit(a.id, ""), codes.FailedPrecondition, ReasonSigningKeyChanged)
	if err := a.admit(a.id, a.key); err != nil || a.called != 1 {
		t.Fatalf("the older invite: %v (called %d)", err, a.called)
	}
}
