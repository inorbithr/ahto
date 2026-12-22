package identity

import (
	"context"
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
	// One clock, the real one, for the log (which stamps entries with it) and the service: a frozen
	// service clock fell a second behind the log's own stamps and the log refused the write.
	f.svc.setNow(time.Now)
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

// With a holder set standing the rules need k approvals: the call says so before it writes
// anything, the reader fence included, so a refused call leaves the log as it was. The network
// here is fenced at the co-sign reader only, so the sign-in fence is still to be written.
func TestSetSignInRulesNeedsApproval(t *testing.T) {
	f, c := bareRules(t)
	var hashes []byte
	for _, id := range []string{"h1", "h2", "h3", "h4"} {
		k, _ := p2p.KeyV2(f.person(t, id, RoleMember, ""))
		h := p2p.HolderHash(k)
		hashes = append(hashes, h[:]...)
	}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.CosignReader})
	if _, err := f.log.Add(f.ca, p2p.Draft{Kind: p2p.KindHolders, Arg: 3, F: [][]byte{hashes}}); err != nil {
		t.Fatal(err)
	}
	n := f.log.Len()
	for range 2 {
		_, err := f.client.SetSignInRules(c, &identityv1.SetSignInRulesRequest{Rules: goodRules()})
		if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonNeedsApproval {
			t.Fatalf("err = %v", err)
		}
	}
	if f.log.Len() != n || f.log.Snapshot().Rotation().MinReader != p2p.CosignReader {
		t.Fatalf("a refused call wrote %d entries, fence %d", f.log.Len()-n, f.log.Snapshot().Rotation().MinReader)
	}
}

// The fence turns on the log time rule, which the log refuses while its last entry is stamped
// past the clock: the call says so and writes nothing, and goes through once the clock has passed it.
func TestSetSignInRulesFutureLastEntry(t *testing.T) {
	f, c := bareRules(t)
	ahead := time.Now().Add(time.Hour)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindPerson, Time: uint64(ahead.Unix()), F: [][]byte{[]byte("late"), []byte("late")}}) //nolint:gosec // a test time
	n := f.log.Len()
	_, err := f.client.SetSignInRules(c, &identityv1.SetSignInRulesRequest{Rules: goodRules()})
	if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonClockBehindLog || f.log.Len() != n {
		t.Fatalf("err = %v, entries written %d", err, f.log.Len()-n)
	}
	later := func() time.Time { return ahead.Add(time.Minute) }
	t.Cleanup(p2p.SetClockForTest(later))
	f.svc.setNow(later)
	if _, err := f.client.SetSignInRules(c, &identityv1.SetSignInRulesRequest{Rules: goodRules()}); err != nil {
		t.Fatalf("after the clock passed the entry: %v", err)
	}
	if f.log.Snapshot().Rotation().MinReader != p2p.SsoReader || f.log.Snapshot().SignInRules() == nil {
		t.Fatal("fence or rules missing")
	}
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
