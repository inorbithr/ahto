package identity

import (
	"testing"
	"time"

	"github.com/0x19/ahto/src/p2p"
	identityv1 "github.com/0x19/ahto/src/pb/ahto/identity/v1"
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
