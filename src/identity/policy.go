package identity

import (
	"bytes"
	"context"
	"crypto/x509"
	"slices"
	"time"

	"github.com/google/uuid"
	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/p2p"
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
	pol, roots := snap.PasskeyPolicy()
	pb.Authenticators = &identityv1.NetworkPolicy_Authenticators{RefuseSynced: pol.RefuseSynced, AttestationRoots: roots}
	for ids := pol.AAGUIDs; len(ids) > 0; ids = ids[16:] {
		pb.Authenticators.Aaguids = append(pb.Authenticators.Aaguids, uuid.UUID(ids[:16]).String())
	}
	return pb
}

// authenticators is the log's entries for in: an authenticators entry when the AAGUIDs or
// refuse_synced change, an attestation entry when the roots do; none when in is nil or
// asks for what the network has. It refuses a policy that would refuse the caller's own
// passkey, so an admin cannot lock themselves out with it. Admit is a conjunction, so the
// caller passes every policy on the way from the old one to the new.
func (s *Service) authenticators(in *identityv1.NetworkPolicy_Authenticators, snap *p2p.Snapshot, cred []byte) ([]p2p.Draft, error) {
	if in == nil {
		return nil, nil
	}
	switch {
	case len(in.GetAaguids()) > p2p.MaxAuthenticators:
		return nil, status.Errorf(codes.InvalidArgument, "at most %d authenticators", p2p.MaxAuthenticators)
	case len(in.GetAttestationRoots()) > p2p.MaxAttestationRoots:
		return nil, status.Errorf(codes.InvalidArgument, "at most %d attestation roots", p2p.MaxAttestationRoots)
	}
	cur, curRoots := snap.PasskeyPolicy()
	next := p2p.PasskeyPolicy{AAGUIDs: make([]byte, 0, 16*len(in.GetAaguids())), RefuseSynced: in.GetRefuseSynced()}
	for _, a := range in.GetAaguids() {
		id, err := uuid.Parse(a)
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "authenticator %q is not a UUID", a)
		}
		next.AAGUIDs = append(next.AAGUIDs, id[:]...)
	}
	roots := make([][]byte, p2p.MaxAttestationRoots)
	for i, r := range in.GetAttestationRoots() {
		if _, err := x509.ParsePKIXPublicKey(r); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "attestation root %d is not a DER public key", i)
		}
		roots[i] = r
		next.Roots = append(next.Roots, p2p.RootTag(r))
	}
	var drafts []p2p.Draft
	if !bytes.Equal(cur.AAGUIDs, next.AAGUIDs) || cur.RefuseSynced != next.RefuseSynced {
		var arg uint64
		if next.RefuseSynced {
			arg = p2p.RefuseSynced
		}
		drafts = append(drafts, p2p.Draft{Kind: p2p.KindAuthenticators, Arg: arg, F: [][]byte{next.AAGUIDs}})
	}
	if !slices.EqualFunc(curRoots, in.GetAttestationRoots(), bytes.Equal) {
		drafts = append(drafts, p2p.Draft{Kind: p2p.KindAttestation, F: roots})
	}
	if len(drafts) == 0 {
		return nil, nil
	}
	for _, pk := range snap.Passkeys() {
		if pk.Key == string(cred) {
			if err := next.Admit(pk); err != nil {
				return nil, status.Error(codes.FailedPrecondition, "the policy would refuse your own passkey: "+err.Error()+"; sign in with a device key or a passkey it admits")
			}
			break
		}
	}
	return drafts, nil
}

// SetNetworkPolicy writes a policy entry: the session profile and the outage policy, each
// kept as it is where the request leaves it unspecified, and the authenticators and
// attestation entries the request changes. A request that sets only the authenticators
// writes no policy entry. Names and the epoch lifetime are not served yet. The gateway lets only an admin
// call it.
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
	drafts, err := s.authenticators(in.GetAuthenticators(), snap, cur.cred)
	if err != nil {
		return nil, err
	}
	only := in.GetAuthenticators() != nil && in.GetSessionProfile() == identityv1.NetworkPolicy_SESSION_PROFILE_UNSPECIFIED &&
		in.GetOutage() == identityv1.OutagePolicy_OUTAGE_POLICY_UNSPECIFIED
	if idle, _ := snap.Idle(profile); !only {
		if _, err := s.write(p2p.Draft{Kind: p2p.KindPolicy, Arg: idle, F: [][]byte{[]byte(profile), {byte(minutes)}}}, cur.cred, ""); err != nil {
			return nil, err
		}
	}
	for _, d := range drafts {
		if _, err := s.write(d, cur.cred, ""); err != nil {
			return nil, err
		}
	}
	return &identityv1.SetNetworkPolicyResponse{Policy: s.policy()}, nil
}
