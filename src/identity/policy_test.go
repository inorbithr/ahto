package identity

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// An admin sets the profile and the outage through a policy entry; anyone signed in
// reads it back; values the one policy check refuses are InvalidArgument.
func TestNetworkPolicy(t *testing.T) {
	f := newFixture(t)
	f.writes()
	admin := f.person(t, "p1", RoleAdmin, "")
	as := ctx(origin, sessionID(t, f.session(t, admin)))
	akey, _ := p2p.KeyV2(admin)

	got, err := f.client.GetNetworkPolicy(as, &identityv1.GetNetworkPolicyRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if p := got.GetPolicy(); p.GetSessionProfile() != identityv1.NetworkPolicy_SESSION_PROFILE_PERSONAL ||
		p.GetIdleTimeout().AsDuration() != personalIdle || p.GetAbsoluteTimeout() != nil {
		t.Fatalf("founding policy %v", p)
	}

	set, err := f.client.SetNetworkPolicy(as, &identityv1.SetNetworkPolicyRequest{Policy: &identityv1.NetworkPolicy{
		SessionProfile: identityv1.NetworkPolicy_SESSION_PROFILE_ENTERPRISE,
		Outage:         identityv1.OutagePolicy_OUTAGE_POLICY_SERVE_LAST_VERIFIED,
		OutageMinutes:  30,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if p := set.GetPolicy(); p.GetSessionProfile() != identityv1.NetworkPolicy_SESSION_PROFILE_ENTERPRISE ||
		p.GetOutage() != identityv1.OutagePolicy_OUTAGE_POLICY_SERVE_LAST_VERIFIED || p.GetOutageMinutes() != 30 ||
		p.GetIdleTimeout().AsDuration() != enterpriseIdle || p.GetAbsoluteTimeout().AsDuration() != enterpriseLife {
		t.Fatalf("set policy %v", p)
	}
	if snap := f.log.Snapshot(); snap.Profile() != p2p.ProfileEnterprise || snap.Outage() != 30*time.Minute {
		t.Fatalf("the log holds %q and %v", snap.Profile(), snap.Outage())
	}
	if e := f.lastEntry(t); e.Kind != p2p.KindPolicy || string(e.Actor()) != string(akey) {
		t.Fatalf("the policy entry is %v, actor %x", e.Kind, e.Actor())
	}

	// Serving with no minutes takes 15; fail closed is 0; unspecified keeps the profile.
	set, err = f.client.SetNetworkPolicy(as, &identityv1.SetNetworkPolicyRequest{Policy: &identityv1.NetworkPolicy{
		Outage: identityv1.OutagePolicy_OUTAGE_POLICY_SERVE_LAST_VERIFIED,
	}})
	if err != nil || set.GetPolicy().GetOutageMinutes() != 15 ||
		set.GetPolicy().GetSessionProfile() != identityv1.NetworkPolicy_SESSION_PROFILE_ENTERPRISE {
		t.Fatalf("serve default: %v %v", set.GetPolicy(), err)
	}
	set, err = f.client.SetNetworkPolicy(as, &identityv1.SetNetworkPolicyRequest{Policy: &identityv1.NetworkPolicy{
		Outage: identityv1.OutagePolicy_OUTAGE_POLICY_FAIL_CLOSED,
	}})
	if err != nil || set.GetPolicy().GetOutage() != identityv1.OutagePolicy_OUTAGE_POLICY_FAIL_CLOSED || f.log.Snapshot().Outage() != 0 {
		t.Fatalf("fail closed: %v %v", set.GetPolicy(), err)
	}

	serve := identityv1.OutagePolicy_OUTAGE_POLICY_SERVE_LAST_VERIFIED
	for _, c := range []struct {
		name string
		p    *identityv1.NetworkPolicy
		code codes.Code
	}{
		{"outage over an hour", &identityv1.NetworkPolicy{Outage: serve, OutageMinutes: 61}, codes.InvalidArgument},
		{"negative outage", &identityv1.NetworkPolicy{Outage: serve, OutageMinutes: -1}, codes.InvalidArgument},
		{"minutes while failing closed", &identityv1.NetworkPolicy{Outage: identityv1.OutagePolicy_OUTAGE_POLICY_FAIL_CLOSED, OutageMinutes: 5}, codes.InvalidArgument},
		{"minutes without a policy", &identityv1.NetworkPolicy{OutageMinutes: 5}, codes.InvalidArgument},
		{"names", &identityv1.NetworkPolicy{Names: identityv1.NetworkPolicy_NAMES_SHARED}, codes.Unimplemented},
		{"epoch lifetime", &identityv1.NetworkPolicy{EpochLifetime: durationpb.New(time.Hour)}, codes.Unimplemented},
	} {
		_, err := f.client.SetNetworkPolicy(as, &identityv1.SetNetworkPolicyRequest{Policy: c.p})
		if status.Code(err) != c.code {
			t.Errorf("%s: %v, want %v", c.name, err, c.code)
		}
	}
}

// An admin sets which authenticators a passkey may come from: the policy reads the AAGUIDs
// back as UUIDs, a request that sets only them writes only an authenticators entry, one
// that changes nothing writes nothing, and one that would refuse the caller's own passkey
// is refused.
func TestNetworkPolicyAuthenticators(t *testing.T) {
	f, as := passkeyFixture(t)
	pk := newPasskey(t, false)
	pk.flags |= flagBE | flagBS
	p, secret := f.join(t, as, pk)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindGrant, Arg: uint64(RoleAdmin), F: [][]byte{[]byte(p), nil}})
	ps := ctx(origin, sessionID(t, secret))
	mine, other := uuid.UUID(pk.aaguid).String(), uuid.NewString()
	set := func(c context.Context, a *identityv1.NetworkPolicy_Authenticators) (*identityv1.NetworkPolicy, error) {
		resp, err := f.client.SetNetworkPolicy(c, &identityv1.SetNetworkPolicyRequest{Policy: &identityv1.NetworkPolicy{Authenticators: a}})
		return resp.GetPolicy(), err
	}

	got, err := f.client.GetNetworkPolicy(as, &identityv1.GetNetworkPolicyRequest{})
	if a := got.GetPolicy().GetAuthenticators(); err != nil || a == nil || len(a.GetAaguids()) != 0 || a.GetRefuseSynced() {
		t.Fatalf("founding authenticators %v %v", a, err)
	}

	n := len(f.log.Since(0))
	pol, err := set(ps, &identityv1.NetworkPolicy_Authenticators{Aaguids: []string{other, mine}})
	if err != nil || !slices.Equal(pol.GetAuthenticators().GetAaguids(), []string{other, mine}) ||
		pol.GetSessionProfile() != identityv1.NetworkPolicy_SESSION_PROFILE_PERSONAL {
		t.Fatalf("set authenticators: %v %v", pol, err)
	}
	if e := f.lastEntry(t); len(f.log.Since(0)) != n+1 || e.Kind != p2p.KindAuthenticators || e.Arg != 0 {
		t.Fatalf("%d entries written, the last %v", len(f.log.Since(0))-n, e.Kind)
	}
	if _, err := set(ps, &identityv1.NetworkPolicy_Authenticators{Aaguids: []string{strings.ToUpper(other), mine}}); err != nil || len(f.log.Since(0)) != n+1 {
		t.Fatalf("the same list wrote an entry: %v", err)
	}
	ev, err := f.client.ListAuditEvents(as, &identityv1.ListAuditEventsRequest{Action: "policy.authenticators"})
	if err != nil || len(ev.GetEvents()) != 1 || ev.GetEvents()[0].GetActorPersonId() != p {
		t.Fatalf("audit %v %v", ev.GetEvents(), err)
	}

	code := func(c context.Context, a *identityv1.NetworkPolicy_Authenticators, want codes.Code) {
		t.Helper()
		if _, err := set(c, a); status.Code(err) != want {
			t.Fatalf("%v: %v, want %v", a, err, want)
		}
	}
	many := make([]string, p2p.MaxAuthenticators+1)
	for i := range many {
		many[i] = uuid.NewString()
	}
	code(as, &identityv1.NetworkPolicy_Authenticators{Aaguids: []string{"not-a-uuid"}}, codes.InvalidArgument)
	code(as, &identityv1.NetworkPolicy_Authenticators{Aaguids: many}, codes.InvalidArgument)
	code(ps, &identityv1.NetworkPolicy_Authenticators{Aaguids: []string{other}}, codes.FailedPrecondition)
	code(ps, &identityv1.NetworkPolicy_Authenticators{Aaguids: []string{mine}, RefuseSynced: true}, codes.FailedPrecondition)
	if len(f.log.Since(0)) != n+1 {
		t.Fatal("a refused policy wrote an entry")
	}
	// A device-key admin has no passkey to lose.
	pol, err = set(as, &identityv1.NetworkPolicy_Authenticators{Aaguids: []string{other}, RefuseSynced: true})
	if err != nil || !pol.GetAuthenticators().GetRefuseSynced() || len(pol.GetAuthenticators().GetAaguids()) != 1 {
		t.Fatalf("device-key admin: %v %v", pol, err)
	}
	if e := f.lastEntry(t); e.Arg != p2p.RefuseSynced {
		t.Fatalf("refuse synced is arg %d", e.Arg)
	}

	// A request without authenticators keeps them.
	resp, err := f.client.SetNetworkPolicy(as, &identityv1.SetNetworkPolicyRequest{Policy: &identityv1.NetworkPolicy{
		SessionProfile: identityv1.NetworkPolicy_SESSION_PROFILE_ENTERPRISE,
	}})
	if err != nil || f.lastEntry(t).Kind != p2p.KindPolicy || len(resp.GetPolicy().GetAuthenticators().GetAaguids()) != 1 {
		t.Fatalf("profile only: %v %v", resp, err)
	}
}
