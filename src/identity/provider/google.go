package provider

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	"github.com/inorbithr/ahto/src/forge"
)

// Google's real addresses (https://accounts.google.com/.well-known/openid-configuration).
const (
	googleAuth     = "https://accounts.google.com/o/oauth2/v2/auth"
	googleExchange = "https://oauth2.googleapis.com/token"
	googleKeys     = "https://www.googleapis.com/oauth2/v3/certs"
	googleIssuer   = "https://accounts.google.com"
)

// maxKeysBody caps the key set Google's endpoint may answer with (the real one is about 1 KiB).
const maxKeysBody = 1 << 20

// capBodies is c with every answer cut at max bytes: a longer one reads as a broken document.
func capBodies(c *http.Client, max int64) *http.Client {
	n := *c
	base := n.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	n.Transport = capTransport{base, max}
	return &n
}

type capTransport struct {
	http.RoundTripper
	max int64
}

func (t capTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if err == nil {
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.LimitReader(resp.Body, t.max), resp.Body}
	}
	return resp, err
}

// Google is OpenID Connect with the authorization code and PKCE. Identity is proven by the
// ID token: its signature against Google's published keys (RS256 only), iss, aud (our client
// id), exp, the nonce this sign-in made, and email_verified.
type Google struct {
	cfg      Config
	ep       Endpoints
	verifier *oidc.IDTokenVerifier
}

// NewGoogle is the Google provider for cfg. The keys are fetched when a token is first
// checked and kept by the verifier; the request goes through cfg's client.
func NewGoogle(cfg Config) *Google {
	g := &Google{cfg: cfg, ep: Endpoints{
		Auth:   base(cfg.Endpoints.Auth, googleAuth),
		Token:  base(cfg.Endpoints.Token, googleExchange),
		Keys:   base(cfg.Endpoints.Keys, googleKeys),
		Issuer: base(cfg.Endpoints.Issuer, googleIssuer),
	}}
	// The key set outlives one request, so it takes a context that is not one caller's (its
	// fetches are bounded by the client's timeout).
	keys := oidc.NewRemoteKeySet(oidc.ClientContext(context.Background(), capBodies(cfg.client(), maxKeysBody)), g.ep.Keys)
	// go-oidc checks neither azp nor iat. That is enough for Google: its tokens carry one
	// audience (our client id), so azp adds nothing, and exp bounds the token's life.
	g.verifier = oidc.NewVerifier(g.ep.Issuer, keys, &oidc.Config{
		ClientID:             cfg.ClientID,
		SupportedSigningAlgs: []string{oidc.RS256},
		Now:                  cfg.now,
	})
	return g
}

// Name is "google".
func (*Google) Name() string { return NameGoogle }

func (g *Google) oauth(redirectURI string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     g.cfg.ClientID,
		ClientSecret: g.cfg.ClientSecret.Reveal(),
		Endpoint:     oauth2.Endpoint{AuthURL: g.ep.Auth, TokenURL: g.ep.Token, AuthStyle: oauth2.AuthStyleInParams},
		RedirectURL:  redirectURI,
		Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
	}
}

// Start is the authorization address. access_type=offline with prompt=consent asks for the
// refresh token the hourly check uses.
func (g *Google) Start(p StartParams) (string, error) {
	if err := p.validate(); err != nil {
		return "", err
	}
	if p.Nonce == "" {
		return "", fmt.Errorf("%w: no nonce", ErrStart)
	}
	return g.oauth(p.RedirectURI).AuthCodeURL(p.State,
		oauth2.SetAuthURLParam("nonce", p.Nonce),
		oauth2.SetAuthURLParam("code_challenge", p.Challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
		oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("prompt", "consent"),
	), nil
}

// flexBool reads the bool Google sends as true or, in some flows, as "true".
type flexBool bool

func (b *flexBool) UnmarshalJSON(d []byte) error {
	switch string(d) {
	case "true", `"true"`:
		*b = true
	case "false", `"false"`, "null":
		*b = false
	default:
		return errors.New("not a bool")
	}
	return nil
}

// Exchange trades the code (with the PKCE verifier) for tokens, then verifies the ID token.
func (g *Google) Exchange(ctx context.Context, p ExchangeParams) (*Identity, error) {
	secrets := []string{p.Code, p.Verifier, g.cfg.ClientSecret.Reveal(), p.Nonce}
	if p.Code == "" || p.Verifier == "" || p.Nonce == "" {
		return nil, fail(NameGoogle, ErrExchange, "the code, verifier or nonce is missing")
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, g.cfg.client())
	tok, err := g.oauth(p.RedirectURI).Exchange(ctx, p.Code, oauth2.VerifierOption(p.Verifier))
	if err != nil {
		return nil, fail(NameGoogle, ErrExchange, retrieveReason(err), secrets...)
	}
	raw, _ := tok.Extra("id_token").(string)
	if raw == "" {
		return nil, fail(NameGoogle, ErrIDToken, "the answer has no ID token")
	}
	secrets = append(secrets, raw, tok.AccessToken, tok.RefreshToken)
	idt, err := g.verifier.Verify(oidc.ClientContext(ctx, g.cfg.client()), raw)
	if err != nil {
		return nil, fail(NameGoogle, ErrIDToken, err.Error(), secrets...)
	}
	if subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(p.Nonce)) != 1 {
		return nil, fail(NameGoogle, ErrNonce, "")
	}
	var c struct {
		Email         string   `json:"email"`
		EmailVerified flexBool `json:"email_verified"`
		HD            string   `json:"hd"`
	}
	if err := idt.Claims(&c); err != nil {
		return nil, fail(NameGoogle, ErrIDToken, "the claims cannot be read")
	}
	if idt.Subject == "" {
		return nil, fail(NameGoogle, ErrAccount, "the token has no subject")
	}
	if !bool(c.EmailVerified) || c.Email == "" {
		return nil, fail(NameGoogle, ErrEmailUnverified, "")
	}
	return &Identity{
		Provider: NameGoogle, Subject: idt.Subject, Label: c.Email,
		Email: c.Email, EmailVerified: true, HostedDomain: c.HD,
		Token: forge.Secret(tok.RefreshToken),
	}, nil
}

// Check refreshes the token. invalid_grant is Lost: a person who revoked the app looks the
// same as a suspended account, and only the Directory API (a later step) tells them apart.
// 403, 429 and anything else that is not an answer is Unknown.
func (g *Google) Check(ctx context.Context, gr Grant) Outcome {
	if gr.Token == "" {
		return Outcome{Verdict: Lost, Reason: "no_token"}
	}
	ctx = context.WithValue(ctx, oauth2.HTTPClient, g.cfg.client())
	_, err := g.oauth("").TokenSource(ctx, &oauth2.Token{RefreshToken: gr.Token.Reveal()}).Token()
	if err == nil {
		return Outcome{Verdict: OK}
	}
	if re, ok := errors.AsType[*oauth2.RetrieveError](err); ok && re.ErrorCode == "invalid_grant" {
		return Outcome{Verdict: Lost, Reason: "invalid_grant"}
	}
	return Outcome{Verdict: Unknown, Reason: "provider_unavailable"}
}

// retrieveReason is the OAuth error code of a failed token request, if there is a clean one.
// The rest of oauth2's error holds the response body, so it is dropped.
func retrieveReason(err error) string {
	if re, ok := errors.AsType[*oauth2.RetrieveError](err); ok {
		return reasonWord(re.ErrorCode)
	}
	return ""
}
