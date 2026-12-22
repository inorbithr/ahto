// Package providertest is a fake Google and GitHub in one HTTP server, for the tests of
// src/identity/provider and of whatever is built on it (the gateway's sign-in, the checker).
// It plays the browser's step too: Authorize reads the authorization address a provider's
// Start made, checks it, and hands back the code. It checks what the real providers check:
// the client id and secret, the redirect address, the PKCE verifier against the challenge,
// and a code that works once. Its tokens are marked CANARY so a test can search every error
// for a leaked one.
package providertest

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/identity/provider"
)

// What the fake knows; a test reads these to build its Config.
const (
	ClientID     = "client-123.apps.example"
	ClientSecret = "CANARY-client-secret-0001" //nolint:gosec // G101: a test canary, not a credential
	RefreshToken = "CANARY-refresh-token-0002"
	AccessToken  = "CANARY-access-token-0003"
	// DeviceCode is the GitHub device code, a secret that must never leave the gateway; DeviceUserCode is what the person types.
	DeviceCode     = "CANARY-device-code-0004"
	DeviceUserCode = "WDJB-MJHT"
	keyID          = "fake-key-1"
)

// State is what the fake answers. A test changes it with Server.Update before the call.
type State struct {
	// Google's ID token.
	Sub           string
	Email         string
	EmailVerified bool
	// VerifiedAsString sends email_verified as the text "true" or "false".
	VerifiedAsString bool
	HD               string
	Issuer           string
	Audience         string
	Expires          time.Time
	// Nonce, when not nil, replaces the nonce the sign-in asked for.
	Nonce *string
	// ForgedSignature signs the token with a key that is not in the published key set.
	ForgedSignature bool
	// Alg replaces RS256 in the header ("none", "HS256").
	Alg string
	// NoIDToken leaves the id_token out of the token answer.
	NoIDToken bool
	// RefreshStatus and RefreshError make the refresh grant fail: 400 with invalid_grant, or 403, 429, 500.
	RefreshStatus int
	RefreshError  string

	// GitHub.
	UserID int64
	Login  string
	Emails []Email
	// EmailsPerPage caps the page of GET /user/emails (0 is 100); the next page is in a Link header.
	EmailsPerPage int
	// KeysPad pads the JWKS answer with this many bytes of space (a key set that is too long).
	KeysPad int
	// UserStatus answers GET /user with this status when set (401, 403, 500).
	UserStatus int
	// PublicStatus answers GET /user/{id} with this status when set (404, 403, 429, 500).
	PublicStatus int
	// Orgs maps an organisation to the membership state the fake answers ("active", "pending");
	// an organisation not in the map answers 404.
	Orgs map[string]string
	// DevicePolls is what the device token endpoint answers to each poll in turn: an OAuth error code
	// ("authorization_pending", "slow_down", "access_denied", "expired_token"), or "" for the access
	// token. Past its end every poll succeeds.
	DevicePolls []string
	// DeviceInterval is the interval in seconds the device answer asks for (0 is 1); DeviceExpiresIn is its expires_in (0 is 900).
	DeviceInterval, DeviceExpiresIn int
	// OrgStatus answers the membership call with this status when set.
	OrgStatus int
	// RateLimited adds X-RateLimit-Remaining: 0 to a 403 or 429 answer.
	RateLimited bool
	// RedirectUserTo makes GET /user answer 302 to this address.
	RedirectUserTo string
}

// Email is one row of GET /user/emails.
type Email struct {
	Email    string `json:"email"`
	Primary  bool   `json:"primary"`
	Verified bool   `json:"verified"`
}

// Server is the fake. Embedded is the httptest server.
type Server struct {
	*httptest.Server

	mu    sync.Mutex
	st    State
	def   State
	codes map[string]grant // code -> what the browser step recorded
	calls []string
	key   *rsa.PrivateKey
	other *rsa.PrivateKey
}

type grant struct {
	challenge, redirect, nonce, scope string
	used                              bool
}

// New starts the fake with a person who passes every check; close it with t's cleanup.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{codes: map[string]grant{}}
	var err error
	if s.key, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	if s.other, err = rsa.GenerateKey(rand.Reader, 2048); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/certs", s.certs)
	mux.HandleFunc("/google/token", s.googleToken)
	mux.HandleFunc("/github/token", s.githubToken)
	mux.HandleFunc("/github/device", s.githubDevice)
	mux.HandleFunc("/api/user", s.user)
	mux.HandleFunc("/api/user/emails", s.emails)
	mux.HandleFunc("/api/user/{id}", s.publicUser)
	mux.HandleFunc("/api/orgs/{org}/memberships/{login}", s.membership)
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	s.st = State{
		Sub: "112233445566778899", Email: "ana@corp.example", EmailVerified: true, HD: "corp.example",
		Issuer: s.URL, Audience: ClientID, Expires: time.Now().Add(time.Hour),
		UserID: 4242, Login: "ana-dev",
		Emails: []Email{{Email: "ana@corp.example", Primary: true, Verified: true}, {Email: "ana@old.example", Verified: true}},
		Orgs:   map[string]string{"corp": "active"},
	}
	s.def = s.st
	return s
}

// Reset puts every answer back to the person who passes every check.
func (s *Server) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.st = s.def
}

// Update changes the fake's answers.
func (s *Server) Update(f func(*State)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.st)
}

func (s *Server) state() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st
	st.Orgs = map[string]string{}
	for k, v := range s.st.Orgs {
		st.Orgs[k] = v
	}
	return st
}

// Calls is every request the fake saw, as "METHOD path".
func (s *Server) Calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.calls...)
}

func (s *Server) note(r *http.Request) {
	s.mu.Lock()
	s.calls = append(s.calls, r.Method+" "+r.URL.Path)
	s.mu.Unlock()
}

// GoogleConfig is the provider.Config that talks to this fake as Google.
func (s *Server) GoogleConfig() provider.Config {
	return provider.Config{
		ClientID: ClientID, ClientSecret: ClientSecret, HTTP: s.Client(),
		Endpoints: provider.Endpoints{Auth: s.URL + "/google/auth", Token: s.URL + "/google/token", Keys: s.URL + "/certs", Issuer: s.URL},
	}
}

// GitHubConfig is the provider.Config that talks to this fake as GitHub.
func (s *Server) GitHubConfig() provider.Config {
	return provider.Config{
		ClientID: ClientID, ClientSecret: ClientSecret, HTTP: s.Client(),
		Endpoints: provider.Endpoints{Auth: s.URL + "/github/auth", Token: s.URL + "/github/token", API: s.URL + "/api", Device: s.URL + "/github/device"},
	}
}

// Authorize is the browser: it reads the authorization address, checks what a provider
// checks of it, and returns the code the browser would carry back to the redirect address.
func (s *Server) Authorize(authURL string) (code string, err error) {
	u, err := url.Parse(authURL)
	if err != nil {
		return "", err
	}
	q := u.Query()
	switch {
	case q.Get("client_id") != ClientID:
		return "", fmt.Errorf("unknown client_id")
	case q.Get("response_type") != "code":
		return "", fmt.Errorf("response_type is not code")
	case q.Get("code_challenge_method") != "S256" || len(q.Get("code_challenge")) != 43:
		return "", fmt.Errorf("no PKCE S256 challenge")
	case q.Get("state") == "" || q.Get("redirect_uri") == "":
		return "", fmt.Errorf("no state or redirect_uri")
	}
	code = "CANARY-code-" + provider.Random(12)
	s.mu.Lock()
	s.codes[code] = grant{challenge: q.Get("code_challenge"), redirect: q.Get("redirect_uri"), nonce: q.Get("nonce"), scope: q.Get("scope")}
	s.mu.Unlock()
	return code, nil
}

// Scope is the scope the browser step saw for code.
func (s *Server) Scope(code string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.codes[code].scope
}

// redeem checks the token request like a provider and spends the code.
func (s *Server) redeem(r *http.Request) (grant, string) {
	if r.Method != http.MethodPost {
		return grant{}, "invalid_request"
	}
	_ = r.ParseForm()
	f := r.PostForm
	if f.Get("client_id") != ClientID || f.Get("client_secret") != ClientSecret {
		return grant{}, "invalid_client"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.codes[f.Get("code")]
	switch {
	case !ok || g.used:
		return grant{}, "invalid_grant"
	case g.redirect != f.Get("redirect_uri"):
		return grant{}, "redirect_uri_mismatch"
	case !provider.ChallengeMatches(f.Get("code_verifier"), g.challenge):
		return grant{}, "invalid_grant"
	}
	g.used = true
	s.codes[f.Get("code")] = g
	return g, ""
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) googleToken(w http.ResponseWriter, r *http.Request) {
	s.note(r)
	st := s.state()
	_ = r.ParseForm()
	if r.PostForm.Get("grant_type") == "refresh_token" {
		s.refresh(w, r, st)
		return
	}
	g, bad := s.redeem(r)
	if bad != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": bad, "error_description": "echo " + r.PostForm.Get("code")})
		return
	}
	nonce := g.nonce
	if st.Nonce != nil {
		nonce = *st.Nonce
	}
	out := map[string]any{"access_token": AccessToken, "refresh_token": RefreshToken, "token_type": "Bearer", "expires_in": 3600}
	if !st.NoIDToken {
		out["id_token"] = s.idToken(st, nonce)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request, st State) {
	if st.RefreshStatus != 0 {
		writeJSON(w, st.RefreshStatus, map[string]string{"error": st.RefreshError})
		return
	}
	if r.PostForm.Get("refresh_token") != RefreshToken {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"access_token": AccessToken, "token_type": "Bearer", "expires_in": 3600})
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

// idToken is a JWT made by hand: RS256 over header.payload.
func (s *Server) idToken(st State, nonce string) string {
	alg := st.Alg
	if alg == "" {
		alg = "RS256"
	}
	hdr, _ := json.Marshal(map[string]string{"alg": alg, "kid": keyID, "typ": "JWT"})
	claims := map[string]any{
		"iss": st.Issuer, "aud": st.Audience, "sub": st.Sub, "exp": st.Expires.Unix(), "iat": time.Now().Unix(),
		"nonce": nonce, "email": st.Email, "email_verified": st.EmailVerified,
	}
	if st.VerifiedAsString {
		claims["email_verified"] = strconv.FormatBool(st.EmailVerified)
	}
	if st.HD != "" {
		claims["hd"] = st.HD
	}
	pl, _ := json.Marshal(claims)
	signing := b64(hdr) + "." + b64(pl)
	if alg == "none" {
		return signing + "."
	}
	key := s.key
	if st.ForgedSignature {
		key = s.other
	}
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		panic(err)
	}
	return signing + "." + b64(sig)
}

func (s *Server) certs(w http.ResponseWriter, r *http.Request) {
	s.note(r)
	pub := s.key.PublicKey
	w.Header().Set("Content-Type", "application/json")
	for n := s.state().KeysPad; n > 0; n -= 1024 {
		_, _ = w.Write([]byte(strings.Repeat(" ", min(n, 1024))))
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "alg": "RS256", "use": "sig", "kid": keyID,
		"n": b64(pub.N.Bytes()), "e": b64(big.NewInt(int64(pub.E)).Bytes()),
	}}})
}

// githubDevice is POST /login/device/code: GitHub's device authorization, for the client id alone.
func (s *Server) githubDevice(w http.ResponseWriter, r *http.Request) {
	s.note(r)
	_ = r.ParseForm()
	if r.PostForm.Get("client_id") != ClientID || r.PostForm.Get("client_secret") != "" {
		writeJSON(w, http.StatusOK, map[string]string{"error": "incorrect_client_credentials"})
		return
	}
	st := s.state()
	interval, expires := max(st.DeviceInterval, 1), st.DeviceExpiresIn
	if expires == 0 {
		expires = 900
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_code": DeviceCode, "user_code": DeviceUserCode, "verification_uri": "https://github.com/login/device",
		"expires_in": expires, "interval": interval,
	})
}

// deviceToken answers one poll of the device grant from State.DevicePolls.
func (s *Server) deviceToken(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	var next string
	if len(s.st.DevicePolls) > 0 {
		next, s.st.DevicePolls = s.st.DevicePolls[0], s.st.DevicePolls[1:]
	}
	s.mu.Unlock()
	switch {
	case r.PostForm.Get("client_id") != ClientID, r.PostForm.Get("device_code") != DeviceCode, r.PostForm.Get("client_secret") != "":
		writeJSON(w, http.StatusOK, map[string]string{"error": "incorrect_device_code"})
	case next != "":
		writeJSON(w, http.StatusOK, map[string]string{"error": next, "error_description": "echo " + DeviceCode})
	default:
		writeJSON(w, http.StatusOK, map[string]string{"access_token": AccessToken, "token_type": "bearer", "scope": "read:user,user:email,read:org"})
	}
}

func (s *Server) githubToken(w http.ResponseWriter, r *http.Request) {
	s.note(r)
	if r.ParseForm() == nil && r.PostForm.Get("grant_type") == "urn:ietf:params:oauth:grant-type:device_code" {
		s.deviceToken(w, r)
		return
	}
	if _, bad := s.redeem(r); bad != "" {
		writeJSON(w, http.StatusOK, map[string]string{"error": bad, "error_description": "echo " + r.PostForm.Get("code")})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"access_token": AccessToken, "token_type": "bearer", "scope": "read:user,user:email,read:org"})
}

// authed checks the bearer token and the GitHub headers; it answers the failure itself.
func (s *Server) authed(w http.ResponseWriter, r *http.Request) bool {
	s.note(r)
	if r.Header.Get("Authorization") != "Bearer "+AccessToken {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
		return false
	}
	return true
}

// fault answers a configured status, if one is set.
func fault(w http.ResponseWriter, st State, status int) bool {
	if status == 0 {
		return false
	}
	if st.RateLimited {
		w.Header().Set("X-RateLimit-Remaining", "0")
	}
	writeJSON(w, status, map[string]string{"message": "fault"})
	return true
}

func (s *Server) user(w http.ResponseWriter, r *http.Request) {
	if !s.authed(w, r) {
		return
	}
	st := s.state()
	if st.RedirectUserTo != "" {
		http.Redirect(w, r, st.RedirectUserTo, http.StatusFound)
		return
	}
	if fault(w, st, st.UserStatus) {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": st.UserID, "login": st.Login})
}

func (s *Server) emails(w http.ResponseWriter, r *http.Request) {
	if !s.authed(w, r) {
		return
	}
	st := s.state()
	size := st.EmailsPerPage
	if size <= 0 {
		size = 100
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	lo, hi := min((page-1)*size, len(st.Emails)), min(page*size, len(st.Emails))
	if hi < len(st.Emails) {
		w.Header().Set("Link", fmt.Sprintf(`<http://%s/api/user/emails?per_page=100&page=%d>; rel="next"`, r.Host, page+1))
	}
	writeJSON(w, http.StatusOK, st.Emails[lo:hi])
}

func (s *Server) publicUser(w http.ResponseWriter, r *http.Request) {
	if !s.authed(w, r) {
		return
	}
	st := s.state()
	if fault(w, st, st.PublicStatus) {
		return
	}
	if r.PathValue("id") != strconv.FormatInt(st.UserID, 10) {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": st.UserID, "login": st.Login})
}

func (s *Server) membership(w http.ResponseWriter, r *http.Request) {
	if !s.authed(w, r) {
		return
	}
	st := s.state()
	if fault(w, st, st.OrgStatus) {
		return
	}
	state, ok := st.Orgs[r.PathValue("org")]
	if !ok || !strings.EqualFold(r.PathValue("login"), st.Login) {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"state": state})
}
