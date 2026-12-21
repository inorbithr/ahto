package identity

import (
	"context"
	"errors"
	"sort"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity/provider"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ReasonClockBehindLog is the reason of a rules change that waits for this node's clock to pass the log's last entry.
const ReasonClockBehindLog = "clock_behind_log"

// ReasonNeedsApproval is the ErrorInfo reason of a rules change that a holder set has not approved.
const ReasonNeedsApproval = "needs_approval"

// signInCapabilities are the GetInfo capabilities of the provider sign-in, by provider name.
var signInCapabilities = map[string]string{provider.NameGoogle: "identity.sign_in.google", provider.NameGitHub: "identity.sign_in.github"}

// SignInCapabilities names the providers that can sign people in right now: the rules turn the
// provider on and this node holds its client secret. It reads the log's snapshot on every call,
// so a rules change shows at once, and is empty while the rules are unset or the sign-in is not
// wired.
func (s *Service) SignInCapabilities() []string {
	if s.SignIn == nil {
		return nil
	}
	r := s.signInRules()
	var out []string
	for _, name := range []string{provider.NameGoogle, provider.NameGitHub} {
		if _, ok := s.enabled(r, name, false); ok {
			out = append(out, signInCapabilities[name])
		}
	}
	return out
}

func providerPB(name string) identityv1.Provider {
	switch name {
	case provider.NameGoogle:
		return identityv1.Provider_PROVIDER_GOOGLE
	case provider.NameGitHub:
		return identityv1.Provider_PROVIDER_GITHUB
	}
	return identityv1.Provider_PROVIDER_UNSPECIFIED
}

// providerStatus is one entry per provider the rules name: whether this node can use it.
func (s *Service) providerStatus(r *identityv1.SignInRules) []*identityv1.ProviderStatus {
	var out []*identityv1.ProviderStatus
	for _, c := range r.GetProviders() {
		name := providerName(c.GetProvider())
		out = append(out, &identityv1.ProviderStatus{
			Provider: c.GetProvider(), ClientId: c.GetClientId(),
			SecretPresent: s.SignIn != nil && s.SignIn.Secrets[name] != "",
		})
	}
	return out
}

// GetSignInRules answers the rules in force (empty when none were set) and the state of their
// providers on this node.
func (s *Service) GetSignInRules(ctx context.Context, _ *identityv1.GetSignInRulesRequest) (*identityv1.GetSignInRulesResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	r := s.signInRules()
	if r == nil {
		r = &identityv1.SignInRules{}
	}
	return &identityv1.GetSignInRulesResponse{Rules: r, Providers: s.providerStatus(r)}, nil
}

// SetSignInRules replaces the whole rule set with one signed KindSsoRules entry (class D, RFC
// 0059): the log refuses a gated grant again in apply, and while a holder set stands it takes
// the rules only once k holders approved this exact message. The first write fences older
// readers with KindMinReader first, as every format change does. The gateway lets only an
// admin call it.
func (s *Service) SetSignInRules(ctx context.Context, req *identityv1.SetSignInRulesRequest) (*identityv1.SetSignInRulesResponse, error) {
	cur, err := s.signedIn(ctx)
	if err != nil {
		return nil, err
	}
	r := req.GetRules()
	if r == nil {
		r = &identityv1.SignInRules{}
	}
	return s.putSignInRules(cur.cred, r)
}

// putSignInRules is the one writer of the sign-in rules: SetSignInRules writes the caller's, and
// FoundSignIn the founding network's, through the same checks, approval, fence and entry.
func (s *Service) putSignInRules(actor []byte, r *identityv1.SignInRules) (*identityv1.SetSignInRulesResponse, error) {
	snap := s.log.Snapshot()
	if err := checkProviders(r); err != nil {
		return nil, err
	}
	if err := p2p.CheckSignInRules(r, len(snap.Cosign().Holders) > 0); err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(r)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "the rules do not encode")
	}
	if len(b) > 4096 {
		return nil, status.Error(codes.InvalidArgument, "the rules are at most 4096 bytes")
	}
	// Nothing is written until the whole change would be taken: a holder set that has not approved
	// these rules refuses the call before the fence, so a refused call leaves the log as it was.
	if !s.log.SignInRulesApproved(b, s.now()) {
		return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonNeedsApproval, "changing the sign-in rules needs approvals from k holders", nil)
	}
	if snap.Rotation().MinReader < p2p.SsoReader {
		// The fence turns on the log time rule (reader 8): the log refuses it while its last entry
		// is stamped past this node's clock, and then every writer would wait (logv2.go, timeReader).
		// Say so here, with the way on, instead of a bare refusal.
		if p2p.TimeAhead(uint64(max(s.log.LastTime().Unix(), 0))) {
			return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonClockBehindLog, "the log's last entry is stamped ahead of this node's clock; try again once the clock has passed it", nil)
		}
		if _, err := s.write(p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.SsoReader}, actor, "needed by the sign-in rules"); err != nil {
			return nil, err
		}
	}
	if _, err := s.write(p2p.Draft{Kind: p2p.KindSsoRules, Arg: 1, F: [][]byte{b}}, actor, ""); err != nil {
		if errors.Is(err, errNeedsApproval) {
			return nil, protocol.ReasonStatus(codes.FailedPrecondition, ReasonNeedsApproval, "changing the sign-in rules needs approvals from k holders", nil)
		}
		return nil, err
	}
	return &identityv1.SetSignInRulesResponse{Rules: r, Providers: s.providerStatus(r)}, nil
}

// foundingRetry is how long FoundSignIn waits before it looks again at a log that is not ready.
var foundingRetry = 2 * time.Second

// FoundSignIn writes the first sign-in rules of a network founded on this node, once: SignIn.Founding
// providers on, every newcomer admitted by hand, and the first account on this machine the
// founder's (founder_signs_in_first). It writes through putSignInRules, the writer SetSignInRules
// uses, signed by the node's own key. It waits for the log's genesis and for this node to lead the
// authority group, and returns when the rules are written, when any rules were written before
// (the fence of the first write marks that, so rules an admin set or cleared are never written
// over), when an account is linked already, or when ctx ends.
func (s *Service) FoundSignIn(ctx context.Context) {
	if !s.on() || s.SignIn == nil || len(s.SignIn.Founding) == 0 {
		return
	}
	for {
		if s.foundSignIn() {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(foundingRetry):
		}
	}
}

// foundSignIn is one try of FoundSignIn: true when it is finished.
func (s *Service) foundSignIn() bool {
	snap := s.log.Snapshot()
	if snap.Rotation().MinReader >= p2p.SsoReader || snap.HasLinks() {
		return true // rules were written before, or someone signed in: not a fresh network
	}
	if s.log.Fingerprint() == "" {
		return false // no genesis yet
	}
	if _, _, err := s.founder(); err != nil {
		return false // this node's key is not a person: it did not found this network
	}
	cred, err := p2p.KeyV2(s.Key)
	if err != nil {
		return false
	}
	_, err = s.putSignInRules(cred, &identityv1.SignInRules{
		Providers: s.SignIn.Founding, AdmitByHand: true, FounderSignsInFirst: true,
	})
	return err == nil
}

// checkProviders refuses a provider that no sign-in can use: unknown, twice, or with no client id.
func checkProviders(r *identityv1.SignInRules) error {
	seen := map[identityv1.Provider]bool{}
	for _, c := range r.GetProviders() {
		switch {
		case providerName(c.GetProvider()) == "":
			return status.Error(codes.InvalidArgument, "a provider is google or github")
		case seen[c.GetProvider()]:
			return status.Error(codes.InvalidArgument, "a provider is named once")
		case c.GetClientId() == "":
			return status.Error(codes.InvalidArgument, "a provider needs its public client id")
		}
		seen[c.GetProvider()] = true
	}
	for _, o := range r.GetOrgRules() {
		if o.GetOrg() == "" {
			return status.Error(codes.InvalidArgument, "an organisation rule names the organisation")
		}
	}
	return nil
}

// ListSignInRequests lists the newcomers waiting for an admin, oldest first. The gateway lets
// only an admin call it.
func (s *Service) ListSignInRequests(ctx context.Context, req *identityv1.ListSignInRequestsRequest) (*identityv1.ListSignInRequestsResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	size, from, err := paging.Args(req, 50, 200)
	if err != nil {
		return nil, err
	}
	now := s.now()
	g := &s.sso
	g.mu.Lock()
	all := make([]*signInRequest, 0, len(g.requests))
	for _, r := range g.requests {
		if !now.After(r.expires) {
			all = append(all, r)
		}
	}
	g.mu.Unlock()
	sort.Slice(all, func(i, j int) bool {
		if all[i].created.Equal(all[j].created) {
			return all[i].id < all[j].id
		}
		return all[i].created.Before(all[j].created)
	})
	resp := &identityv1.ListSignInRequestsResponse{TotalSize: int64(len(all)), NextPageToken: paging.Next(req, from, size, len(all))}
	for _, r := range paging.Slice(all, from, size) {
		resp.Requests = append(resp.Requests, &identityv1.SignInRequest{
			Id: r.id, Provider: providerPB(r.provider), AccountLabel: r.accountLbl, DeviceLabel: r.deviceLabel,
			Grants: grantNames(r.roles), CreatedAt: timestamppb.New(r.created), ExpiresAt: timestamppb.New(r.expires),
		})
	}
	return resp, nil
}

// DecideSignInRequest approves or denies one waiting newcomer; the waiting WatchSignIn hears
// the answer. The gateway lets only an admin call it.
func (s *Service) DecideSignInRequest(ctx context.Context, req *identityv1.DecideSignInRequestRequest) (*identityv1.DecideSignInRequestResponse, error) {
	if _, err := s.signedIn(ctx); err != nil {
		return nil, err
	}
	if req.GetId() == "" {
		return nil, status.Error(codes.InvalidArgument, "a request id is needed")
	}
	if err := s.decideRequest(req.GetId(), req.GetApprove()); err != nil {
		return nil, err
	}
	return &identityv1.DecideSignInRequestResponse{}, nil
}
