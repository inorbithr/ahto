package identity

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
)

// An open invite counts while the person who made it is a live admin. Accepting it, looking at it
// and the list all say the same.
func TestInviteEndsWithItsMaker(t *testing.T) {
	for _, c := range []struct {
		name string
		end  func(f *fixture, as string) error
	}{
		{"removed", func(f *fixture, as string) error {
			_, err := f.client.Revoke(ctx(origin, as), revokePerson("p1"))
			return err
		}},
		{"no admin now", func(f *fixture, as string) error {
			_, err := f.client.RevokeRole(ctx(origin, as), &identityv1.RevokeRoleRequest{PrincipalId: "p1", Grants: []string{"network.admin"}})
			return err
		}},
	} {
		for _, role := range []identityv1.Role{identityv1.Role_ROLE_MEMBER, identityv1.Role_ROLE_ADMIN} {
			t.Run(c.name+" "+role.String(), func(t *testing.T) {
				f := newFixture(t)
				f.writes()
				maker, other := f.person(t, "p1", RoleAdmin, ""), f.person(t, "p2", RoleAdmin, "")
				inv, err := f.client.CreateInvite(ctx(origin, sessionID(t, f.session(t, maker))), &identityv1.CreateInviteRequest{Role: role})
				if err != nil {
					t.Fatal(err)
				}
				as := sessionID(t, f.session(t, other))
				inviteIs(t, f, as, inv.GetToken(), identityv1.PeekInviteResponse_STATE_VALID, identityv1.State_STATE_ACTIVE)
				if err := c.end(f, as); err != nil {
					t.Fatal(err)
				}
				inviteIs(t, f, as, inv.GetToken(), identityv1.PeekInviteResponse_STATE_REVOKED, identityv1.State_STATE_REVOKED)
				if _, _, err := f.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession); err == nil {
					t.Error("the invite still admits")
				}
				h, _ := base64.RawURLEncoding.DecodeString(inv.GetToken())
				if got, _ := f.log.Snapshot().Invite(sha256.Sum256(h)); !got.Revoked {
					t.Error("the log still holds the invite as open")
				}
				if c.name != "no admin now" {
					return
				}
				if _, err := f.client.GrantRole(ctx(origin, as), &identityv1.GrantRoleRequest{PrincipalId: "p1", Role: identityv1.Role_ROLE_ADMIN}); err != nil {
					t.Fatal(err)
				}
				if _, _, err := f.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession); err == nil {
					t.Error("the invite came back with the role")
				}
			})
		}
	}
}

// A suspension stops the maker's invites and lifting it brings them back.
func TestInviteRestsWhileItsMakerIsSuspended(t *testing.T) {
	h := newHolderNet(t)
	inv, err := h.client.CreateInvite(ctx(origin, sessionID(t, h.session(t, h.keys["p2"]))), &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
	if err != nil {
		t.Fatal(err)
	}
	as := sessionID(t, h.session(t, h.keys["p1"]))
	admitWorkload(t, h.fixture, as, "phone", identityv1.TransportRole_TRANSPORT_ROLE_CLIENT)
	r, err := h.client.Revoke(ctx(origin, as), revokePerson("p2"))
	if err != nil {
		t.Fatal(err)
	}
	if _, held := h.log.Snapshot().Suspension("p2"); !held {
		t.Fatal("p2 is not suspended")
	}
	if ri := r.GetRestingInvites(); len(ri) != 1 || ri[0].GetId() != inv.GetInvite().GetId() || ri[0].GetPhase() != identityv1.Invite_PHASE_RESTING || staying(r) != "phone" {
		t.Errorf("the suspension answers the resting invites %v and the workloads %q", ri, staying(r))
	}
	// The public page says withdrawn, as for any closed invite: a suspension is not told there.
	inviteIs(t, h.fixture, as, inv.GetToken(), identityv1.PeekInviteResponse_STATE_REVOKED, identityv1.State_STATE_REVOKED)
	if _, _, err := h.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession); err == nil {
		t.Fatal("a suspended admin's invite admits")
	}
	h.lift(t, "p2")
	inviteIs(t, h.fixture, as, inv.GetToken(), identityv1.PeekInviteResponse_STATE_VALID, identityv1.State_STATE_ACTIVE)
	if _, _, err := h.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession); err != nil {
		t.Errorf("the invite does not admit after the lift: %v", err)
	}
}

// inviteIs checks what PeekInvite and the admin's list say about the network's one invite.
func inviteIs(t *testing.T, f *fixture, as, token string, peek identityv1.PeekInviteResponse_State, state identityv1.State) {
	t.Helper()
	p, err := f.client.PeekInvite(ctx(origin, ""), &identityv1.PeekInviteRequest{Token: token})
	if err != nil || p.GetState() != peek {
		t.Errorf("PeekInvite says %v %v, want %v", p.GetState(), err, peek)
	}
	l, err := f.client.ListInvites(ctx(origin, as), &identityv1.ListInvitesRequest{})
	if err != nil || len(l.GetInvites()) != 1 || l.GetInvites()[0].GetState() != state {
		t.Errorf("ListInvites says %v %v, want one invite, %v", l.GetInvites(), err, state)
	}
}

// An invite whose closing entry was lost is closed before its maker is made an admin again.
func TestGrantRoleClosesOldInvites(t *testing.T) {
	f := newFixture(t)
	f.writes()
	maker, other := f.person(t, "p1", RoleAdmin, ""), f.person(t, "p2", RoleAdmin, "")
	inv, err := f.client.CreateInvite(ctx(origin, sessionID(t, f.session(t, maker))), &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_ADMIN})
	if err != nil {
		t.Fatal(err)
	}
	// The ungrant is written straight into the log, as another node would, so nothing closed the invite.
	steps, err := f.svc.ungrantBits("p1", []string{"network.admin"})
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range steps {
		if _, err := f.svc.write(st.draft, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	as := sessionID(t, f.session(t, other))
	inviteIs(t, f, as, inv.GetToken(), identityv1.PeekInviteResponse_STATE_REVOKED, identityv1.State_STATE_REVOKED)
	if _, err := f.client.GrantRole(ctx(origin, as), &identityv1.GrantRoleRequest{PrincipalId: "p1", Role: identityv1.Role_ROLE_ADMIN}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession); err == nil {
		t.Error("the invite came back with the role")
	}
}

// lift ends the suspension of person with a holder's signature.
func (h *holderNet) lift(t *testing.T, person string) {
	t.Helper()
	hs := ctx(origin, sessionID(t, h.session(t, h.keys["h1"])))
	d, err := h.client.LiftSuspension(hs, &identityv1.LiftSuspensionRequest{PersonId: person})
	if err != nil {
		t.Fatal(err)
	}
	sig, err := p2p.SignDomain(h.keys["h1"], p2p.LiftDomain, d.GetPayload())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.client.LiftSuspension(hs, &identityv1.LiftSuspensionRequest{PersonId: person, Signature: sig}); err != nil {
		t.Fatal(err)
	}
}

// takeAdmin takes network.admin from person: three holders approve it and the wait passes.
func (h *holderNet) takeAdmin(t *testing.T, as context.Context, person string) {
	t.Helper()
	steps, err := h.svc.ungrantBits(person, []string{"network.admin"})
	if err != nil || len(steps) != 1 {
		t.Fatalf("the ungrant: %v %v", steps, err)
	}
	op := p2p.OpDigest(p2p.KindUngrant, steps[0].draft.F[0], steps[0].draft.F[1])
	exp := uint64(h.svc.now().Unix()) + 3600 //nolint:gosec // a test time
	sig, err := p2p.SignDomain(h.keys["p1"], "ahto-request-v1", p2p.RequestMessage(h.log.Network(), exp, op, nil))
	if err != nil {
		t.Fatal(err)
	}
	k, _ := p2p.KeyV2(h.keys["p1"])
	raw, err := h.log.Add(h.admin, p2p.Draft{Kind: p2p.KindAction, Expires: exp, F: [][]byte{k, op[:], nil, sig}})
	if err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256(raw)
	for _, who := range []string{"h1", "h2", "h3"} {
		open := h.log.Snapshot().Cosign().Open
		i := slices.IndexFunc(open, func(a *p2p.Action) bool { return a.ID == id })
		if i < 0 {
			t.Fatal("the action is not open")
		}
		s, err := p2p.SignDomain(h.keys[who], "ahto-approve-v1", open[i].Payload())
		if err != nil {
			t.Fatal(err)
		}
		hk, _ := p2p.KeyV2(h.keys[who])
		if _, err := h.log.Add(h.admin, p2p.Draft{Kind: p2p.KindApprove, F: [][]byte{id[:], hk, s}}); err != nil {
			t.Fatal(err)
		}
	}
	h.off.Add(int64(2 * time.Minute))
	if _, err := h.client.RevokeRole(as, &identityv1.RevokeRoleRequest{PrincipalId: person, Grants: []string{"network.admin"}}); err != nil {
		t.Fatal(err)
	}
}

// Taking the admin role ends the invites for good, whatever a suspension does around it.
func TestInviteEndsWithTheRoleAroundASuspension(t *testing.T) {
	for _, steps := range [][]string{
		{"take", "grant"},
		{"suspend", "take", "lift", "grant"},
		{"suspend", "take", "grant", "lift"},
		{"take", "suspend", "grant"}, // no admin any more, so this removes the person
	} {
		t.Run(strings.Join(steps, " "), func(t *testing.T) {
			h := newHolderNet(t)
			inv, err := h.client.CreateInvite(ctx(origin, sessionID(t, h.session(t, h.keys["p2"]))), &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_ADMIN})
			if err != nil {
				t.Fatal(err)
			}
			as := ctx(origin, sessionID(t, h.session(t, h.keys["p1"])))
			for _, step := range steps {
				switch step {
				case "take":
					h.takeAdmin(t, as, "p2")
				case "suspend":
					_, err = h.client.Revoke(as, revokePerson("p2"))
				case "grant":
					_, err = h.client.GrantRole(as, &identityv1.GrantRoleRequest{PrincipalId: "p2", Role: identityv1.Role_ROLE_ADMIN})
				case "lift":
					h.lift(t, "p2")
				}
				removed := step == "grant" && steps[1] == "suspend" // a grant to a removed person may be refused
				if err != nil && !removed {
					t.Fatalf("%s: %v", step, err)
				}
			}
			if _, _, err := h.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession); err == nil {
				t.Error("the invite came back with the role")
			}
		})
	}
}

// The invites of an admin whose only key is revoked are closed; with another key left they stay.
func TestInviteEndsWithItsMakersLastKey(t *testing.T) {
	for _, spare := range []bool{false, true} {
		f := newFixture(t)
		f.writes()
		maker, other := f.person(t, "p1", RoleAdmin, ""), f.person(t, "p2", RoleAdmin, "")
		if spare {
			k, _ := p2p.KeyV2(newDevice(t))
			f.add(t, f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte("p1"), k, nil, nil}})
		}
		inv, err := f.client.CreateInvite(ctx(origin, sessionID(t, f.session(t, maker))), &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_MEMBER})
		if err != nil {
			t.Fatal(err)
		}
		k, _ := p2p.KeyV2(maker)
		if _, err := f.client.Revoke(ctx(origin, sessionID(t, f.session(t, other))), &identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hex.EncodeToString(k)}}); err != nil {
			t.Fatal(err)
		}
		if !spare { // a new key for the same person brings nothing back
			n, _ := p2p.KeyV2(newDevice(t))
			f.add(t, f.admin, p2p.Draft{Kind: p2p.KindCredential, F: [][]byte{[]byte("p1"), n, nil, nil}})
		}
		if _, _, err := f.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession); (err == nil) != spare {
			t.Errorf("another key left %v: accept answered %v", spare, err)
		}
	}
}

// A linked admin who lost their last key gets a new one by signing in with the provider. Invites
// whose closing entry was lost are closed before that key, so they do not come back with it.
func TestInviteEndsBeforeAProviderKey(t *testing.T) {
	f := newSSOFix(t, nil)
	dev := newDevice(t)
	person := f.signedIn(t, identityv1.Provider_PROVIDER_GOOGLE, dev).GetPerson().GetId()
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(RoleAdmin), F: [][]byte{[]byte(person), nil}})
	inv, err := f.client.CreateInvite(ctx(origin, sessionID(t, f.session(t, dev))), &identityv1.CreateInviteRequest{Role: identityv1.Role_ROLE_ADMIN})
	if err != nil {
		t.Fatal(err)
	}
	// The revoke is written straight into the log, as another node would, so nothing closed the invite.
	d, err := f.svc.revoke(&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_CredentialId{CredentialId: hexKey(mustKey(t, dev))}})
	if err != nil {
		t.Fatal(err)
	}
	f.add(t, f.admin, d)
	if r := f.signedIn(t, identityv1.Provider_PROVIDER_GOOGLE, newDevice(t)); r.GetPerson().GetId() != person || !r.GetAdded() {
		t.Fatalf("the new device is %v, want a new key of %s", r, person)
	}
	if !liveAdmin(f.log.Snapshot(), person) {
		t.Fatal("the person is no admin again, so this proves nothing")
	}
	if _, _, err := f.accept(ctx(origin, ""), inv.GetToken(), newDevice(t), possession); err == nil {
		t.Error("the invite came back with the new key")
	}
}
