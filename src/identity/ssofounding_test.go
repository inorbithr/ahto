package identity

import (
	"context"
	"crypto/sha256"
	"strings"
	"testing"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/identity/provider/providertest"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// foundingFix is a network with no rules and a node that founded it (the node key is the owner),
// whose founding providers are both of the fake's.
func foundingFix(t *testing.T) (*ssoFix, context.Context) {
	t.Helper()
	f, c := bareRules(t)
	f.svc.SignIn.Founding = []*identityv1.ProviderConfig{
		{Provider: identityv1.Provider_PROVIDER_GOOGLE, ClientId: providertest.ClientID},
		{Provider: identityv1.Provider_PROVIDER_GITHUB, ClientId: providertest.ClientID},
	}
	return f, c
}

// atHost is a call from this machine, reached at host.
func atHost(host string) context.Context {
	return protocol.WithCaller(context.Background(), &protocol.Caller{SocketLocal: true, Host: host})
}

// atConsole is a call from the node's console: this machine's socket with the gateway's write token.
func atConsole(host string) context.Context {
	return protocol.WithCaller(context.Background(), &protocol.Caller{Loopback: true, SocketLocal: true, ConsoleToken: true, Host: host})
}

func mustMarshal(t *testing.T, r *identityv1.SignInRules) []byte {
	t.Helper()
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// watchLive checks the sign-in is still waiting for the browser: its first event.
func (f *ssoFix) watchLive(t *testing.T, id string) {
	t.Helper()
	f.watch(t, id, identityv1.WatchSignInResponse_STATE_WAITING_BROWSER)
}

// The founding writes the rules once: both providers, every newcomer by hand, the first account the
// founder's. Run again it writes nothing, and rules an admin set or cleared since are left alone.
func TestFoundSignInWritesFounderRulesOnce(t *testing.T) {
	f, c := foundingFix(t)
	if f.svc.signInRules() != nil {
		t.Fatal("rules before founding")
	}
	if !f.svc.foundSignIn() {
		t.Fatal("founding did not finish")
	}
	r := f.svc.signInRules()
	if len(r.GetProviders()) != 2 || !r.GetAdmitByHand() || !r.GetFounderSignsInFirst() || len(r.GetDefaultGrants()) != 0 {
		t.Fatalf("founder rules = %v", r)
	}
	n := f.log.Len()
	if !f.svc.foundSignIn() || f.log.Len() != n {
		t.Fatalf("a second founding wrote %d entries", f.log.Len()-n)
	}
	// An admin clears the rules; the founding does not come back.
	if _, err := f.client.SetSignInRules(c, &identityv1.SetSignInRulesRequest{Rules: &identityv1.SignInRules{}}); err != nil {
		t.Fatal(err)
	}
	n = f.log.Len()
	if !f.svc.foundSignIn() || f.log.Len() != n || f.svc.signInRules() != nil {
		t.Fatal("the founding wrote over the admin's rules")
	}
}

// The founding writes nothing on a node whose key is not a person of the network, and when an
// account is linked already.
func TestFoundSignInNotFresh(t *testing.T) {
	f, _ := foundingFix(t)
	f.svc.Key = newDevice(t) // a node that did not found this network
	n := f.log.Len()
	if f.svc.foundSignIn() || f.log.Len() != n {
		t.Fatal("a node that is no person of the network founded it")
	}
}

// The first sign-in on this machine binds the founder, with the roles the founder holds; the
// second goes to the admin's list; a sign-in started off this machine, or for the phone, never claims.
func TestFounderSignsInFirst(t *testing.T) {
	f, c := foundingFix(t)
	f.svc.foundSignIn()
	owner, held, err := f.svc.founder()
	if err != nil || held&RoleAdmin == 0 {
		t.Fatalf("founder = %q %v %v", owner, held, err)
	}
	// An account started off this machine (no local socket) is not the founder's: it is a newcomer who waits.
	f.ps.Update(func(s *providertest.State) { s.Sub = "stranger" })
	dev := newDevice(t)
	key, _ := p2p.KeyV2(dev)
	h := sha256.Sum256(key)
	req := &identityv1.StartProviderSignInRequest{Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:], DeviceLabel: "Mac"}
	resp, err := f.svc.StartProviderSignIn(protocol.WithCaller(context.Background(), &protocol.Caller{Host: "127.0.0.1:8088"}), req)
	if err != nil {
		t.Fatal(err)
	}
	b := f.browser()
	b.get(f.via(t, b, signInStart{resp: resp, dev: dev, key: key}))
	if ev := f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL); ev.GetRequestId() == "" {
		t.Fatalf("a remote start did not wait for an admin: %v", ev)
	}

	// In the founding window a caller on this machine's socket without the write token is told to
	// send it; a caller off the socket starts an ordinary sign-in (above).
	_, err = f.svc.StartProviderSignIn(atHost("127.0.0.1:8088"), req)
	if status.Code(err) != codes.PermissionDenied || protocol.Reason(err) != protocol.ReasonWriteToken {
		t.Fatalf("a socket-local start without the token = %v, want %s", err, protocol.ReasonWriteToken)
	}

	// The first from the console is the founder.
	f.ps.Update(func(s *providertest.State) { s.Sub = "founder-google" })
	dev = newDevice(t)
	key, _ = p2p.KeyV2(dev)
	h = sha256.Sum256(key)
	req.DeviceKeyHash = h[:]
	resp, err = f.svc.StartProviderSignIn(atConsole("127.0.0.1:8088"), req)
	if err != nil {
		t.Fatal(err)
	}
	b = f.browser()
	b.get(f.via(t, b, signInStart{resp: resp, dev: dev, key: key}))
	ev := f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
	bound, _, err := f.bind(ev.GetBindingToken(), dev)
	if err != nil {
		t.Fatal(err)
	}
	if bound.GetPerson().GetId() != owner {
		t.Fatalf("bound %q, want the founder %q", bound.GetPerson().GetId(), owner)
	}
	if g, _ := f.log.Snapshot().Credential(key); g.Roles != held {
		t.Fatalf("the founder's new key holds %v, want what the founder held, %v", g.Roles, held)
	}

	// Everyone after goes by hand, with either provider.
	for _, name := range []identityv1.Provider{identityv1.Provider_PROVIDER_GOOGLE, identityv1.Provider_PROVIDER_GITHUB} {
		f.ps.Update(func(s *providertest.State) { s.Sub += "x"; s.UserID++; s.Login += "x" })
		dev = newDevice(t)
		key, _ = p2p.KeyV2(dev)
		h = sha256.Sum256(key)
		req.Provider, req.DeviceKeyHash = name, h[:]
		resp, err = f.svc.StartProviderSignIn(atHost("127.0.0.1:8088"), req)
		if err != nil {
			t.Fatal(err)
		}
		b = f.browser()
		b.get(f.via(t, b, signInStart{resp: resp, dev: dev, key: key}))
		if ev := f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL); ev.GetRequestId() == "" {
			t.Fatalf("%v: a second account did not wait for an admin: %v", name, ev)
		}
	}
	list, err := f.client.ListSignInRequests(c, &identityv1.ListSignInRequestsRequest{})
	if err != nil || list.GetTotalSize() != 3 {
		t.Fatalf("requests = %v %v", list, err)
	}
	// A phone's sign-in never claims the founder either.
	req.Mobile = true
	if _, err := f.svc.StartProviderSignIn(atHost("127.0.0.1:8088"), req); status.Code(err) == codes.OK {
		// mobile needs the rules' mobile client; the founder rules have none, so it is refused
		t.Fatal("a mobile sign-in started under the founder rules")
	}
}

// Rules that do not say founder_signs_in_first never bind the founder, whoever signs in first.
func TestFounderClaimNeedsTheRule(t *testing.T) {
	f, _ := foundingFix(t)
	r := &identityv1.SignInRules{Providers: f.svc.SignIn.Founding, AdmitByHand: true}
	b := mustMarshal(t, r)
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindMinReader, Arg: p2p.SsoReader})
	f.add(t, f.admin, p2p.Draft{Kind: p2p.KindSsoRules, Arg: 1, F: [][]byte{b}})
	f.ps.Update(func(s *providertest.State) { s.Sub = "first" })
	dev := newDevice(t)
	key, _ := p2p.KeyV2(dev)
	h := sha256.Sum256(key)
	resp, err := f.svc.StartProviderSignIn(atHost("127.0.0.1:8088"), &identityv1.StartProviderSignInRequest{Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:]})
	if err != nil {
		t.Fatal(err)
	}
	br := f.browser()
	br.get(f.via(t, br, signInStart{resp: resp, dev: dev, key: key}))
	f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL)
}

// begin_url is made from the address the caller reached the gateway on: its port when it is a
// loopback host, always on 127.0.0.1 (the cookie and the return address are one host), and the
// gateway's own port for any other host.
func TestBeginURLFollowsHost(t *testing.T) {
	f, _ := foundingFix(t)
	f.svc.foundSignIn()
	dev := newDevice(t)
	key, _ := p2p.KeyV2(dev)
	h := sha256.Sum256(key)
	for host, want := range map[string]string{
		"127.0.0.1:18088": "http://127.0.0.1:18088/signin/begin/",
		"localhost:18088": "http://127.0.0.1:18088/signin/begin/",
		"[::1]:18088":     "http://127.0.0.1:18088/signin/begin/",
		"example.com:80":  "http://127.0.0.1:8088/signin/begin/",
		"127.0.0.1:80":    "http://127.0.0.1:8088/signin/begin/",
		"":                "http://127.0.0.1:8088/signin/begin/",
	} {
		resp, err := f.svc.StartProviderSignIn(atConsole(host), &identityv1.StartProviderSignInRequest{Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:]})
		if err != nil || !strings.HasPrefix(resp.GetBeginUrl(), want) {
			t.Fatalf("host %q: begin_url %q (%v), want prefix %q", host, resp.GetBeginUrl(), err, want)
		}
		// the provider is sent back to the same port
		sin := f.svc.sso.byID[resp.GetSignInId()]
		if !strings.HasPrefix(sin.redirect, strings.TrimSuffix(want, "/signin/begin/")+"/signin/callback") {
			t.Fatalf("host %q: redirect %q", host, sin.redirect)
		}
	}
}

// Cancel drops the pending state, a second cancel is fine, another caller is refused, and a watch on
// a cancelled sign-in ends with the reason.
func TestCancelSignIn(t *testing.T) {
	f, _ := foundingFix(t)
	f.svc.foundSignIn()
	dev := newDevice(t)
	key, _ := p2p.KeyV2(dev)
	h := sha256.Sum256(key)
	resp, err := f.svc.StartProviderSignIn(atConsole("127.0.0.1:8088"), &identityv1.StartProviderSignInRequest{Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:]})
	if err != nil {
		t.Fatal(err)
	}
	cancel := func(id string, k []byte) error {
		_, err := f.client.CancelSignIn(ctx(origin, ""), &identityv1.CancelSignInRequest{SignInId: id, CompletionKey: k})
		return err
	}
	if err := cancel(resp.GetSignInId(), []byte("not the key of this sign-in....")); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("another caller: %v", err)
	}
	if err := cancel("nobody", resp.GetCompletionKey()); status.Code(err) != codes.NotFound {
		t.Fatalf("unknown id: %v", err)
	}
	f.watchLive(t, resp.GetSignInId()) // still waiting after the refused attempts
	if err := cancel(resp.GetSignInId(), resp.GetCompletionKey()); err != nil {
		t.Fatal(err)
	}
	if err := cancel(resp.GetSignInId(), resp.GetCompletionKey()); err != nil {
		t.Fatalf("a second cancel: %v", err)
	}
	if ev := f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != reasonCancelled {
		t.Fatalf("watch after cancel = %v", ev)
	}
	// The state and the begin nonce are spent: the browser finds nothing and the provider is never asked.
	b := f.browser()
	if w := b.get(resp.GetBeginUrl()); w.Code != 404 {
		t.Fatalf("begin after cancel answered %d", w.Code)
	}
	if err := f.svc.completeSignIn("state", "code", resp.GetCompletionKey(), "", false); err == "" {
		t.Fatal("a cancelled sign-in completed")
	}
}

// A sign-in cancelled while it waits on an admin leaves the list, and one cancelled after it
// offered its binding spends the token.
func TestCancelSignInDropsRequestAndBinding(t *testing.T) {
	f, c := foundingFix(t)
	f.svc.foundSignIn()
	owner := func(sub string, from context.Context) (signInStart, *identityv1.StartProviderSignInResponse) {
		f.ps.Update(func(s *providertest.State) { s.Sub = sub })
		dev := newDevice(t)
		key, _ := p2p.KeyV2(dev)
		h := sha256.Sum256(key)
		req := &identityv1.StartProviderSignInRequest{Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:]}
		resp, err := f.svc.StartProviderSignIn(from, req)
		if err != nil {
			t.Fatal(err)
		}
		return signInStart{resp: resp, dev: dev, key: key}, resp
	}
	// the founder's sign-in offers its binding; cancelling it spends the token
	s, resp := owner("f", atConsole("127.0.0.1:8088"))
	b := f.browser()
	b.get(f.via(t, b, s))
	ev := f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
	if _, err := f.client.CancelSignIn(ctx(origin, ""), &identityv1.CancelSignInRequest{SignInId: resp.GetSignInId(), CompletionKey: resp.GetCompletionKey()}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.bind(ev.GetBindingToken(), s.dev); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("bind with a cancelled sign-in's token: %v", err)
	}
	// a newcomer waiting on an admin leaves the list
	s, resp = owner("g", context.Background()) // off this machine: a newcomer, never the founder
	b = f.browser()
	b.get(f.via(t, b, s))
	f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL)
	if list, _ := f.client.ListSignInRequests(c, &identityv1.ListSignInRequestsRequest{}); list.GetTotalSize() != 1 {
		t.Fatalf("requests = %v", list)
	}
	if _, err := f.client.CancelSignIn(ctx(origin, ""), &identityv1.CancelSignInRequest{SignInId: resp.GetSignInId(), CompletionKey: resp.GetCompletionKey()}); err != nil {
		t.Fatal(err)
	}
	if list, _ := f.client.ListSignInRequests(c, &identityv1.ListSignInRequestsRequest{}); list.GetTotalSize() != 0 {
		t.Fatalf("a cancelled request is still listed: %v", list)
	}
}

// The admin's list holds one request per account (a repeat replaces the earlier, whose watch ends
// superseded) and at most maxRequests in all (the next newcomer is refused join_requests_full).
func TestSignInRequestsCapAndDedupe(t *testing.T) {
	f, c := foundingFix(t)
	f.svc.foundSignIn()
	// the founder's claim is taken first, so what follows are newcomers
	f.svc.sso.limit = protocol.NewLimiter(protocol.Rate{PerSecond: 1000, Burst: 1000}) // the start limit is not what this tests
	later := func(sub string) (*identityv1.StartProviderSignInResponse, signInStart) {
		f.ps.Update(func(s *providertest.State) { s.Sub = sub })
		dev := newDevice(t)
		key, _ := p2p.KeyV2(dev)
		h := sha256.Sum256(key)
		resp, err := f.svc.StartProviderSignIn(context.Background(), &identityv1.StartProviderSignInRequest{Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:]})
		if err != nil {
			t.Fatal(err)
		}
		s := signInStart{resp: resp, dev: dev, key: key}
		b := f.browser()
		b.get(f.via(t, b, s))
		return resp, s
	}
	first, _ := later("same")
	f.watch(t, first.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL)
	second, _ := later("same")
	f.watch(t, second.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL)
	if ev := f.watch(t, first.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != reasonSuperseded {
		t.Fatalf("the replaced sign-in ended %v", ev)
	}
	if list, _ := f.client.ListSignInRequests(c, &identityv1.ListSignInRequestsRequest{}); list.GetTotalSize() != 1 {
		t.Fatalf("one account, %d requests", list.GetTotalSize())
	}
	for i := 1; i < maxRequests; i++ {
		r, _ := later("acct" + string(rune('A'+i/26)) + string(rune('a'+i%26)))
		f.watch(t, r.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL)
	}
	over, _ := later("one-too-many")
	if ev := f.watch(t, over.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != p2p.ReasonJoinRequestsFull {
		t.Fatalf("past the cap: %v", ev)
	}
}

// The write-token refusal is the first check and writes nothing: no sign-in, no waiting entry, no
// binding is stored. After the first account is linked the same caller starts an ordinary sign-in.
func TestFounderWindowRefusalWritesNothing(t *testing.T) {
	f, _ := foundingFix(t)
	f.svc.foundSignIn()
	dev := newDevice(t)
	key, _ := p2p.KeyV2(dev)
	h := sha256.Sum256(key)
	req := &identityv1.StartProviderSignInRequest{Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:]}
	_, err := f.svc.StartProviderSignIn(atHost("127.0.0.1:8088"), req)
	if status.Code(err) != codes.PermissionDenied || protocol.Reason(err) != protocol.ReasonWriteToken {
		t.Fatalf("start without the token = %v, want %s", err, protocol.ReasonWriteToken)
	}
	// A phone's sign-in in the window is untouched by the check (whatever else refuses it).
	mreq := &identityv1.StartProviderSignInRequest{Provider: req.Provider, DeviceKeyHash: req.DeviceKeyHash, Mobile: true}
	if _, err := f.svc.StartProviderSignIn(atHost("127.0.0.1:8088"), mreq); protocol.Reason(err) == protocol.ReasonWriteToken {
		t.Fatalf("a mobile start got the write-token refusal: %v", err)
	}
	g := &f.svc.sso
	g.mu.Lock()
	n := len(g.byState) + len(g.byID) + len(g.byBegin) + len(g.binds) + len(g.requests)
	g.mu.Unlock()
	if n != 0 {
		t.Fatalf("the refusal stored %d entries", n)
	}
	// The console claims the founder; then the same socket-local caller is an ordinary newcomer.
	f.ps.Update(func(s *providertest.State) { s.Sub = "founder-google" })
	resp, err := f.svc.StartProviderSignIn(atConsole("127.0.0.1:8088"), req)
	if err != nil {
		t.Fatal(err)
	}
	b := f.browser()
	b.get(f.via(t, b, signInStart{resp: resp, dev: dev, key: key}))
	ev := f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
	if _, _, err := f.bind(ev.GetBindingToken(), dev); err != nil {
		t.Fatal(err)
	}
	f.ps.Update(func(s *providertest.State) { s.Sub = "second" })
	dev = newDevice(t)
	key, _ = p2p.KeyV2(dev)
	h = sha256.Sum256(key)
	req.DeviceKeyHash = h[:]
	resp, err = f.svc.StartProviderSignIn(atHost("127.0.0.1:8088"), req)
	if err != nil {
		t.Fatalf("after the first link: %v", err)
	}
	b = f.browser()
	b.get(f.via(t, b, signInStart{resp: resp, dev: dev, key: key}))
	if ev := f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL); ev.GetRequestId() == "" {
		t.Fatalf("after the first link a socket-local start did not wait: %v", ev)
	}
}

// A sign-in started by a caller that reached the gateway through protocol.sign_in_peers (a
// container's published port, Caller.SignInLocal) is an ordinary sign-in: it never claims the
// founder, whatever the rules say.
func TestSignInPeerNeverClaimsFounder(t *testing.T) {
	f, _ := foundingFix(t)
	f.svc.foundSignIn()
	f.ps.Update(func(s *providertest.State) { s.Sub = "bridge-google" })
	dev := newDevice(t)
	key, _ := p2p.KeyV2(dev)
	h := sha256.Sum256(key)
	req := &identityv1.StartProviderSignInRequest{Provider: identityv1.Provider_PROVIDER_GOOGLE, DeviceKeyHash: h[:], DeviceLabel: "Mac"}
	ctx := protocol.WithCaller(context.Background(), &protocol.Caller{Host: "127.0.0.1:8088", SignInLocal: true})
	resp, err := f.svc.StartProviderSignIn(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	b := f.browser()
	b.get(f.via(t, b, signInStart{resp: resp, dev: dev, key: key}))
	if ev := f.watch(t, resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL); ev.GetRequestId() == "" {
		t.Fatalf("a bridge-peer start did not wait for an admin: %v", ev)
	}
}
