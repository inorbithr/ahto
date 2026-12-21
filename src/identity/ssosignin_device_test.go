package identity

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/identity/provider"
	"github.com/inorbithr/ahto/src/identity/provider/providertest"
	"google.golang.org/protobuf/proto"
)

// deviceFix is a network whose node holds no GitHub client secret: GitHub signs in by a code.
func deviceFix(t *testing.T, polls ...string) *ssoFix {
	t.Helper()
	f := newSSOFix(t, nil)
	delete(f.svc.SignIn.Secrets, provider.NameGitHub)
	f.ps.Update(func(s *providertest.State) { s.DevicePolls = polls })
	return f
}

// A GitHub start with no client secret answers the device block (exact fields, no address for a
// browser), the gateway polls through pending and slow_down in the background, and the watch
// moves to the bind step; the device key then binds. No secret, code or token is in anything the
// app sees.
func TestDeviceSignInGitHub(t *testing.T) {
	t.Parallel()
	f := deviceFix(t, "authorization_pending")
	dev := newDevice(t)
	s := f.start(t, identityv1.Provider_PROVIDER_GITHUB, dev)
	d := s.resp.GetDevice()
	if d.GetUserCode() != providertest.DeviceUserCode || d.GetVerificationUri() != "https://github.com/login/device" || d.GetExpiresIn() < 500 || d.GetInterval() != 1 {
		t.Fatalf("device = %v", d)
	}
	if s.resp.GetAuthorizationUrl() != "" || s.resp.GetBeginUrl() != "" {
		t.Fatalf("a device sign-in has no browser address: %q %q", s.resp.GetAuthorizationUrl(), s.resp.GetBeginUrl())
	}
	// The state is not usable by a callback: only the poll can finish this sign-in.
	p := f.svc.sso.byID[s.resp.GetSignInId()]
	if reason := f.svc.completeSignIn(p.state, "x", s.resp.GetCompletionKey(), "", false); reason != reasonStateUnknown {
		t.Fatalf("a callback took a device sign-in's state: %q", reason)
	}
	ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_BIND_DEVICE)
	resp, secret, err := f.bind(ev.GetBindingToken(), dev)
	if err != nil || secret == "" || resp.GetPerson().GetId() == "" {
		t.Fatalf("bind: %v %v", resp, err)
	}
	var seen []string
	for _, m := range []proto.Message{s.resp, ev, resp} {
		bs, _ := json.Marshal(m)
		seen = append(seen, string(bs))
	}
	for _, text := range seen {
		for _, c := range []string{providertest.DeviceCode, providertest.AccessToken, providertest.ClientSecret, "CANARY"} {
			if strings.Contains(text, c) {
				t.Fatalf("%q appears in %q", c, text)
			}
		}
	}
	if tok, ok := mustStore(t, f.svc).token(resp.GetPerson().GetId(), "github"); !ok || tok.Reveal() != providertest.AccessToken {
		t.Fatal("the token was not kept inside the gateway for the hourly check")
	}
}

func mustStore(t *testing.T, s *Service) *sealedStore {
	t.Helper()
	st, err := s.signInStore()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// Denied at GitHub and an expired code end the watch with a reason; an account whose primary
// email is not verified is refused like in the code flow.
func TestDeviceSignInEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, poll, reason string }{
		{"denied", "access_denied", reasonCodeRefused},
		{"expired", "expired_token", reasonStateExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := deviceFix(t, tc.poll)
			s := f.start(t, identityv1.Provider_PROVIDER_GITHUB, newDevice(t))
			if ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != tc.reason {
				t.Fatalf("reason = %q, want %q", ev.GetReason(), tc.reason)
			}
		})
	}
	t.Run("unverified email", func(t *testing.T) {
		t.Parallel()
		f := deviceFix(t)
		f.ps.Update(func(s *providertest.State) { s.Emails = []providertest.Email{{Email: "a@corp.example", Primary: true}} })
		s := f.start(t, identityv1.Provider_PROVIDER_GITHUB, newDevice(t))
		if ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != reasonEmailUnverified {
			t.Fatalf("reason = %q", ev.GetReason())
		}
	})
}

// Dropping a sign-in (expiry, or the cancel step) stops its poll: the watch hears it ended and
// the poll goroutine returns, so no request is made after it.
func TestDeviceSignInStopsOnDrop(t *testing.T) {
	t.Parallel()
	f := deviceFix(t, "authorization_pending", "authorization_pending", "authorization_pending", "authorization_pending")
	s := f.start(t, identityv1.Provider_PROVIDER_GITHUB, newDevice(t))
	g := &f.svc.sso
	g.mu.Lock()
	p := g.byID[s.resp.GetSignInId()]
	g.drop(p)
	g.mu.Unlock()
	if ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_EXPIRED); ev.GetReason() != reasonStateExpired {
		t.Fatalf("reason = %q", ev.GetReason())
	}
	select {
	case <-p.pollCtx.Done():
	default:
		t.Fatal("the poll was not stopped")
	}
}

// With the rules' client id empty the node's own (the built-in app) is used, GitHub is on with no
// secret and Google, which needs one, is not; a mobile sign-in has no built-in app.
func TestBuiltInClientIDIsUsed(t *testing.T) {
	t.Parallel()
	f := newSSOFix(t, func(r *identityv1.SignInRules) {
		for _, c := range r.Providers {
			c.ClientId = ""
		}
	})
	delete(f.svc.SignIn.Secrets, provider.NameGitHub)
	delete(f.svc.SignIn.Secrets, provider.NameGoogle)
	if caps := f.svc.SignInCapabilities(); len(caps) != 0 {
		t.Fatalf("with no built-in id nothing is on: %v", caps)
	}
	f.svc.SignIn.ClientIDs = map[string]string{provider.NameGitHub: providertest.ClientID, provider.NameGoogle: providertest.ClientID}
	if caps := f.svc.SignInCapabilities(); !slices.Equal(caps, []string{"identity.sign_in.github"}) {
		t.Fatalf("capabilities = %v: GitHub by a code needs no secret, Google does", caps)
	}
	f.svc.SignIn.Secrets[provider.NameGoogle] = forge.Secret(providertest.ClientSecret)
	if caps := f.svc.SignInCapabilities(); len(caps) != 2 {
		t.Fatalf("capabilities = %v", caps)
	}
	if resp, err := f.tryStart(identityv1.Provider_PROVIDER_GITHUB, newDevice(t)); err != nil || resp.resp.GetDevice().GetUserCode() == "" {
		t.Fatalf("start with the built-in id: %v", err)
	}
}

// CancelSignIn on a sign-in by a code ends the watch with "cancelled" and stops the poll.
func TestDeviceSignInCancel(t *testing.T) {
	t.Parallel()
	f := deviceFix(t, "authorization_pending", "authorization_pending", "authorization_pending")
	s := f.start(t, identityv1.Provider_PROVIDER_GITHUB, newDevice(t))
	if _, err := f.client.CancelSignIn(ctx(origin, ""), &identityv1.CancelSignInRequest{SignInId: s.resp.GetSignInId(), CompletionKey: s.resp.GetCompletionKey()}); err != nil {
		t.Fatal(err)
	}
	if ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != reasonCancelled {
		t.Fatalf("reason = %q", ev.GetReason())
	}
	f.svc.sso.mu.Lock()
	p := f.svc.sso.byID[s.resp.GetSignInId()]
	f.svc.sso.mu.Unlock()
	select {
	case <-p.pollCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("the poll was not stopped by the cancel")
	}
}

// A node with its most sign-ins open refuses a device start before it asks GitHub for a code.
func TestDeviceStartChecksCapacityFirst(t *testing.T) {
	t.Parallel()
	f := deviceFix(t)
	g := &f.svc.sso
	g.mu.Lock()
	g.init()
	for i := range maxSignIns {
		g.byState[string(rune('a'+i%26))+strings.Repeat("x", i)] = &signIn{expires: time.Now().Add(time.Hour), changed: make(chan struct{})}
	}
	g.mu.Unlock()
	if _, err := f.tryStart(identityv1.Provider_PROVIDER_GITHUB, newDevice(t)); err == nil {
		t.Fatal("a full node started a sign-in")
	}
	if slices.Contains(f.ps.Calls(), "POST /github/device") {
		t.Fatal("GitHub was asked for a code that would be dropped")
	}
}

// A GitHub that stops answering ends the sign-in with provider_unavailable, not state_expired.
func TestDeviceTimeoutIsUnavailable(t *testing.T) {
	t.Parallel()
	f := deviceFix(t)
	cfg := f.svc.SignIn.Base[provider.NameGitHub]
	stop := make(chan struct{})
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-stop })) // never answers
	t.Cleanup(hang.Close)
	t.Cleanup(func() { close(stop) }) // runs first: lets the handler go so Close returns
	cfg.HTTP = &http.Client{Timeout: 300 * time.Millisecond}
	cfg.Endpoints.Token = hang.URL
	f.svc.SignIn.Base[provider.NameGitHub] = cfg
	s := f.start(t, identityv1.Provider_PROVIDER_GITHUB, newDevice(t))
	if ev := f.watch(t, s.resp.GetSignInId(), identityv1.WatchSignInResponse_STATE_REFUSED); ev.GetReason() != reasonUnavailable {
		t.Fatalf("reason = %q, want %q", ev.GetReason(), reasonUnavailable)
	}
}
