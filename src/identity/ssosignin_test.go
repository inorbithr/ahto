package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/identity/provider"
	"github.com/inorbithr/ahto/src/identity/provider/providertest"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// ssoFixture is a network with the sign-in rules in its log, a fake Google and GitHub, and the
// browser's two routes.
type ssoFix struct {
	*fixture
	ps   *providertest.Server
	seed []byte
}

func newSSOFix(t *testing.T, mut func(*identityv1.SignInRules)) *ssoFix {
	t.Helper()
	t.Cleanup(p2p.AllowReaderForTest()) // no service writes reader 10 yet: the rules writer is the next step
	f := &ssoFix{fixture: newFixtureAt(t, time.Now().Truncate(time.Second)), ps: providertest.New(t), seed: make([]byte, 32)}
	_, _ = rand.Read(f.seed)
	f.writes()
	f.personWith(t, "boss", f.admin, RoleAdmin, "") // the node key is the owner, as on a real node
	r := &identityv1.SignInRules{
		Providers: []*identityv1.ProviderConfig{
			{Provider: identityv1.Provider_PROVIDER_GOOGLE, ClientId: providertest.ClientID, MobileClientId: providertest.ClientID, MobileRedirectUri: "https://app.example/ahto/signin"},
			{Provider: identityv1.Provider_PROVIDER_GITHUB, ClientId: providertest.ClientID},
		},
		AllowedDomains: []string{"corp.example"},
		OrgRules:       []*identityv1.OrgRule{{Org: "corp", Grants: []string{"read"}}},
		DefaultGrants:  []string{"read"},
	}
	if mut != nil {
		mut(r)
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.SsoReader})
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindSsoRules, Arg: 1, F: [][]byte{b}})
	f.clock = f.log.LastTime().Add(time.Second) // the service's entries follow the log's own
	f.svc.SignIn = &SignInConfig{
		Secrets: map[string]forge.Secret{provider.NameGoogle: providertest.ClientSecret, provider.NameGitHub: providertest.ClientSecret},
		Seed:    f.seed, Port: 8088,
		Base: map[string]provider.Config{provider.NameGoogle: f.ps.GoogleConfig(), provider.NameGitHub: f.ps.GitHubConfig()},
	}
	return f
}

// browser plays the browser against the gateway's two routes, keeping its cookie.
type browser struct {
	f      *ssoFix
	h      http.Handler
	cookie *http.Cookie
	remote bool
}

func (f *ssoFix) browser() *browser {
	return &browser{f: f, h: http.StripPrefix("/signin", f.svc.signInHandler())}
}

func (b *browser) get(target string) *httptest.ResponseRecorder {
	u, _ := url.Parse(target)
	r := httptest.NewRequestWithContext(protocol.WithCaller(context.Background(), &protocol.Caller{SocketLocal: !b.remote}), http.MethodGet, u.RequestURI(), nil)
	if b.cookie != nil {
		r.AddCookie(b.cookie)
	}
	w := httptest.NewRecorder()
	b.h.ServeHTTP(w, r)
	for _, c := range w.Result().Cookies() {
		if c.Name == cookieName {
			b.cookie = c
		}
	}
	return w
}

// signInStart is a started sign-in: the response, the device key and the provider's address.
type signInStart struct {
	resp *identityv1.StartProviderSignInResponse
	dev  crypto.Signer
	key  []byte
}

func (f *ssoFix) start(t *testing.T, name identityv1.Provider, dev crypto.Signer) signInStart {
	t.Helper()
	s, err := f.tryStart(name, dev)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (f *ssoFix) tryStart(name identityv1.Provider, dev crypto.Signer) (signInStart, error) {
	key, _ := p2p.KeyV2(dev)
	h := sha256.Sum256(key)
	resp, err := f.client.StartProviderSignIn(ctx(origin, ""), &identityv1.StartProviderSignInRequest{Provider: name, DeviceKeyHash: h[:], DeviceLabel: "Ana's Mac"})
	return signInStart{resp: resp, dev: dev, key: key}, err
}

// via runs the browser's steps up to the callback: begin (cookie), provider (code), and returns
// the callback's target.
func (f *ssoFix) via(t *testing.T, b *browser, s signInStart) string {
	t.Helper()
	w := b.get(s.resp.GetBeginUrl())
	if w.Code != http.StatusFound {
		t.Fatalf("begin answered %d", w.Code)
	}
	auth := w.Header().Get("Location")
	code, err := f.ps.Authorize(auth)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(auth)
	q := u.Query()
	return "/signin/callback?code=" + url.QueryEscape(code) + "&state=" + url.QueryEscape(q.Get("state"))
}

// watch reads events until one of state want arrives (or the stream ends).
func (f *ssoFix) watch(t *testing.T, id string, want identityv1.WatchSignInResponse_State) *identityv1.WatchSignInResponse {
	t.Helper()
	c, cancel := context.WithTimeout(ctx(origin, ""), 10*time.Second)
	defer cancel()
	st, err := f.client.WatchSignIn(c, &identityv1.WatchSignInRequest{SignInId: id})
	if err != nil {
		t.Fatal(err)
	}
	var last *identityv1.WatchSignInResponse
	for {
		ev, err := st.Recv()
		if err != nil {
			t.Fatalf("watch ended at %v (%v), wanted %v", last.GetState(), err, want)
		}
		last = ev
		if ev.GetState() == want {
			return ev
		}
	}
}

// bind answers BindDeviceKey for token with dev over a fresh challenge.
func (f *ssoFix) bind(token string, dev crypto.Signer) (*identityv1.BindDeviceKeyResponse, string, error) {
	c := ctx(origin, "")
	ch, err := f.client.CreateSignInChallenge(c, &identityv1.CreateSignInChallengeRequest{})
	if err != nil {
		return nil, "", err
	}
	key, _ := p2p.KeyV2(dev)
	digest := sha256.Sum256(PossessionText(ch.GetNetworkFingerprint(), ch.GetNonce(), key))
	sig, err := dev.Sign(rand.Reader, digest[:], crypto.Hash(0))
	if err != nil {
		return nil, "", err
	}
	var hdr metadata.MD
	resp, err := f.client.BindDeviceKey(c, &identityv1.BindDeviceKeyRequest{
		BindingToken: token, Nonce: ch.GetNonce(), DisplayName: "Ana",
		Credential: &identityv1.NewCredential{Key: &identityv1.NewCredential_DeviceKey{DeviceKey: &identityv1.DeviceKey{
			KeyType: identityv1.KeyType(key[0]), PublicKey: key[1:], Signature: sig,
		}}},
	}, grpc.Header(&hdr))
	return resp, setSession(hdr), err
}

// signedIn walks the whole flow for dev at the provider and returns the bind answer.
func (f *ssoFix) signedIn(t *testing.T, name identityv1.Provider, dev crypto.Signer) *identityv1.BindDeviceKeyResponse {
	t.Helper()
	s := f.start(t, name, dev)
	b := f.browser()
	if w := b.get(f.via(t, b, s)); w.Code != http.StatusOK {
		t.Fatalf("callback answered %d: %s", w.Code, w.Body)
	}
	ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
	resp, secret, err := f.bind(ev.GetBindingToken(), dev)
	if err != nil {
		t.Fatal(err)
	}
	if secret == "" {
		t.Fatal("the bind set no session")
	}
	return resp
}

// A person signs in with Google: the provider proves them, the device key is bound with an
// invite, a join and a link, the session works, and the same key signs in later as that person.
// A second device of the same account binds to the same person; the same key again is a refresh.
func TestProviderSignInGoogle(t *testing.T) {
	f := newSSOFix(t, nil)
	dev := newDevice(t)
	resp := f.signedIn(t, identityv1.Provider_PROVIDER_GOOGLE, dev)
	person := resp.GetPerson().GetId()
	if !resp.GetAdded() || person == "" || resp.GetSession() == nil {
		t.Fatalf("bind = %v", resp)
	}
	snap := f.log.Snapshot()
	if l, ok := snap.Link(person, "google"); !ok || l.At != uint64(f.clock.Unix()) {
		t.Fatalf("link = %v %v", l, ok)
	}
	if g, ok := snap.Credential(mustKey(t, dev)); !ok || g.Person != person || g.Roles&RoleMember == 0 || g.Roles&RoleAdmin != 0 {
		t.Fatalf("credential = %v %v", g, ok)
	}
	if _, _, err := f.signIn(ctx(origin, ""), dev, origin); err != nil {
		t.Fatalf("the bound key does not sign in: %v", err)
	}
	// The log carries the keyed hash, never the provider's subject or the email.
	for _, fl := range f.fields(t) {
		if strings.Contains(fl, "ana@corp.example") || strings.Contains(fl, "112233445566778899") {
			t.Fatalf("an entry carries the provider's subject or email: %q", fl)
		}
	}

	// A new device of the same account joins the same person.
	f.clock = f.clock.Add(time.Minute)
	dev2 := newDevice(t)
	r2 := f.signedIn(t, identityv1.Provider_PROVIDER_GOOGLE, dev2)
	if r2.GetPerson().GetId() != person || !r2.GetAdded() {
		t.Fatalf("second device: person %q added %v, want %q", r2.GetPerson().GetId(), r2.GetAdded(), person)
	}
	if l, _ := f.log.Snapshot().Link(person, "google"); l.At != uint64(f.clock.Unix()) {
		t.Fatalf("the link was not refreshed: %d", l.At)
	}
	// The same key again is a refresh: nothing added, the link time moves.
	f.clock = f.clock.Add(time.Minute)
	if r3 := f.signedIn(t, identityv1.Provider_PROVIDER_GOOGLE, dev2); r3.GetAdded() || r3.GetPerson().GetId() != person {
		t.Fatalf("a bound key again: added %v person %q", r3.GetAdded(), r3.GetPerson().GetId())
	}
}

// fields is every field of every entry of the log, as text.
func (f *ssoFix) fields(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, raw := range f.log.Since(0) {
		e, err := p2p.ParseV2(raw)
		if err != nil {
			t.Fatal(err)
		}
		for _, fl := range e.F {
			out = append(out, string(fl))
		}
	}
	return out
}

// GitHub signs people in by organisation membership, and an account outside it is refused.
func TestProviderSignInGitHubOrg(t *testing.T) {
	f := newSSOFix(t, nil)
	if resp := f.signedIn(t, identityv1.Provider_PROVIDER_GITHUB, newDevice(t)); resp.GetPerson().GetId() == "" {
		t.Fatal("no person")
	}
	f.ps.Update(func(s *providertest.State) { s.UserID, s.Orgs = 777, map[string]string{} })
	s := f.start(t, identityv1.Provider_PROVIDER_GITHUB, newDevice(t))
	b := f.browser()
	b.get(f.via(t, b, s)) // the callback
	if ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != reasonOrgRequired {
		t.Fatalf("reason = %q", ev.GetReason())
	}
}

// The rules refuse what they do not name, and the reason is one word, never another person.
func TestProviderSignInRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*providertest.State)
		want string
	}{
		"another domain":   {func(s *providertest.State) { s.HD = "other.example" }, reasonDomainNotAllowed},
		"no hosted domain": {func(s *providertest.State) { s.HD = "" }, reasonDomainNotAllowed},
		"unverified email": {func(s *providertest.State) { s.EmailVerified = false }, reasonEmailUnverified},
		"wrong nonce":      {func(s *providertest.State) { n := "not-ours"; s.Nonce = &n }, reasonCodeRefused},
		"forged token":     {func(s *providertest.State) { s.ForgedSignature = true }, reasonCodeRefused},
	} {
		t.Run(name, func(t *testing.T) {
			f := newSSOFix(t, nil)
			f.ps.Update(tc.set)
			s := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, newDevice(t))
			b := f.browser()
			b.get(f.via(t, b, s))
			if ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != tc.want {
				t.Fatalf("reason = %q, want %q", ev.GetReason(), tc.want)
			}
			if len(f.log.Snapshot().SignInRules()) == 0 || f.log.Snapshot().HasLinks() {
				t.Fatal("a refused sign-in left a link")
			}
		})
	}
}

// Nothing is on until the rules turn a provider on and its secret exists.
func TestProviderNotEnabled(t *testing.T) {
	f := newSSOFix(t, nil)
	dev := newDevice(t)
	f.svc.SignIn.Secrets = nil
	if _, err := f.tryStart(identityv1.Provider_PROVIDER_GOOGLE, dev); protocol.Reason(err) != reasonProviderNotEnabled {
		t.Fatalf("no secret: %v", err)
	}
	f.svc.SignIn = nil
	if _, err := f.tryStart(identityv1.Provider_PROVIDER_GOOGLE, dev); protocol.Reason(err) != reasonProviderNotEnabled {
		t.Fatalf("sign-in off: %v", err)
	}
	g := newFixture(t) // a network with no rules at all
	g.svc.SignIn = &SignInConfig{Secrets: map[string]forge.Secret{provider.NameGoogle: "x"}, Seed: f.seed, Port: 8088}
	key, _ := p2p.KeyV2(dev)
	h := sha256.Sum256(key)
	_, err := g.client.StartProviderSignIn(ctx(origin, ""), &identityv1.StartProviderSignInRequest{Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:]})
	if protocol.Reason(err) != reasonProviderNotEnabled {
		t.Fatalf("no rules: %v", err)
	}
}

// A person the log removed is not admitted again by signing in with the same account, and one
// it suspended is told so.
func TestProviderSignInRemovedPerson(t *testing.T) {
	f := newSSOFix(t, nil)
	person := f.signedIn(t, identityv1.Provider_PROVIDER_GOOGLE, newDevice(t)).GetPerson().GetId()
	d, err := f.svc.revoke(&identityv1.RevokeRequest{Target: &identityv1.RevokeRequest_PersonId{PersonId: person}})
	if err != nil {
		t.Fatal(err)
	}
	f.add(t, f.admin, d)
	s := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, newDevice(t))
	b := f.browser()
	b.get(f.via(t, b, s))
	if ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != reasonPersonRemoved {
		t.Fatalf("reason = %q", ev.GetReason())
	}
}

// With admit_by_hand a newcomer waits on the admin's list; the decision, once built, lets the
// app bind or refuses it.
func TestProviderSignInAdmitByHand(t *testing.T) {
	f := newSSOFix(t, func(r *identityv1.SignInRules) { r.AdmitByHand = true })
	for _, approve := range []bool{true, false} {
		f.ps.Update(func(s *providertest.State) { s.Sub += "x" })
		dev := newDevice(t)
		s := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, dev)
		b := f.browser()
		b.get(f.via(t, b, s))
		ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL)
		if ev.GetRequestId() == "" || ev.GetBindingToken() != "" {
			t.Fatalf("pending event = %v", ev)
		}
		if err := f.svc.decideRequest(ev.GetRequestId(), approve); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.decideRequest(ev.GetRequestId(), approve); status.Code(err) != codes.NotFound {
			t.Fatalf("a request decides once: %v", err)
		}
		if !approve {
			if got := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); got.GetReason() == "" {
				t.Fatal("no reason")
			}
			continue
		}
		bound := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
		if resp, _, err := f.bind(bound.GetBindingToken(), dev); err != nil || resp.GetPerson().GetId() == "" {
			t.Fatalf("bind after approval: %v", err)
		}
	}
}

// A forged state, a replayed callback, a callback without the begin cookie or with another
// sign-in's, a begin nonce used twice and a request from off this machine all do nothing: the
// provider is never asked and the real sign-in still finishes.
func TestCallbackRefusals(t *testing.T) {
	f := newSSOFix(t, nil)
	dev := newDevice(t)
	s := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, dev)
	b := f.browser()
	callback := f.via(t, b, s)
	calls := len(f.ps.Calls())

	if w := b.get("/signin/callback?code=x&state=forged"); w.Code != http.StatusBadRequest {
		t.Fatalf("forged state: %d", w.Code)
	}
	if w := b.get("/signin/begin/" + strings.TrimPrefix(s.resp.GetBeginUrl(), "http://127.0.0.1:8088/signin/begin/")); w.Code != http.StatusNotFound || w.Header().Get("Set-Cookie") != "" {
		t.Fatalf("a begin nonce twice: %d %q", w.Code, w.Header().Get("Set-Cookie"))
	}
	bare := f.browser() // a process with the provider's address and no cookie
	if w := bare.get(callback); w.Code != http.StatusBadRequest {
		t.Fatalf("no cookie: %d", w.Code)
	}
	other := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, newDevice(t))
	ob := f.browser()
	f.via(t, ob, other)
	bare.cookie = ob.cookie // another sign-in's cookie
	if w := bare.get(callback); w.Code != http.StatusBadRequest {
		t.Fatalf("another sign-in's cookie: %d", w.Code)
	}
	remote := f.browser()
	remote.cookie, remote.remote = b.cookie, true
	if w := remote.get(callback); w.Code != http.StatusForbidden {
		t.Fatalf("a request not from this machine: %d", w.Code)
	}
	if n := len(f.ps.Calls()); n != calls {
		t.Fatalf("the provider was asked %d times by refused callbacks", n-calls)
	}

	if w := b.get(callback); w.Code != http.StatusOK {
		t.Fatalf("the real callback: %d", w.Code)
	}
	if w := b.get(callback); w.Code != http.StatusBadRequest { // a replay of the code and the state
		t.Fatalf("a replayed callback: %d", w.Code)
	}
	ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
	if _, _, err := f.bind(ev.GetBindingToken(), dev); err != nil {
		t.Fatal(err)
	}
	if n := countCalls(f.ps.Calls(), "POST /google/token"); n != 1 {
		t.Fatalf("the code was traded %d times", n)
	}
}

func countCalls(calls []string, want string) int {
	n := 0
	for _, c := range calls {
		if c == want {
			n++
		}
	}
	return n
}

// CompleteSignIn (the app's own listener, the phone's frame) needs the completion key; a wrong
// one leaves the state usable. A mobile start has no begin route and the browser route refuses it.
func TestCompleteSignInNeedsCompletionKey(t *testing.T) {
	f := newSSOFix(t, nil)
	dev := newDevice(t)
	s := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, dev)
	b := f.browser()
	u, _ := url.Parse(b.get(s.resp.GetBeginUrl()).Header().Get("Location"))
	state := u.Query().Get("state")
	code, err := f.ps.Authorize(u.String())
	if err != nil {
		t.Fatal(err)
	}
	for name, key := range map[string][]byte{"none": nil, "wrong": make([]byte, 32), "short": {1}} {
		_, err := f.client.CompleteSignIn(ctx(origin, ""), &identityv1.CompleteSignInRequest{State: state, Code: code, CompletionKey: key})
		if protocol.Reason(err) != reasonStateUnknown {
			t.Fatalf("%s key: %v", name, err)
		}
	}
	if _, err := f.client.CompleteSignIn(ctx(origin, ""), &identityv1.CompleteSignInRequest{State: state, Code: code, CompletionKey: s.resp.GetCompletionKey()}); err != nil {
		t.Fatalf("the right key after wrong ones: %v", err)
	}
	if _, err := f.client.CompleteSignIn(ctx(origin, ""), &identityv1.CompleteSignInRequest{State: state, Code: code, CompletionKey: s.resp.GetCompletionKey()}); err == nil {
		t.Fatal("a state completes once")
	}
	f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
	// The key is not in any address and the state is not given to the app.
	if strings.Contains(s.resp.GetBeginUrl(), string(s.resp.GetCompletionKey())) || s.resp.GetState() != "" || s.resp.GetAuthorizationUrl() != "" {
		t.Fatalf("start answer leaks: %v", s.resp)
	}
}

// The phone's function is the same completion: it needs the key, and the gateway verifier does
// the rest, so a code taken from the phone alone is useless.
func TestPhoneSignIn(t *testing.T) {
	f := newSSOFix(t, nil)
	key, _ := p2p.KeyV2(newDevice(t))
	h := sha256.Sum256(key)
	resp, err := f.client.StartProviderSignIn(ctx(origin, ""), &identityv1.StartProviderSignInRequest{Provider: identityv1.Provider_PROVIDER_GOOGLE, Mobile: true, DeviceKeyHash: h[:]})
	if err != nil {
		t.Fatal(err)
	}
	if resp.GetBeginUrl() != "" || !strings.HasPrefix(resp.GetAuthorizationUrl(), f.ps.URL) {
		t.Fatalf("a mobile start opens the provider itself: %v", resp)
	}
	u, _ := url.Parse(resp.GetAuthorizationUrl())
	if u.Query().Get("redirect_uri") != "https://app.example/ahto/signin" {
		t.Fatalf("redirect = %q", u.Query().Get("redirect_uri"))
	}
	code, err := f.ps.Authorize(resp.GetAuthorizationUrl())
	if err != nil {
		t.Fatal(err)
	}
	state := u.Query().Get("state")
	if got := f.svc.PhoneSignIn(state, code, make([]byte, 32)); got != reasonStateUnknown {
		t.Fatalf("a wrong key: %q", got)
	}
	// A mobile sign-in is never finished by the loopback route.
	if w := f.browser().get("/signin/callback?code=" + code + "&state=" + state); w.Code != http.StatusBadRequest {
		t.Fatalf("the loopback route took a phone's sign-in: %d", w.Code)
	}
	if got := f.svc.PhoneSignIn(state, code, resp.GetCompletionKey()); got != "" {
		t.Fatalf("the right key: %q", got)
	}
	f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
}

// An app may not name the return address or the challenge, nor a port below 1024; the allow list
// takes the gateway's loopback address and the phone's app link and nothing else.
func TestRedirectAllowList(t *testing.T) {
	f := newSSOFix(t, nil)
	key, _ := p2p.KeyV2(newDevice(t))
	h := sha256.Sum256(key)
	for name, req := range map[string]*identityv1.StartProviderSignInRequest{
		"redirect":  {Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:], RedirectUri: "http://127.0.0.1:8088/signin/callback"},
		"challenge": {Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:], CodeChallenge: strings.Repeat("a", 43)},
		"low port":  {Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:], CallbackPort: 80},
		"high port": {Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:], CallbackPort: 70000},
		"no hash":   {Provider: identityv1.Provider_PROVIDER_GOOGLE},
		"no kind":   {DeviceKeyHash: h[:]},
	} {
		if _, err := f.client.StartProviderSignIn(ctx(origin, ""), req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", name, err)
		}
	}
	cfg := &identityv1.ProviderConfig{MobileRedirectUri: "https://app.example/ahto/signin"}
	for uri, want := range map[string]bool{
		"http://127.0.0.1:8088/signin/callback":              true,
		"http://127.0.0.1:1024/signin/callback":              true,
		"http://127.0.0.1:80/signin/callback":                false,
		"http://127.0.0.1:99999/signin/callback":             false,
		"http://127.0.0.1/signin/callback":                   false,
		"https://127.0.0.1:8088/signin/callback":             false,
		"http://localhost:8088/signin/callback":              false,
		"http://127.0.0.1.evil.example:8088/signin/callback": false,
		"http://0.0.0.0:8088/signin/callback":                false,
		"http://[::1]:8088/signin/callback":                  false,
		"http://u@127.0.0.1:8088/signin/callback":            false,
		"http://127.0.0.1:8088/signin/callback?x=1":          false,
		"http://127.0.0.1:8088/signin/callback#f":            false,
		"http://127.0.0.1:8088/other":                        false,
		"http://127.0.0.1:8088/signin/callback/":             false,
		"https://evil.example/signin/callback":               false,
		"":                                                   false,
	} {
		if got := allowedRedirect(uri, false, cfg); got != want {
			t.Errorf("allowedRedirect(%q) = %v", uri, got)
		}
	}
	if !allowedRedirect("https://app.example/ahto/signin", true, cfg) || allowedRedirect("https://evil.example/ahto/signin", true, cfg) || allowedRedirect("http://127.0.0.1:8088/signin/callback", true, cfg) {
		t.Error("the phone's app link is the one the rules name")
	}
}

// A pending sign-in expires: the callback and the watch both say so, the binding token goes after
// five minutes, and an expired state spends nothing at the provider.
func TestSignInExpires(t *testing.T) {
	f := newSSOFix(t, nil)
	s := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, newDevice(t))
	b := f.browser()
	callback := f.via(t, b, s)
	f.clock = f.clock.Add(signInLife + time.Second)
	calls := len(f.ps.Calls())
	if w := b.get(callback); w.Code != http.StatusBadRequest {
		t.Fatalf("expired callback: %d", w.Code)
	}
	if ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_EXPIRED); ev.GetReason() != reasonStateExpired {
		t.Fatalf("event = %v", ev)
	}
	if len(f.ps.Calls()) != calls {
		t.Fatal("an expired sign-in asked the provider")
	}

	f.clock = f.clock.Add(time.Minute)
	dev := newDevice(t)
	s = f.start(t, identityv1.Provider_PROVIDER_GOOGLE, dev)
	b = f.browser()
	if w := b.get(f.via(t, b, s)); w.Code != http.StatusOK {
		t.Fatal(w.Code)
	}
	ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
	f.clock = f.clock.Add(bindLife + time.Second)
	if _, _, err := f.bind(ev.GetBindingToken(), dev); protocol.Reason(err) != "binding_token_invalid" {
		t.Fatalf("an expired binding token: %v", err)
	}

	// An open watch with nothing else to wake it ends when the clock passes the expiry.
	old := signInTick
	signInTick = 5 * time.Millisecond
	defer func() { signInTick = old }()
	var clk atomic.Int64
	clk.Store(f.clock.Unix())
	f.svc.setNow(func() time.Time { return time.Unix(clk.Load(), 0) })
	s = f.start(t, identityv1.Provider_PROVIDER_GOOGLE, newDevice(t))
	done := make(chan *identityv1.WatchSignInResponse, 1)
	go func() { done <- f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_EXPIRED) }()
	time.Sleep(50 * time.Millisecond)
	clk.Add(int64((signInLife + time.Second).Seconds()))
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch did not end at the expiry")
	}
}

// A binding token binds only the key the start named, once; a wrong key takes tries off it; the
// possession proof is over a challenge nonce, which serves once.
func TestBindDeviceKeyChecks(t *testing.T) {
	f := newSSOFix(t, nil)
	dev := newDevice(t)
	s := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, dev)
	b := f.browser()
	b.get(f.via(t, b, s))
	token := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE).GetBindingToken()

	if _, _, err := f.bind(token, newDevice(t)); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("another key: %v", err)
	}
	if _, _, err := f.bind("not-a-token", dev); protocol.Reason(err) != "binding_token_invalid" {
		t.Fatalf("a made-up token: %v", err)
	}
	// The binding token is not a nonce: a possession proof over it is no proof.
	if _, err := f.client.BindDeviceKey(ctx(origin, ""), &identityv1.BindDeviceKeyRequest{BindingToken: token, Nonce: []byte(token)}); err == nil {
		t.Fatal("the binding token stood in for a nonce")
	}
	resp, _, err := f.bind(token, dev)
	if err != nil || !resp.GetAdded() {
		t.Fatalf("the right key after wrong ones: %v", err)
	}
	if _, _, err := f.bind(token, dev); protocol.Reason(err) != "binding_token_invalid" {
		t.Fatalf("a token binds once: %v", err)
	}

	// Five wrong keys burn the token.
	s = f.start(t, identityv1.Provider_PROVIDER_GOOGLE, dev)
	b = f.browser()
	f.ps.Update(func(st *providertest.State) { st.Sub += "2" })
	b.get(f.via(t, b, s))
	token = f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE).GetBindingToken()
	for range maxBindTries {
		_, _, _ = f.bind(token, newDevice(t))
	}
	if _, _, err := f.bind(token, dev); protocol.Reason(err) != "binding_token_invalid" {
		t.Fatalf("a token with its tries spent: %v", err)
	}
}

// The starts of one node are limited, and the open sign-ins are bounded.
func TestStartRateLimit(t *testing.T) {
	f := newSSOFix(t, nil)
	dev := newDevice(t)
	var limited bool
	for range signInRate.Burst + 2 {
		if _, err := f.tryStart(identityv1.Provider_PROVIDER_GOOGLE, dev); status.Code(err) == codes.ResourceExhausted {
			limited = true
		}
	}
	if !limited {
		t.Fatal("no limit")
	}
	g := &f.svc.sso
	g.mu.Lock()
	for i := range maxSignIns {
		g.byState[string(rune(i))+"x"] = &signIn{expires: f.clock.Add(time.Hour), changed: make(chan struct{})}
	}
	g.mu.Unlock()
	f.clock = f.clock.Add(time.Minute) // the bucket refills
	if _, err := f.tryStart(identityv1.Provider_PROVIDER_GOOGLE, dev); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("open sign-ins are bounded: %v", err)
	}
}

// No client secret, code, verifier, completion key, state or provider token appears in an error,
// an event, an answer or the log, and the token on disk is sealed.
func TestSignInLeaksNothing(t *testing.T) {
	f := newSSOFix(t, nil)
	dev := newDevice(t)
	s := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, dev)
	b := f.browser()
	callback := f.via(t, b, s)
	var seen []string
	note := func(v any) {
		if m, ok := v.(proto.Message); ok {
			bs, _ := json.Marshal(m.ProtoReflect().Interface())
			seen = append(seen, string(bs))
		}
	}
	note(s.resp)
	w := b.get(callback)
	seen = append(seen, w.Body.String(), w.Header().Get("Location"))
	ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
	note(ev)
	resp, _, err := f.bind(ev.GetBindingToken(), dev)
	if err != nil {
		t.Fatal(err)
	}
	note(resp)
	_, err = f.client.CompleteSignIn(ctx(origin, ""), &identityv1.CompleteSignInRequest{State: "x"})
	seen = append(seen, err.Error())
	_, _, err = f.bind(ev.GetBindingToken(), dev)
	seen = append(seen, err.Error())
	seen = append(seen, f.fields(t)...)
	for _, text := range seen {
		for _, secret := range []string{providertest.ClientSecret, providertest.AccessToken, providertest.RefreshToken, "CANARY", f.svc.sso.byID[s.resp.GetSignInId()].verifier, f.svc.sso.byID[s.resp.GetSignInId()].state} {
			if strings.Contains(text, secret) {
				t.Fatalf("%q appears in %q", secret, text)
			}
		}
	}
	disk, err := os.ReadFile(filepath.Join(f.dir, sealFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(disk), "CANARY") || strings.Contains(string(disk), "token") {
		t.Fatal("the provider's token is on disk in the clear")
	}
	if fi, _ := os.Stat(filepath.Join(f.dir, sealFile)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
	st, err := f.svc.signInStore()
	if err != nil {
		t.Fatal(err)
	}
	if tok, ok := st.token(resp.GetPerson().GetId(), "google"); !ok || tok == "" {
		t.Fatal("the token was not kept for the hourly check")
	}
}

// The sealed store opens under its own seed only, keeps the subject key through a reseal, and a
// lost key with links in the log refuses the sign-in rather than making a second person.
func TestSealedStore(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	seed := make([]byte, 32)
	_, _ = rand.Read(seed)
	st, err := openSealed(root, seed)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.subjectKey(false); !errors.Is(err, errSecretMissing) {
		t.Fatalf("a key made without leave: %v", err)
	}
	ver, key, err := st.subjectKey(true)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.putToken("p", "google", "tok-1", "ana", 5); err != nil {
		t.Fatal(err)
	}
	other := make([]byte, 32)
	_, _ = rand.Read(other)
	if _, err := openSealed(root, other); err == nil {
		t.Fatal("another seed opened the store")
	}
	if err := st.reseal(other); err != nil {
		t.Fatal(err)
	}
	if _, err := openSealed(root, seed); err == nil {
		t.Fatal("the old seed opens a resealed store")
	}
	again, err := openSealed(root, other)
	if err != nil {
		t.Fatal(err)
	}
	if v2, k2, err := again.subjectKey(false); err != nil || v2 != ver || string(k2) != string(key) {
		t.Fatalf("the subject key changed across the reseal: %v", err)
	}
	if tok, _ := again.token("p", "google"); tok.Reveal() != "tok-1" {
		t.Fatal("the token did not survive")
	}
	if err := again.dropToken("p", "google"); err != nil {
		t.Fatal(err)
	}
	if _, ok := again.token("p", "google"); ok {
		t.Fatal("token not dropped")
	}
	h1 := subjectHash(ver, key, "net", "google", "42")
	if len(h1) != 33 || h1[0] != ver || string(h1) == string(subjectHash(ver, key, "other", "google", "42")) || string(h1) == string(subjectHash(ver, key, "net", "github", "42")) {
		t.Fatal("the hash does not bind the network and the provider")
	}

	// With links in the log and no key in the store, a sign-in is refused and no person is made.
	f := newSSOFix(t, nil)
	f.signedIn(t, identityv1.Provider_PROVIDER_GOOGLE, newDevice(t))
	if err := os.Remove(filepath.Join(f.dir, sealFile)); err != nil {
		t.Fatal(err)
	}
	f.svc.sso.store, f.svc.sso.storeErr = nil, nil
	before := int(f.log.Len())
	s := f.start(t, identityv1.Provider_PROVIDER_GOOGLE, newDevice(t))
	b := f.browser()
	b.get(f.via(t, b, s))
	if ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != reasonSecretMissing {
		t.Fatalf("reason = %q", ev.GetReason())
	}
	if int(f.log.Len()) != before {
		t.Fatal("a refused sign-in wrote to the log")
	}
}

// A role the rules would give is never a gated one, even if the rules say so: the log refuses
// such rules, and the service checks the same where it grants.
func TestRulesNeverGiveAdmin(t *testing.T) {
	f := newSSOFix(t, nil)
	r := &identityv1.SignInRules{DefaultGrants: []string{"network.admin"}}
	if _, reason := f.svc.rolesFor(context.Background(), nil, r, &provider.Identity{Provider: provider.NameGoogle, HostedDomain: "x", EmailVerified: true}); reason == "" {
		t.Fatal("no domain: refused")
	}
	r.AllowedDomains = []string{"x"}
	if _, reason := f.svc.rolesFor(context.Background(), nil, r, &provider.Identity{Provider: provider.NameGoogle, HostedDomain: "x", EmailVerified: true}); reason != reasonRoleNotAllowed {
		t.Fatalf("reason = %q", reason)
	}
}
