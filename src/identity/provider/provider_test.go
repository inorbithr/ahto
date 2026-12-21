package provider_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/identity/provider"
	"github.com/inorbithr/ahto/src/identity/provider/providertest"
)

const redirectURI = "http://127.0.0.1:8088/signin/callback"

// canaries are every secret the fake hands out; none may appear in an error.
var canaries = []string{providertest.ClientSecret, providertest.RefreshToken, providertest.AccessToken, "CANARY"}

// signIn runs Start, the browser and Exchange for p, and returns Exchange's answer and the
// nonce it was made with.
func signIn(t *testing.T, fake *providertest.Server, p provider.Provider) (*provider.Identity, error) {
	t.Helper()
	verifier, nonce := provider.Verifier(), provider.Random(16)
	authURL, err := p.Start(provider.StartParams{RedirectURI: redirectURI, State: provider.Random(16), Nonce: nonce, Challenge: provider.Challenge(verifier)})
	if err != nil {
		t.Fatal(err)
	}
	code, err := fake.Authorize(authURL)
	if err != nil {
		t.Fatal(err)
	}
	return p.Exchange(context.Background(), provider.ExchangeParams{Code: code, Verifier: verifier, RedirectURI: redirectURI, Nonce: nonce})
}

func noLeak(t *testing.T, err error) {
	t.Helper()
	for _, c := range canaries {
		if strings.Contains(err.Error(), c) {
			t.Errorf("the error holds a secret (%s): %v", c, err)
		}
	}
}

func TestPKCE(t *testing.T) {
	// RFC 7636, appendix B.
	if got := provider.Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Errorf("the S256 challenge of the RFC's verifier is %s", got)
	}
	v := provider.Verifier()
	if len(v) != 43 || strings.ContainsAny(v, "+/=") {
		t.Errorf("verifier %q is not 43 base64url characters", v)
	}
	sum := sha256.Sum256([]byte(v))
	if provider.Challenge(v) != base64.RawURLEncoding.EncodeToString(sum[:]) {
		t.Error("the challenge is not base64url(SHA-256(verifier))")
	}
	if !provider.ChallengeMatches(v, provider.Challenge(v)) || provider.ChallengeMatches(v, provider.Challenge(provider.Verifier())) {
		t.Error("ChallengeMatches does not tell the right verifier from another")
	}
	if r1, r2 := provider.Random(16), provider.Random(16); provider.Verifier() == v || r1 == r2 {
		t.Error("the random values repeat")
	}
}

func TestStartBuildsTheAuthorizationAddress(t *testing.T) {
	fake := providertest.New(t)
	ch := provider.Challenge(provider.Verifier())
	g, err := provider.NewGoogle(fake.GoogleConfig()).Start(provider.StartParams{RedirectURI: redirectURI, State: "st", Nonce: "no", Challenge: ch})
	if err != nil {
		t.Fatal(err)
	}
	q := mustQuery(t, g)
	for k, want := range map[string]string{"client_id": providertest.ClientID, "response_type": "code", "state": "st", "nonce": "no", "code_challenge": ch,
		"code_challenge_method": "S256", "redirect_uri": redirectURI, "scope": "openid email profile", "access_type": "offline", "prompt": "consent"} {
		if q.Get(k) != want {
			t.Errorf("google %s = %q, want %q", k, q.Get(k), want)
		}
	}
	if strings.Contains(g, providertest.ClientSecret) {
		t.Error("the client secret is in the authorization address")
	}
	h, err := provider.NewGitHub(fake.GitHubConfig()).Start(provider.StartParams{RedirectURI: redirectURI, State: "st", Challenge: ch})
	if err != nil {
		t.Fatal(err)
	}
	q = mustQuery(t, h)
	if q.Get("scope") != "read:user user:email read:org" || q.Get("code_challenge_method") != "S256" || q.Get("state") != "st" || q.Has("nonce") {
		t.Errorf("github query = %v", q)
	}
}

func mustQuery(t *testing.T, s string) url.Values {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func TestStartRefusesWhatItCannotBuildFrom(t *testing.T) {
	fake := providertest.New(t)
	ch := provider.Challenge(provider.Verifier())
	for name, p := range map[string]provider.StartParams{
		"no state":        {RedirectURI: redirectURI, Nonce: "n", Challenge: ch},
		"no redirect":     {State: "s", Nonce: "n", Challenge: ch},
		"a file redirect": {RedirectURI: "file:///etc/passwd", State: "s", Nonce: "n", Challenge: ch},
		"no challenge":    {RedirectURI: redirectURI, State: "s", Nonce: "n"},
		"plain challenge": {RedirectURI: redirectURI, State: "s", Nonce: "n", Challenge: "short"},
		"google no nonce": {RedirectURI: redirectURI, State: "s", Challenge: ch},
	} {
		if _, err := provider.NewGoogle(fake.GoogleConfig()).Start(p); !errors.Is(err, provider.ErrStart) {
			t.Errorf("google, %s: err = %v", name, err)
		}
	}
	if _, err := provider.NewGitHub(fake.GitHubConfig()).Start(provider.StartParams{RedirectURI: redirectURI, Challenge: ch}); !errors.Is(err, provider.ErrStart) {
		t.Errorf("github, no state: err = %v", err)
	}
}

func TestGoogleSignIn(t *testing.T) {
	fake := providertest.New(t)
	g := provider.NewGoogle(fake.GoogleConfig())
	id, err := signIn(t, fake, g)
	if err != nil {
		t.Fatal(err)
	}
	if id.Provider != "google" || id.Subject != "112233445566778899" || id.Email != "ana@corp.example" || !id.EmailVerified || id.HostedDomain != "corp.example" {
		t.Errorf("identity = %+v", id)
	}
	if id.Token.Reveal() != providertest.RefreshToken || strings.Contains(fmt.Sprintf("%v %+v %#v", id.Token, id, id), "CANARY") {
		t.Errorf("the refresh token is not kept, or it prints: %v", fmt.Sprintf("%+v", id))
	}
	if !id.InDomain("other.example", "CORP.example") {
		t.Error("the domain rule did not match an account with a matching hd")
	}
	if id.InDomain("other.example") || id.InDomain() || id.InDomain("") {
		t.Error("the domain rule matched a domain that is not the account's")
	}
}

func TestGoogleChecksOfTheIDToken(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	other := "another-nonce"
	for name, c := range map[string]struct {
		set  func(*providertest.State)
		want error
		in   string // what the error says, so each check fails for its own reason
	}{
		"a forged signature":       {func(s *providertest.State) { s.ForgedSignature = true }, provider.ErrIDToken, "verify"},
		"a wrong audience":         {func(s *providertest.State) { s.Audience = "someone-elses-client" }, provider.ErrIDToken, "expected audience"},
		"a wrong issuer":           {func(s *providertest.State) { s.Issuer = "https://evil.example" }, provider.ErrIDToken, "different provider"},
		"an expired token":         {func(s *providertest.State) { s.Expires = past }, provider.ErrIDToken, "expired"},
		"alg none":                 {func(s *providertest.State) { s.Alg = "none" }, provider.ErrIDToken, "signature algorithm"},
		"alg HS256":                {func(s *providertest.State) { s.Alg = "HS256" }, provider.ErrIDToken, "signature algorithm"},
		"no id token":              {func(s *providertest.State) { s.NoIDToken = true }, provider.ErrIDToken, "no ID token"},
		"a nonce mismatch":         {func(s *providertest.State) { s.Nonce = &other }, provider.ErrNonce, ""},
		"email_verified false":     {func(s *providertest.State) { s.EmailVerified = false }, provider.ErrEmailUnverified, ""},
		"email_verified \"false\"": {func(s *providertest.State) { s.EmailVerified, s.VerifiedAsString = false, true }, provider.ErrEmailUnverified, ""},
		"no email":                 {func(s *providertest.State) { s.Email = "" }, provider.ErrEmailUnverified, ""},
		"no subject":               {func(s *providertest.State) { s.Sub = "" }, provider.ErrAccount, ""},
	} {
		t.Run(name, func(t *testing.T) {
			fake := providertest.New(t)
			fake.Update(c.set)
			id, err := signIn(t, fake, provider.NewGoogle(fake.GoogleConfig()))
			if !errors.Is(err, c.want) || id != nil || !strings.Contains(err.Error(), c.in) {
				t.Fatalf("id = %v, err = %v, want %v saying %q", id, err, c.want, c.in)
			}
			noLeak(t, err)
		})
	}
}

func TestGoogleEmailVerifiedAsText(t *testing.T) {
	fake := providertest.New(t)
	fake.Update(func(s *providertest.State) { s.VerifiedAsString = true })
	if _, err := signIn(t, fake, provider.NewGoogle(fake.GoogleConfig())); err != nil {
		t.Fatalf("email_verified sent as \"true\": %v", err)
	}
}

// A domain rule matches only when hd is there: a personal account, or a consumer account on
// a company address, never matches, whatever its email says.
func TestGoogleHostedDomainOnlyWhenPresent(t *testing.T) {
	fake := providertest.New(t)
	fake.Update(func(s *providertest.State) { s.HD = ""; s.Email = "ana@corp.example" })
	id, err := signIn(t, fake, provider.NewGoogle(fake.GoogleConfig()))
	if err != nil {
		t.Fatal(err)
	}
	if id.HostedDomain != "" || id.InDomain("corp.example") {
		t.Errorf("an account with no hd matched the domain rule: %+v", id)
	}
	fake.Update(func(s *providertest.State) { s.HD = "evil.example"; s.Email = "ana@corp.example" })
	id, err = signIn(t, fake, provider.NewGoogle(fake.GoogleConfig()))
	if err != nil || id.InDomain("corp.example") || !id.InDomain("evil.example") {
		t.Errorf("hd, not the email's domain, decides: %+v, %v", id, err)
	}
	if (*provider.Identity)(nil).InDomain("corp.example") || (&provider.Identity{HostedDomain: "corp.example"}).InDomain("corp.example") {
		t.Error("a nil identity, or an unverified email, matched")
	}
}

func TestExchangeNeedsTheVerifierAndTheCodeWorksOnce(t *testing.T) {
	fake := providertest.New(t)
	g := provider.NewGoogle(fake.GoogleConfig())
	verifier, nonce := provider.Verifier(), provider.Random(8)
	url, err := g.Start(provider.StartParams{RedirectURI: redirectURI, State: "s", Nonce: nonce, Challenge: provider.Challenge(verifier)})
	if err != nil {
		t.Fatal(err)
	}
	code, _ := fake.Authorize(url)
	ctx := context.Background()
	// A code with another verifier (a code lifted from the browser) is useless.
	_, err = g.Exchange(ctx, provider.ExchangeParams{Code: code, Verifier: provider.Verifier(), RedirectURI: redirectURI, Nonce: nonce})
	if !errors.Is(err, provider.ErrExchange) {
		t.Fatalf("a wrong verifier: %v", err)
	}
	noLeak(t, err)
	// The failed try spent nothing, but the right one works exactly once.
	p := provider.ExchangeParams{Code: code, Verifier: verifier, RedirectURI: redirectURI, Nonce: nonce}
	if _, err := g.Exchange(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Exchange(ctx, p); !errors.Is(err, provider.ErrExchange) {
		t.Errorf("a code used twice: %v", err)
	}
	// A wrong client secret, and missing pieces, are refused before anything leaves.
	bad := fake.GoogleConfig()
	bad.ClientSecret = "CANARY-wrong-secret"
	code, _ = fake.Authorize(url)
	_, err = provider.NewGoogle(bad).Exchange(ctx, provider.ExchangeParams{Code: code, Verifier: verifier, RedirectURI: redirectURI, Nonce: nonce})
	if !errors.Is(err, provider.ErrExchange) || strings.Contains(err.Error(), "CANARY") {
		t.Errorf("a wrong client secret: %v", err)
	}
	for _, p := range []provider.ExchangeParams{{Verifier: verifier, Nonce: nonce}, {Code: code, Nonce: nonce}, {Code: code, Verifier: verifier}} {
		if _, err := g.Exchange(ctx, p); !errors.Is(err, provider.ErrExchange) {
			t.Errorf("Exchange(%+v) = %v", p, err)
		}
	}
}

func TestGoogleCheck(t *testing.T) {
	fake := providertest.New(t)
	g := provider.NewGoogle(fake.GoogleConfig())
	ctx := context.Background()
	grant := provider.Grant{Subject: "112233445566778899", Token: providertest.RefreshToken}
	if o := g.Check(ctx, grant); o.Verdict != provider.OK {
		t.Errorf("a live account: %+v", o)
	}
	if o := g.Check(ctx, provider.Grant{Subject: "x", Token: "CANARY-revoked"}); o.Verdict != provider.Lost || o.Reason != "invalid_grant" {
		t.Errorf("a refresh token Google no longer knows: %+v", o)
	}
	if o := g.Check(ctx, provider.Grant{Subject: "x"}); o.Verdict != provider.Lost {
		t.Errorf("no stored token: %+v", o)
	}
	for _, status := range []int{http.StatusForbidden, http.StatusTooManyRequests, http.StatusInternalServerError} {
		fake.Update(func(s *providertest.State) { s.RefreshStatus, s.RefreshError = status, "rate_limit" })
		if o := g.Check(ctx, grant); o.Verdict != provider.Unknown {
			t.Errorf("status %d: %+v", status, o)
		}
	}
	fake.Update(func(s *providertest.State) { s.RefreshStatus, s.RefreshError = 400, "invalid_grant" })
	if o := g.Check(ctx, grant); o.Verdict != provider.Lost {
		t.Errorf("invalid_grant: %+v", o)
	}
	dead := fake.GoogleConfig()
	fake.Close()
	if o := provider.NewGoogle(dead).Check(ctx, grant); o.Verdict != provider.Unknown {
		t.Errorf("a provider that is down: %+v", o)
	}
}

func TestGitHubSignIn(t *testing.T) {
	fake := providertest.New(t)
	gh := provider.NewGitHub(fake.GitHubConfig())
	id, err := signIn(t, fake, gh)
	if err != nil {
		t.Fatal(err)
	}
	if id.Provider != "github" || id.Subject != "4242" || id.Login != "ana-dev" || id.Email != "ana@corp.example" || !id.EmailVerified || id.HostedDomain != "" {
		t.Errorf("identity = %+v", id)
	}
	if id.Token.Reveal() != providertest.AccessToken || strings.Contains(fmt.Sprintf("%v %+v %#v %s", id.Token, id, id, id.Token), "CANARY") {
		t.Error("the access token is not kept, or it prints")
	}
	// A rename changes the login, never the subject.
	fake.Update(func(s *providertest.State) { s.Login = "ana-renamed" })
	again, err := signIn(t, fake, gh)
	if err != nil || again.Subject != id.Subject || again.Login != "ana-renamed" {
		t.Errorf("after a rename: %+v, %v", again, err)
	}
	if id.InDomain("corp.example") {
		t.Error("a GitHub account matched a Google domain rule")
	}
}

func TestGitHubVerifiedPrimaryEmailOnly(t *testing.T) {
	for name, emails := range map[string][]providertest.Email{
		"an unverified primary":                {{Email: "ana@corp.example", Primary: true}, {Email: "ana@old.example", Verified: true}},
		"a verified email that is not primary": {{Email: "ana@old.example", Verified: true}},
		"no emails":                            nil,
	} {
		t.Run(name, func(t *testing.T) {
			fake := providertest.New(t)
			fake.Update(func(s *providertest.State) { s.Emails = emails })
			id, err := signIn(t, fake, provider.NewGitHub(fake.GitHubConfig()))
			if !errors.Is(err, provider.ErrEmailUnverified) || id != nil {
				t.Fatalf("id = %v, err = %v", id, err)
			}
			noLeak(t, err)
		})
	}
}

// GET /user/emails is paged: a verified primary on a later page is found.
func TestGitHubEmailsArePaged(t *testing.T) {
	fake := providertest.New(t)
	fake.Update(func(s *providertest.State) {
		s.EmailsPerPage = 1
		s.Emails = []providertest.Email{{Email: "a@old.example", Verified: true}, {Email: "b@old.example", Verified: true}, {Email: "ana@corp.example", Primary: true, Verified: true}}
	})
	id, err := signIn(t, fake, provider.NewGitHub(fake.GitHubConfig()))
	if err != nil || id.Email != "ana@corp.example" {
		t.Fatalf("the primary on page 3: %+v, %v", id, err)
	}
	pages := 0
	for _, c := range fake.Calls() {
		if c == "GET /api/user/emails" {
			pages++
		}
	}
	if pages != 3 {
		t.Errorf("emails asked %d times, want 3", pages)
	}
	// An unverified primary on a later page is still refused.
	fake.Update(func(s *providertest.State) { s.Emails[2].Verified = false })
	if _, err := signIn(t, fake, provider.NewGitHub(fake.GitHubConfig())); !errors.Is(err, provider.ErrEmailUnverified) {
		t.Errorf("an unverified primary on page 3: %v", err)
	}
}

func TestGitHubRefusesAnUnusableAccount(t *testing.T) {
	fake := providertest.New(t)
	gh := provider.NewGitHub(fake.GitHubConfig())
	fake.Update(func(s *providertest.State) { s.UserID = 0 })
	if _, err := signIn(t, fake, gh); !errors.Is(err, provider.ErrAccount) {
		t.Errorf("no id: %v", err)
	}
	fake.Update(func(s *providertest.State) { s.UserID, s.UserStatus = 4242, http.StatusInternalServerError })
	if _, err := signIn(t, fake, gh); !errors.Is(err, provider.ErrAccount) {
		t.Errorf("GET /user failing: %v", err)
	}
	// A wrong code or verifier is the provider's refusal, with only its error word kept.
	fake.Update(func(s *providertest.State) { s.UserStatus = 0 })
	_, err := gh.Exchange(context.Background(), provider.ExchangeParams{Code: "CANARY-made-up", Verifier: provider.Verifier(), RedirectURI: redirectURI})
	if !errors.Is(err, provider.ErrExchange) || !strings.Contains(err.Error(), "invalid_grant") {
		t.Errorf("a made-up code: %v", err)
	}
	noLeak(t, err)
}

// GitHub never takes a token a client sends: the only path to an identity is a code.
func TestGitHubSendsTheSecretAndVerifierToTheTokenEndpoint(t *testing.T) {
	fake := providertest.New(t)
	if _, err := signIn(t, fake, provider.NewGitHub(fake.GitHubConfig())); err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /github/token", "GET /api/user", "GET /api/user/emails"}
	if got := fake.Calls(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v, want %v", got, want)
	}
}

func TestGitHubCheck(t *testing.T) {
	fake := providertest.New(t)
	gh := provider.NewGitHub(fake.GitHubConfig())
	ctx := context.Background()
	grant := provider.Grant{Subject: "4242", Token: providertest.AccessToken}
	for name, c := range map[string]struct {
		set  func(*providertest.State)
		g    provider.Grant
		want provider.Outcome
	}{
		"a live account":                  {func(*providertest.State) {}, grant, provider.Outcome{Verdict: provider.OK}},
		"a token GitHub refuses":          {func(*providertest.State) {}, provider.Grant{Subject: "4242", Token: "CANARY-dead"}, provider.Outcome{Verdict: provider.Lost, Reason: "token_401"}},
		"a token of another account":      {func(*providertest.State) {}, provider.Grant{Subject: "7", Token: providertest.AccessToken}, provider.Outcome{Verdict: provider.Lost, Reason: "token_for_another_account"}},
		"one 404 is Gone, not final":      {func(s *providertest.State) { s.PublicStatus = 404 }, grant, provider.Outcome{Verdict: provider.Gone, Reason: "account_404"}},
		"403 is Unknown":                  {func(s *providertest.State) { s.PublicStatus = 403 }, grant, provider.Outcome{Verdict: provider.Unknown, Reason: "provider_unavailable"}},
		"429 is Unknown":                  {func(s *providertest.State) { s.PublicStatus, s.RateLimited = 429, true }, grant, provider.Outcome{Verdict: provider.Unknown, Reason: "provider_unavailable"}},
		"a spent rate limit is Unknown":   {func(s *providertest.State) { s.PublicStatus, s.RateLimited = 403, true }, grant, provider.Outcome{Verdict: provider.Unknown, Reason: "provider_unavailable"}},
		"5xx is Unknown":                  {func(s *providertest.State) { s.PublicStatus = 502 }, grant, provider.Outcome{Verdict: provider.Unknown, Reason: "provider_unavailable"}},
		"5xx on /user is Unknown":         {func(s *providertest.State) { s.UserStatus = 500 }, grant, provider.Outcome{Verdict: provider.Unknown, Reason: "provider_unavailable"}},
		"403 on /user is Unknown":         {func(s *providertest.State) { s.UserStatus = 403 }, grant, provider.Outcome{Verdict: provider.Unknown, Reason: "provider_unavailable"}},
		"a member of the org":             {func(*providertest.State) {}, provider.Grant{Subject: "4242", Token: providertest.AccessToken, Org: "corp"}, provider.Outcome{Verdict: provider.OK}},
		"no longer in the org":            {func(s *providertest.State) { s.Orgs = nil }, provider.Grant{Subject: "4242", Token: providertest.AccessToken, Org: "corp"}, provider.Outcome{Verdict: provider.Gone, Reason: "org_membership"}},
		"an org membership still pending": {func(s *providertest.State) { s.Orgs = map[string]string{"corp": "pending"} }, provider.Grant{Subject: "4242", Token: providertest.AccessToken, Org: "corp"}, provider.Outcome{Verdict: provider.Gone, Reason: "org_membership"}},
		"the org answers 500":             {func(s *providertest.State) { s.OrgStatus = 500 }, provider.Grant{Subject: "4242", Token: providertest.AccessToken, Org: "corp"}, provider.Outcome{Verdict: provider.Unknown, Reason: "provider_unavailable"}},
		"a bad org name":                  {func(*providertest.State) {}, provider.Grant{Subject: "4242", Token: providertest.AccessToken, Org: "../x"}, provider.Outcome{Verdict: provider.Unknown, Reason: "provider_unavailable"}},
		"404 and the org agrees: final":   {func(s *providertest.State) { s.PublicStatus, s.Orgs = 404, nil }, provider.Grant{Subject: "4242", Token: providertest.AccessToken, Org: "corp"}, provider.Outcome{Verdict: provider.Gone, Final: true, Reason: "account_404_and_not_org_member"}},
		"404 but the org says member":     {func(s *providertest.State) { s.PublicStatus = 404 }, provider.Grant{Subject: "4242", Token: providertest.AccessToken, Org: "corp"}, provider.Outcome{Verdict: provider.Gone, Reason: "account_404"}},
	} {
		t.Run(name, func(t *testing.T) {
			fake.Reset()
			fake.Update(c.set)
			if got := gh.Check(ctx, c.g); got != c.want {
				t.Errorf("Check = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestTwoLook(t *testing.T) {
	first := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	r := provider.TwoLook{MinGap: time.Hour}
	if r.Confirms(first, first.Add(59*time.Minute)) || !r.Confirms(first, first.Add(time.Hour)) {
		t.Error("a second look confirms only after MinGap")
	}
	if (provider.TwoLook{}).Confirms(first, first.Add(5*time.Hour)) || !(provider.TwoLook{}).Confirms(first, first.Add(provider.DefaultGoneMinGap)) {
		t.Error("the zero rule is gone_min_gap, 6 hours")
	}
}

// A request never follows a redirect to another host: the token stays where it was sent.
func TestARedirectOffHostIsRefused(t *testing.T) {
	var hits atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "" {
			t.Error("the token went to another host")
		}
	}))
	defer elsewhere.Close()
	fake := providertest.New(t)
	fake.Update(func(s *providertest.State) { s.RedirectUserTo = elsewhere.URL + "/user" })
	_, err := signIn(t, fake, provider.NewGitHub(fake.GitHubConfig()))
	if !errors.Is(err, provider.ErrAccount) {
		t.Fatalf("err = %v", err)
	}
	noLeak(t, err)
	if o := provider.NewGitHub(fake.GitHubConfig()).Check(context.Background(), provider.Grant{Subject: "4242", Token: providertest.AccessToken}); o.Verdict != provider.Unknown {
		t.Errorf("a redirect on Check: %+v", o)
	}
	if hits.Load() != 0 {
		t.Errorf("the other host was asked %d times", hits.Load())
	}
}

// Secrets never reach an error text, whatever fails and wherever it fails.
func TestNoSecretInAnyError(t *testing.T) {
	fake := providertest.New(t)
	fake.Update(func(s *providertest.State) { s.ForgedSignature = true })
	for _, p := range []provider.Provider{provider.NewGoogle(fake.GoogleConfig()), provider.NewGitHub(fake.GitHubConfig())} {
		verifier, nonce := provider.Verifier(), provider.Random(8)
		u, _ := p.Start(provider.StartParams{RedirectURI: redirectURI, State: "s", Nonce: nonce, Challenge: provider.Challenge(verifier)})
		code, _ := fake.Authorize(u)
		// The provider echoes the code in its error description; the error must not.
		_, err := p.Exchange(context.Background(), provider.ExchangeParams{Code: code, Verifier: provider.Verifier(), RedirectURI: redirectURI, Nonce: nonce})
		if err == nil {
			t.Fatal("a wrong verifier was accepted")
		}
		noLeak(t, err)
		if strings.Contains(err.Error(), code) {
			t.Errorf("%s: the code is in the error: %v", p.Name(), err)
		}
	}
	_, err := signIn(t, fake, provider.NewGoogle(fake.GoogleConfig()))
	if err == nil {
		t.Fatal("a forged token was accepted")
	}
	noLeak(t, err)
}

func TestConfigPrintsNoSecret(t *testing.T) {
	fake := providertest.New(t)
	c := fake.GoogleConfig()
	for _, s := range []string{fmt.Sprintf("%v", c), fmt.Sprintf("%+v", c), fmt.Sprintf("%#v", c.ClientSecret)} {
		if strings.Contains(s, providertest.ClientSecret) {
			t.Errorf("config prints the secret: %s", s)
		}
	}
}

// A key set longer than the cap reads as broken: no key, so no token verifies.
func TestGoogleKeySetIsCapped(t *testing.T) {
	fake := providertest.New(t)
	fake.Update(func(s *providertest.State) { s.KeysPad = 2 << 20 })
	_, err := signIn(t, fake, provider.NewGoogle(fake.GoogleConfig()))
	if !errors.Is(err, provider.ErrIDToken) {
		t.Errorf("a 2 MiB key set: %v", err)
	}
}

// The device flow (RFC 8628): the start sends the client id and no secret and answers the four
// things a person needs; the poll waits out authorization_pending and slow_down (+5 seconds),
// then the account is read exactly as in the code flow, and the device code never appears in an
// error. Intervals are whole seconds, so these tests take real seconds and run in parallel.
func TestGitHubDeviceFlow(t *testing.T) {
	t.Parallel()
	fake := providertest.New(t)
	fake.Update(func(s *providertest.State) { s.DevicePolls = []string{"authorization_pending", "slow_down"} })
	gh := provider.NewGitHub(fake.GitHubConfig())
	d, err := gh.StartDevice(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if d.UserCode != providertest.DeviceUserCode || d.VerificationURI != "https://github.com/login/device" || d.Interval != time.Second || time.Until(d.Expiry) < 800*time.Second {
		t.Fatalf("device = %+v", d)
	}
	if strings.Contains(fmt.Sprintf("%v %+v %#v", d, d, d), "CANARY") {
		t.Error("the device code prints")
	}
	start := time.Now()
	id, err := gh.AwaitDevice(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	// pending after 1 s, slow_down after 2 s, then the interval is 6 s: success at about 8 s.
	if el := time.Since(start); el < 7*time.Second {
		t.Errorf("polled again after %v: slow_down did not add 5 seconds", el)
	}
	if id.Provider != "github" || id.Subject != "4242" || id.Email != "ana@corp.example" || !id.EmailVerified || id.Token.Reveal() != providertest.AccessToken {
		t.Errorf("identity = %+v", id)
	}
}

func TestGitHubDeviceEnds(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		polls []string
		want  error
	}{
		{"denied", []string{"access_denied"}, provider.ErrDeviceDenied},
		{"expired", []string{"expired_token"}, provider.ErrDeviceExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := providertest.New(t)
			fake.Update(func(s *providertest.State) { s.DevicePolls = tc.polls })
			gh := provider.NewGitHub(fake.GitHubConfig())
			d, err := gh.StartDevice(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			_, err = gh.AwaitDevice(t.Context(), d)
			if !errors.Is(err, tc.want) || strings.Contains(err.Error(), "CANARY") {
				t.Errorf("err = %v, want %v and no token", err, tc.want)
			}
		})
	}
	t.Run("the code runs out", func(t *testing.T) {
		t.Parallel()
		fake := providertest.New(t)
		fake.Update(func(s *providertest.State) {
			s.DevicePolls = []string{"authorization_pending", "authorization_pending", "authorization_pending"}
		})
		gh := provider.NewGitHub(fake.GitHubConfig())
		d, err := gh.StartDevice(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		d.Expiry = time.Now().Add(1500 * time.Millisecond)
		if _, err := gh.AwaitDevice(t.Context(), d); !errors.Is(err, provider.ErrDeviceExpired) {
			t.Errorf("err = %v, want expired", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		t.Parallel()
		fake := providertest.New(t)
		fake.Update(func(s *providertest.State) {
			s.DevicePolls = []string{"authorization_pending", "authorization_pending"}
		})
		gh := provider.NewGitHub(fake.GitHubConfig())
		d, _ := gh.StartDevice(t.Context())
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(300*time.Millisecond, cancel)
		if _, err := gh.AwaitDevice(ctx, d); !errors.Is(err, context.Canceled) {
			t.Errorf("err = %v, want cancelled", err)
		}
	})
}

// A device start with no client id, or one the provider refuses, fails without a secret in the text.
func TestGitHubDeviceStartRefused(t *testing.T) {
	t.Parallel()
	fake := providertest.New(t)
	cfg := fake.GitHubConfig()
	cfg.ClientID = "wrong"
	if _, err := provider.NewGitHub(cfg).StartDevice(t.Context()); !errors.Is(err, provider.ErrExchange) {
		t.Errorf("a wrong client id: %v", err)
	}
	cfg.ClientID = ""
	if _, err := provider.NewGitHub(cfg).StartDevice(t.Context()); !errors.Is(err, provider.ErrStart) {
		t.Errorf("no client id: %v", err)
	}
}

// A provider that hangs past the HTTP client's timeout is unreachable, never "expired"; a device
// answer with no interval gets RFC 8628's 5 seconds.
func TestGitHubDeviceTimeoutIsNotExpiry(t *testing.T) {
	t.Parallel()
	fake := providertest.New(t)
	stop := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/device") {
			_, _ = fmt.Fprint(w, `{"device_code":"dc","user_code":"AAAA-BBBB","verification_uri":"https://github.com/login/device","expires_in":900}`)
			return
		}
		select { // the token endpoint never answers
		case <-stop:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(stop); slow.Close() })
	cfg := fake.GitHubConfig()
	cfg.HTTP = &http.Client{Timeout: 200 * time.Millisecond}
	cfg.Endpoints.Device, cfg.Endpoints.Token = slow.URL+"/device", slow.URL+"/token"
	gh := provider.NewGitHub(cfg)
	d, err := gh.StartDevice(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if d.Interval != 5*time.Second {
		t.Errorf("interval = %v, want the RFC default of 5s", d.Interval)
	}
	d.Interval = time.Second
	_, err = gh.AwaitDevice(t.Context(), d)
	if !errors.Is(err, provider.ErrUnreachable) || errors.Is(err, provider.ErrDeviceExpired) {
		t.Errorf("err = %v, want unreachable and not expired", err)
	}
}
