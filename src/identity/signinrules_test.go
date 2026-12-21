package identity

import (
	"context"
	"crypto"
	"slices"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/identity/provider"
	"github.com/inorbithr/ahto/src/identity/provider/providertest"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

// bareRules is a network with an admin who can sign in, a fake provider, and no rules in its log.
func bareRules(t *testing.T) (*ssoFix, context.Context) {
	t.Helper()
	f := &ssoFix{fixture: newFixtureAt(t, time.Now().Truncate(time.Second)), ps: providertest.New(t), seed: make([]byte, 32)}
	f.writes()
	f.personWith(t, "boss", f.admin, RoleAdmin, "")
	f.svc.SignIn = &SignInConfig{
		Secrets: map[string]forge.Secret{provider.NameGoogle: providertest.ClientSecret, provider.NameGitHub: providertest.ClientSecret},
		Seed:    f.seed, Port: 8088,
		Base: map[string]provider.Config{provider.NameGoogle: f.ps.GoogleConfig(), provider.NameGitHub: f.ps.GitHubConfig()},
	}
	return f, ctx(origin, sessionID(t, f.session(t, f.person(t, "chief", RoleAdmin, ""))))
}

func goodRules() *identityv1.SignInRules {
	return &identityv1.SignInRules{
		Providers: []*identityv1.ProviderConfig{
			{Provider: identityv1.Provider_PROVIDER_GOOGLE, ClientId: providertest.ClientID},
			{Provider: identityv1.Provider_PROVIDER_GITHUB, ClientId: providertest.ClientID},
		},
		AllowedDomains: []string{"corp.example"}, DefaultGrants: []string{"read"},
		OrgRules: []*identityv1.OrgRule{{Org: "corp", Grants: []string{"read"}}},
	}
}

// Rules set whole come back whole; the start is refused before and accepted after; the capability
// follows the rules and the secret; a rules change replaces, never merges.
func TestSignInRulesRoundTrip(t *testing.T) {
	f, c := bareRules(t)
	dev := newDevice(t)
	got, err := f.client.GetSignInRules(c, &identityv1.GetSignInRulesRequest{})
	if err != nil || len(got.GetRules().GetProviders()) != 0 {
		t.Fatalf("unset rules: %v %v", got, err)
	}
	if _, err := f.tryStart(identityv1.Provider_PROVIDER_GOOGLE, dev); protocol.Reason(err) != reasonProviderNotEnabled {
		t.Fatalf("before the rules: %v", err)
	}
	if caps := f.svc.SignInCapabilities(); len(caps) != 0 {
		t.Fatalf("capabilities before the rules: %v", caps)
	}
	set, err := f.client.SetSignInRules(c, &identityv1.SetSignInRulesRequest{Rules: goodRules()})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.GetProviders()) != 2 || !set.GetProviders()[0].GetSecretPresent() {
		t.Fatalf("providers = %v", set.GetProviders())
	}
	got, err = f.client.GetSignInRules(c, &identityv1.GetSignInRulesRequest{})
	if err != nil || got.GetRules().GetAllowedDomains()[0] != "corp.example" || len(got.GetRules().GetProviders()) != 2 {
		t.Fatalf("get after set: %v %v", got, err)
	}
	if _, err := f.tryStart(identityv1.Provider_PROVIDER_GOOGLE, dev); err != nil {
		t.Fatalf("after the rules: %v", err)
	}
	want := []string{"identity.sign_in.google", "identity.sign_in.github"}
	if caps := f.svc.SignInCapabilities(); !slices.Equal(caps, want) {
		t.Fatalf("capabilities = %v", caps)
	}
	// The whole set replaces: GitHub goes, and so does its capability.
	r := goodRules()
	r.Providers = r.Providers[:1]
	if _, err := f.client.SetSignInRules(c, &identityv1.SetSignInRulesRequest{Rules: r}); err != nil {
		t.Fatal(err)
	}
	if caps := f.svc.SignInCapabilities(); !slices.Equal(caps, want[:1]) {
		t.Fatalf("capabilities after a replace = %v", caps)
	}
	// A provider whose secret this node lacks is not offered, whatever the rules say.
	delete(f.svc.SignIn.Secrets, provider.NameGoogle)
	if caps := f.svc.SignInCapabilities(); len(caps) != 0 {
		t.Fatalf("capabilities without the secret = %v", caps)
	}
	f.svc.SignIn = nil
	if caps := f.svc.SignInCapabilities(); len(caps) != 0 {
		t.Fatalf("capabilities with the sign-in off = %v", caps)
	}
}

// Only an admin may call the four; a rule that grants a gated role, an unknown grant or a
// provider no one can use is refused, and nothing reaches the log.
func TestSignInRulesRefusals(t *testing.T) {
	f, c := bareRules(t)
	g, _ := f.gateway(t)
	member := caller(t, f.session(t, f.person(t, "m1", RoleMember, "")))
	for _, name := range []string{"GetSignInRules", "SetSignInRules", "ListSignInRequests", "DecideSignInRequest"} {
		rpc, ok := g.Lookup("identity." + name)
		if !ok {
			t.Fatalf("no rpc %s", name)
		}
		_, err := f.svc.Authorize(member, rpc, nil)
		if name == "GetSignInRules" { // a read: any member reads the rules
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if status.Code(err) != codes.PermissionDenied {
			t.Errorf("%s as a member: %v", name, err)
		}
	}
	before := f.log.Len()
	for name, mut := range map[string]func(*identityv1.SignInRules){
		"admin default":  func(r *identityv1.SignInRules) { r.DefaultGrants = []string{"network.admin"} },
		"admin org rule": func(r *identityv1.SignInRules) { r.OrgRules[0].Grants = []string{"network.admin"} },
		"unknown grant":  func(r *identityv1.SignInRules) { r.DefaultGrants = []string{"nope"} },
		"no client id":   func(r *identityv1.SignInRules) { r.Providers[0].ClientId = "" },
		"unknown prov":   func(r *identityv1.SignInRules) { r.Providers[0].Provider = identityv1.Provider_PROVIDER_UNSPECIFIED },
		"check too fast": func(r *identityv1.SignInRules) { r.CheckEvery = durationpb.New(time.Second) },
	} {
		r := goodRules()
		mut(r)
		if _, err := f.client.SetSignInRules(c, &identityv1.SetSignInRulesRequest{Rules: r}); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	if f.log.Len() != before {
		t.Fatalf("a refused rule wrote %d entries", f.log.Len()-before)
	}
	if f.log.Snapshot().SignInRules() != nil {
		t.Fatal("rules in force after refusals")
	}
	if _, err := f.client.SetSignInRules(ctx(origin, ""), &identityv1.SetSignInRulesRequest{Rules: goodRules()}); status.Code(err) == codes.OK {
		t.Fatal("no session wrote the rules")
	}
}

// The admit-by-hand path through the four calls: a waiting request is listed, an approval lets the
// watch finish with a binding, a denial refuses it, and either leaves the list empty.
func TestSignInRequestsDecide(t *testing.T) {
	f, c := bareRules(t)
	r := goodRules()
	r.AdmitByHand = true
	if _, err := f.client.SetSignInRules(c, &identityv1.SetSignInRulesRequest{Rules: r}); err != nil {
		t.Fatal(err)
	}
	for _, approve := range []bool{true, false} {
		f.ps.Update(func(s *providertest.State) { s.Sub += "x" })
		dev := newDevice(t)
		s := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, dev)
		b := f.browser()
		b.get(f.via(t, b, s))
		ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL)
		list, err := f.client.ListSignInRequests(c, &identityv1.ListSignInRequestsRequest{})
		if err != nil || list.GetTotalSize() != 1 || list.GetRequests()[0].GetId() != ev.GetRequestId() {
			t.Fatalf("list = %v %v", list, err)
		}
		if got := list.GetRequests()[0]; got.GetAccountLabel() == "" || got.GetProvider() != identityv1.Provider_PROVIDER_GOOGLE || !slices.Contains(got.GetGrants(), "read") {
			t.Fatalf("request = %v", got)
		}
		if _, err := f.client.DecideSignInRequest(c, &identityv1.DecideSignInRequestRequest{Id: ev.GetRequestId(), Approve: approve}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.client.DecideSignInRequest(c, &identityv1.DecideSignInRequestRequest{Id: ev.GetRequestId(), Approve: approve}); status.Code(err) != codes.NotFound {
			t.Fatalf("a request decides once: %v", err)
		}
		if list, _ = f.client.ListSignInRequests(c, &identityv1.ListSignInRequestsRequest{}); list.GetTotalSize() != 0 {
			t.Fatalf("decided request still listed: %v", list)
		}
		if !approve {
			f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED)
			continue
		}
		bound := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
		if resp, _, err := f.bind(bound.GetBindingToken(), dev); err != nil || resp.GetPerson().GetId() == "" {
			t.Fatalf("bind after approval: %v", err)
		}
	}
	if _, err := f.client.DecideSignInRequest(c, &identityv1.DecideSignInRequestRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty id: %v", err)
	}
}

// With a holder set standing the rules need k approvals; the call says so, and writes nothing.
func TestSetSignInRulesNeedsApproval(t *testing.T) {
	f, c := bareRules(t)
	f.svc.Writer = refusing{f.svc.Writer, p2p.ErrNeedsApproval}
	_, err := f.client.SetSignInRules(c, &identityv1.SetSignInRulesRequest{Rules: goodRules()})
	if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonNeedsApproval {
		t.Fatalf("err = %v", err)
	}
}

// refusing answers a KindSsoRules entry with err, as the log does when no quorum approved it.
type refusing struct {
	Writer
	err error
}

func (r refusing) Add(k crypto.Signer, d p2p.Draft, w time.Duration) ([]byte, error) {
	if d.Kind == p2p.KindSsoRules {
		return nil, r.err
	}
	return r.Writer.Add(k, d, w)
}

// signInRules and the provider check run once per provider start, so this is their whole cost.
func BenchmarkSignInRules(b *testing.B) {
	f := newSSOFix(b, nil)
	b.ReportAllocs()
	for b.Loop() {
		r := f.svc.signInRules()
		if _, _, ok := f.svc.providerOf(r, provider.NameGoogle, false); !ok {
			b.Fatal("provider off")
		}
	}
}
