// Package provider is the sign-in providers of atlas/rfc/0059: Google (OpenID Connect) and
// GitHub (OAuth 2.0) behind one interface, Start, Exchange and Check. It proves who a
// person is at the provider and says nothing about the network: the rules (which domain,
// which organisation, which role), the log entries and the gateway's callback are other
// steps. Nothing here is wired to a gateway yet.
//
// Three rules hold for everything in the package. A code, a verifier, a token or a client
// secret is never written to a log, an error or a command line: secrets are forge.Secret
// (prints ***), and every error text is built from a fixed reason plus a detail that went
// through src/internal/redact. A request follows a redirect on its own host only
// (src/internal/redirect). And the person is the provider's subject (Google's sub, GitHub's
// numeric id), never an email address or a login, which a provider can reassign.
package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/internal/redact"
	"github.com/inorbithr/ahto/src/internal/redirect"
)

// Names of the providers, as the rules and the log spell them.
const (
	NameGoogle = "google"
	NameGitHub = "github"
)

// Provider is one sign-in provider.
type Provider interface {
	// Name is NameGoogle or NameGitHub.
	Name() string
	// Start is the address the person's browser opens at the provider.
	Start(StartParams) (authorizationURL string, err error)
	// Exchange trades the code the browser brought back for the proven person. It checks
	// everything the provider lets it check (RFC 0059, 4.6) and refuses otherwise.
	Exchange(ctx context.Context, p ExchangeParams) (*Identity, error)
	// Check asks the provider whether the person is still there (the hourly check).
	Check(ctx context.Context, g Grant) Outcome
}

// StartParams is what the authority makes for one sign-in.
type StartParams struct {
	// RedirectURI is where the provider sends the browser back to, the gateway's own
	// /signin/callback. The allow list of it belongs to the caller.
	RedirectURI string
	// State is the unguessable value that ties the callback to this sign-in.
	State string
	// Nonce is made for Google's ID token; GitHub has none and ignores it.
	Nonce string
	// Challenge is the PKCE S256 challenge of the gateway's verifier (Challenge).
	Challenge string
}

// ExchangeParams is the callback's answer plus what the sign-in remembered.
type ExchangeParams struct {
	Code        string
	Verifier    string
	RedirectURI string
	// Nonce is the one Start was given; Google's ID token must carry it.
	Nonce string
}

// Identity is a person the provider proved.
type Identity struct {
	Provider string
	// Subject is the provider's own id for the account: Google's sub, GitHub's numeric id as
	// text. It is the only identity; the rest is for display and rules.
	Subject string
	// Label names the account for a person to recognise (the email, or the login).
	Label string
	// Email is the verified email; Exchange refuses an account without one.
	Email         string
	EmailVerified bool
	// HostedDomain is Google's hd claim, the Workspace domain; empty for any other account.
	HostedDomain string
	// Login is GitHub's login, which can be renamed, so it is never a key.
	Login string
	// Token is what Check needs later: Google's refresh token (empty if none was given),
	// GitHub's access token. It is a forge.Secret and prints ***.
	Token forge.Secret
}

// InDomain reports whether a domain rule of the network admits the account: only when
// Google sent an hd claim, it is one of domains, and the email is verified. An account with
// no hd (a personal one, or a consumer account on a company address) never matches, and the
// text after @ in the email is never read.
func (id *Identity) InDomain(domains ...string) bool {
	if id == nil || id.HostedDomain == "" || !id.EmailVerified {
		return false
	}
	for _, d := range domains {
		if d != "" && strings.EqualFold(d, id.HostedDomain) {
			return true
		}
	}
	return false
}

// Grant is what a check needs about one linked person.
type Grant struct {
	// Subject is the id Exchange returned.
	Subject string
	// Token is Identity.Token.
	Token forge.Secret
	// Org is a GitHub organisation a rule requires the person to belong to; empty for none.
	Org string
}

// Verdict is the answer of one check (RFC 0059, 4.3 and 4.6).
type Verdict int

const (
	// Unknown is a provider that did not answer (403, 429, 5xx, no network): nothing changes.
	Unknown Verdict = iota
	// OK is a person still there.
	OK
	// Lost is a token the provider no longer honours (a revoked app, GitHub's 401, Google's
	// invalid_grant): sessions end, keys stay, a person who signs in again is fine.
	Lost
	// Gone is an account (or a required membership) the provider says is not there.
	Gone
)

func (v Verdict) String() string {
	switch v {
	case OK:
		return "ok"
	case Lost:
		return "lost"
	case Gone:
		return "gone"
	}
	return "unknown"
}

// Outcome is one check's result.
type Outcome struct {
	Verdict Verdict
	// Final is for Gone: true when this look alone finishes the case. GitHub answers 404 for
	// an account that still exists when another person reports it, so one 404 only suspends
	// (Final false); it is final only when the organisation check agrees. A false Final waits
	// for a second look that TwoLook confirms.
	Final bool
	// Reason is a fixed word for the audit line, never provider text.
	Reason string
}

// DefaultGoneMinGap is the least time between the two looks of a GONE (RFC 0059 gone_min_gap).
const DefaultGoneMinGap = 6 * time.Hour

// TwoLook is the rule for a Gone that is not Final, as data for the checker: the first look
// suspends, a second look at least MinGap later finishes it.
type TwoLook struct{ MinGap time.Duration }

// Confirms reports whether a second Gone at second finishes a first one at first.
func (r TwoLook) Confirms(first, second time.Time) bool {
	gap := r.MinGap
	if gap <= 0 {
		gap = DefaultGoneMinGap
	}
	return second.Sub(first) >= gap
}

// Endpoints are a provider's addresses. A zero field is the real one; a test points them at
// providertest.
type Endpoints struct {
	// Auth and Token are the OAuth endpoints.
	Auth, Token string
	// Keys is Google's JWKS and Issuer the iss its tokens carry.
	Keys, Issuer string
	// API is GitHub's REST root.
	API string
	// Device is GitHub's device authorization endpoint (RFC 8628).
	Device string
}

// Config is one provider's settings. The client id is public and comes from the network's
// rules; the secret comes from identity.sso.<provider>.client_secret_file.
type Config struct {
	ClientID     string
	ClientSecret forge.Secret
	// HTTP is the client for every request, which follows a redirect on its own host only. Nil
	// is a client with a 20 second timeout.
	HTTP      *http.Client
	Endpoints Endpoints
	// Now is the clock, for a token's exp. Nil is time.Now.
	Now func() time.Time
}

func (c Config) client() *http.Client {
	h := c.HTTP
	if h == nil {
		h = &http.Client{Timeout: 20 * time.Second}
	}
	return redirect.Policy{}.Client(h)
}

func (c Config) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// The reasons an operation fails with; use errors.Is.
var (
	// ErrStart is a Start that was given nothing to build a sign-in from.
	ErrStart = errors.New("cannot start the sign-in")
	// ErrExchange is a code the provider did not accept, or an answer that was not usable.
	ErrExchange = errors.New("the provider refused the code")
	// ErrIDToken is an ID token that is missing or fails signature, issuer, audience or expiry.
	ErrIDToken = errors.New("the ID token is not valid")
	// ErrNonce is an ID token made for another sign-in.
	ErrNonce = errors.New("the ID token nonce does not match")
	// ErrEmailUnverified is an account with no verified (primary) email.
	ErrEmailUnverified = errors.New("the account has no verified email")
	// ErrUnreachable is a provider that did not answer in time (an HTTP timeout, a network error).
	ErrUnreachable = errors.New("the provider did not answer")
	// ErrDeviceDenied is a person who refused the device code at the provider.
	ErrDeviceDenied = errors.New("the person refused the sign-in at the provider")
	// ErrDeviceExpired is a device code that was not entered in time.
	ErrDeviceExpired = errors.New("the device code expired")
	// ErrAccount is an account answer with no usable id.
	ErrAccount = errors.New("the account answer is not usable")
)

// Error is a failure of one provider. Its text is the reason and a short detail that went
// through redact; it never holds a code, a verifier, a token, a secret or a response body.
type Error struct {
	Provider string
	Err      error
	Detail   string
}

func (e *Error) Error() string {
	s := e.Provider + ": " + e.Err.Error()
	if e.Detail != "" {
		s += ": " + e.Detail
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// fail makes an Error. detail is cleaned: every secret the caller holds is masked, then the
// text goes through redact.Text and is cut short.
func fail(provider string, err error, detail string, secrets ...string) error {
	detail = redact.Text(redact.Values(detail, secrets), 120)
	return &Error{Provider: provider, Err: err, Detail: detail}
}

// reasonWord keeps only a short OAuth error code ("invalid_grant") from an answer, so the
// provider's own prose, which could echo a code, never reaches an error.
func reasonWord(s string) string {
	if s == "" || len(s) > 40 {
		return ""
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && r != '_' {
			return ""
		}
	}
	return s
}

// base joins a provider endpoint, taking def when the override is empty.
func base(override, def string) string {
	if override != "" {
		return strings.TrimRight(override, "/")
	}
	return def
}

func (p StartParams) validate() error {
	u, err := url.Parse(p.RedirectURI)
	switch {
	case err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https"):
		return fmt.Errorf("%w: redirect_uri is not an http address", ErrStart)
	case p.State == "":
		return fmt.Errorf("%w: no state", ErrStart)
	case len(p.Challenge) != challengeLen:
		return fmt.Errorf("%w: the challenge is not a PKCE S256 challenge", ErrStart)
	}
	return nil
}
