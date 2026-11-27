package identity

import (
	"context"
	"time"

	"github.com/0x19/ahto/src/p2p"
	identityv1 "github.com/0x19/ahto/src/pb/ahto/identity/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// defaultOutage is the outage serve_last_verified takes when the request names none.
const defaultOutage = 15

// GetNetworkPolicy is the network's policy as the log sets it: the session profile with
// the limits it gives, and the outage policy.
func (s *Service) GetNetworkPolicy(ctx context.Context, _ *identityv1.GetNetworkPolicyRequest) (*identityv1.GetNetworkPolicyResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	return &identityv1.GetNetworkPolicyResponse{Policy: s.policy()}, nil
}

// policy is the log's policy as the API shows it.
func (s *Service) policy() *identityv1.NetworkPolicy {
	snap := s.log.Snapshot()
	idle, life := s.limits()
	pb := &identityv1.NetworkPolicy{
		SessionProfile: identityv1.NetworkPolicy_SESSION_PROFILE_PERSONAL,
		IdleTimeout:    durationpb.New(idle),
		Outage:         identityv1.OutagePolicy_OUTAGE_POLICY_FAIL_CLOSED,
	}
	if snap.Profile() == enterprise {
		pb.SessionProfile = identityv1.NetworkPolicy_SESSION_PROFILE_ENTERPRISE
	}
	if life > 0 {
		pb.AbsoluteTimeout = durationpb.New(life)
	}
	if m := snap.Outage() / time.Minute; m > 0 {
		pb.Outage, pb.OutageMinutes = identityv1.OutagePolicy_OUTAGE_POLICY_SERVE_LAST_VERIFIED, int32(m)
	}
	return pb
}

// SetNetworkPolicy writes a policy entry: the session profile and the outage policy, each
// kept as it is where the request leaves it unspecified. Names and the epoch lifetime are
// not served yet. The gateway lets only an admin call it.
func (s *Service) SetNetworkPolicy(ctx context.Context, req *identityv1.SetNetworkPolicyRequest) (*identityv1.SetNetworkPolicyResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	in, snap := req.GetPolicy(), s.log.Snapshot()
	if in.GetNames() != identityv1.NetworkPolicy_NAMES_UNSPECIFIED || in.GetEpochLifetime().AsDuration() != 0 {
		return nil, status.Error(codes.Unimplemented, "names and the epoch lifetime are not served yet")
	}
	profile := snap.Profile()
	switch in.GetSessionProfile() {
	case identityv1.NetworkPolicy_SESSION_PROFILE_PERSONAL:
		profile = p2p.ProfilePersonal
	case identityv1.NetworkPolicy_SESSION_PROFILE_ENTERPRISE:
		profile = p2p.ProfileEnterprise
	case identityv1.NetworkPolicy_SESSION_PROFILE_UNSPECIFIED:
		if profile == "" {
			profile = p2p.ProfilePersonal
		}
	}
	minutes := int32(snap.Outage() / time.Minute)
	switch in.GetOutage() {
	case identityv1.OutagePolicy_OUTAGE_POLICY_FAIL_CLOSED:
		minutes = 0
	case identityv1.OutagePolicy_OUTAGE_POLICY_SERVE_LAST_VERIFIED:
		minutes = in.GetOutageMinutes()
		if minutes == 0 {
			minutes = defaultOutage
		}
	}
	if in.GetOutageMinutes() != 0 && in.GetOutage() != identityv1.OutagePolicy_OUTAGE_POLICY_SERVE_LAST_VERIFIED {
		return nil, status.Error(codes.InvalidArgument, "outage_minutes goes with OUTAGE_POLICY_SERVE_LAST_VERIFIED")
	}
	if err := p2p.CheckPolicy(profile, time.Duration(minutes)*time.Minute); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	idle, _ := snap.Idle(profile)
	if _, err := s.write(p2p.Draft{Kind: p2p.KindPolicy, Arg: idle, F: [][]byte{[]byte(profile), {byte(minutes)}}}, cur.cred, ""); err != nil {
		return nil, err
	}
	return &identityv1.SetNetworkPolicyResponse{Policy: s.policy()}, nil
}
