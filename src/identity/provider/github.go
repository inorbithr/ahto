package provider

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/oauth2"

	"github.com/inorbithr/ahto/src/forge"
)

// GitHub's real addresses.
const (
	githubAuth     = "https://github.com/login/oauth/authorize"
	githubExchange = "https://github.com/login/oauth/access_token"
	githubDevice   = "https://github.com/login/device/code"
)

// githubScopes: the profile, the email list, and organisation membership for the rules.
var githubScopes = []string{"read:user", "user:email", "read:org"}

// GitHub is OAuth 2.0, not OpenID Connect: there is no ID token to verify. The proof is the
// exchange (the code, the client secret and the PKCE verifier go to GitHub over TLS), and
// only then GET /user with the token it returns. The subject is the numeric id.
type GitHub struct {
	cfg Config
	ep  Endpoints
}

// NewGitHub is the GitHub provider for cfg.
func NewGitHub(cfg Config) *GitHub {
	return &GitHub{cfg: cfg, ep: Endpoints{
		Auth:   base(cfg.Endpoints.Auth, githubAuth),
		Token:  base(cfg.Endpoints.Token, githubExchange),
		Device: base(cfg.Endpoints.Device, githubDevice),
		API:    base(cfg.Endpoints.API, forge.GitHubAPI),
	}}
}

// Name is "github".
func (*GitHub) Name() string { return NameGitHub }

func (g *GitHub) oauth(redirectURI string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:     g.cfg.ClientID,
		ClientSecret: g.cfg.ClientSecret.Reveal(),
		Endpoint:     oauth2.Endpoint{AuthURL: g.ep.Auth, TokenURL: g.ep.Token, DeviceAuthURL: g.ep.Device, AuthStyle: oauth2.AuthStyleInParams},
		RedirectURL:  redirectURI,
		Scopes:       githubScopes,
	}
}

// Start is the authorization address. GitHub has no nonce; the state and the PKCE challenge
// tie the callback to this sign-in.
func (g *GitHub) Start(p StartParams) (string, error) {
	if err := p.validate(); err != nil {
		return "", err
	}
	return g.oauth(p.RedirectURI).AuthCodeURL(p.State,
		oauth2.SetAuthURLParam("code_challenge", p.Challenge),
		oauth2.SetAuthURLParam("code_challenge_method", "S256"),
	), nil
}

type ghUser struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
}

type ghEmail struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}

// get is forge.GetJSON on the API root with the token, through the pinned client.
func (g *GitHub) get(ctx context.Context, path string, tok forge.Secret, v any) error {
	_, err := forge.GetJSON(ctx, g.cfg.client(), g.ep.API+path, tok.Reveal(), v)
	return err
}

// Exchange trades the code for an access token, then reads the account. Only a verified
// primary email counts; an account without one is refused.
func (g *GitHub) Exchange(ctx context.Context, p ExchangeParams) (*Identity, error) {
	secrets := []string{p.Code, p.Verifier, g.cfg.ClientSecret.Reveal()}
	if p.Code == "" || p.Verifier == "" {
		return nil, fail(NameGitHub, ErrExchange, "the code or verifier is missing")
	}
	exCtx := context.WithValue(ctx, oauth2.HTTPClient, g.cfg.client())
	tok, err := g.oauth(p.RedirectURI).Exchange(exCtx, p.Code, oauth2.VerifierOption(p.Verifier))
	if err != nil {
		return nil, fail(NameGitHub, ErrExchange, retrieveReason(err), secrets...)
	}
	if tok.AccessToken == "" {
		return nil, fail(NameGitHub, ErrExchange, "the answer has no access token")
	}
	return g.account(ctx, tok.AccessToken, secrets)
}

// account reads the person behind an access token (from the code flow or the device flow):
// GET /user and /user/emails. Only a verified primary email counts. secrets are masked in an
// error, as is the token.
func (g *GitHub) account(ctx context.Context, token string, secrets []string) (*Identity, error) {
	access := forge.Secret(token)
	secrets = append(secrets, token)
	var u ghUser
	if err := g.get(ctx, "/user", access, &u); err != nil {
		return nil, fail(NameGitHub, ErrAccount, "GET /user: "+err.Error(), secrets...)
	}
	if u.ID <= 0 {
		return nil, fail(NameGitHub, ErrAccount, "GET /user has no id")
	}
	emails, err := g.emails(ctx, access)
	if err != nil {
		return nil, fail(NameGitHub, ErrAccount, "GET /user/emails: "+err.Error(), secrets...)
	}
	for _, e := range emails {
		if e.Primary {
			if !e.Verified || e.Email == "" {
				return nil, fail(NameGitHub, ErrEmailUnverified, "the primary email is not verified")
			}
			return &Identity{
				Provider: NameGitHub, Subject: strconv.FormatInt(u.ID, 10), Label: u.Login, Login: u.Login,
				Email: e.Email, EmailVerified: true, Token: access,
			}, nil
		}
	}
	return nil, fail(NameGitHub, ErrEmailUnverified, "the account has no primary email")
}

// maxEmailPages bounds the paging of GET /user/emails: 100 a page, so 1000 addresses.
const maxEmailPages = 10

// emails reads every page of GET /user/emails (30 a page by default, so the primary may be on
// a later one), following the Link header, which must stay on the API root.
func (g *GitHub) emails(ctx context.Context, tok forge.Secret) ([]ghEmail, error) {
	var all []ghEmail
	next := g.ep.API + "/user/emails?per_page=100"
	for range maxEmailPages {
		var page []ghEmail
		var err error
		if next, err = forge.GetJSON(ctx, g.cfg.client(), next, tok.Reveal(), &page); err != nil {
			return nil, err
		}
		all = append(all, page...)
		if next == "" {
			return all, nil
		}
		if !strings.HasPrefix(next, g.ep.API+"/") {
			return nil, errors.New("the next page is not on the API host")
		}
	}
	return nil, errors.New("too many pages")
}

// orgName is what GitHub allows in an organisation name; anything else never reaches a path.
var orgName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

// Check is RFC 0059 4.6 for GitHub. GET /user with the token: 401 is Lost. Then
// GET /user/{id}: a 404 is Gone, but one 404 is never enough (an outsider can make GitHub
// answer 404 for a live account by reporting it), so it is not Final unless the
// organisation check, when a rule requires one, says the person is not a member. 403, 429,
// 5xx and a network error are Unknown. A membership that is gone is Gone for that rule,
// with the same two looks.
func (g *GitHub) Check(ctx context.Context, gr Grant) Outcome {
	unknown := Outcome{Verdict: Unknown, Reason: "provider_unavailable"}
	var u ghUser
	if err := g.get(ctx, "/user", gr.Token, &u); err != nil {
		if se, ok := errors.AsType[*forge.StatusError](err); ok && se.Code == http.StatusUnauthorized {
			return Outcome{Verdict: Lost, Reason: "token_401"}
		}
		return unknown
	}
	if strconv.FormatInt(u.ID, 10) != gr.Subject {
		return Outcome{Verdict: Lost, Reason: "token_for_another_account"}
	}
	err := g.get(ctx, "/user/"+url.PathEscape(gr.Subject), gr.Token, &ghUser{})
	account404 := errors.Is(err, forge.ErrNotFound)
	if err != nil && !account404 {
		return unknown
	}
	if gr.Org == "" {
		if account404 {
			return Outcome{Verdict: Gone, Reason: "account_404"}
		}
		return Outcome{Verdict: OK}
	}
	member, ok := g.member(ctx, gr, u.Login)
	switch {
	case !ok:
		return unknown
	case account404 && !member:
		return Outcome{Verdict: Gone, Final: true, Reason: "account_404_and_not_org_member"}
	case account404:
		return Outcome{Verdict: Gone, Reason: "account_404"}
	case !member:
		return Outcome{Verdict: Gone, Reason: "org_membership"}
	}
	return Outcome{Verdict: OK}
}

// member is GET /orgs/{org}/memberships/{login}: a member when it answers state active, not
// one on a 404 or any other state; ok is false when the answer settles nothing.
func (g *GitHub) member(ctx context.Context, gr Grant, login string) (member, ok bool) {
	if !orgName.MatchString(gr.Org) || login == "" {
		return false, false
	}
	var m struct {
		State string `json:"state"`
	}
	err := g.get(ctx, "/orgs/"+url.PathEscape(gr.Org)+"/memberships/"+url.PathEscape(login), gr.Token, &m)
	switch {
	case errors.Is(err, forge.ErrNotFound):
		return false, true
	case err != nil:
		return false, false
	}
	return m.State == "active", true
}
