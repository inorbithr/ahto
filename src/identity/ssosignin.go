package identity

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"strconv"
	"sync"
	"time"

	identityv1 "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/identity/provider"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Provider sign-in (atlas/rfc/0059, 4.1, build step 3). One person proves who they are once, at
// Google or GitHub, in a browser; the gateway on their machine holds the PKCE verifier and
// serves the browser's return address (ssocallback.go); the authority checks the provider's
// answer itself, never hands a provider token to a client, and binds the person's device key
// with log entries the identity service already knows (KindInvite, KindJoin, KindCredential)
// plus KindLink. Here the gateway and the authority are one process; a gateway that forwards to
// a remote authority is the same calls over a wire (a follow-up).

const (
	// signInLife is how long a started sign-in holds: the state, the begin nonce, the cookie.
	signInLife = 10 * time.Minute
	// bindLife is how long a binding token holds.
	bindLife = 5 * time.Minute
	// maxSignIns bounds the open sign-ins of one node.
	maxSignIns = 1024
	// maxBindTries is how many wrong keys a binding token takes before it is gone.
	maxBindTries = 5
	// provInviteLife is the life, in seconds, of the invite the authority makes for a newcomer.
	provInviteLife = 60
	// maxRequests bounds the newcomers waiting for an admin on one node (the pattern of the join
	// requests: past it a newcomer is refused with join_requests_full).
	maxRequests = 64
	// requestLife is how long a newcomer waits for an admin.
	requestLife = 24 * time.Hour
	// callbackPath is the path of the browser's return address on the gateway.
	callbackPath = "/signin/callback"
	// minCallbackPort is the lowest port an app's own listener may name.
	minCallbackPort = 1024
)

// signInRate bounds the starts and the binds of one node (RFC 0032's bucket): the gateway already
// limits each client address, and a backend sees none, so these two are the node's own cap.
var signInRate = protocol.Rate{PerSecond: 1, Burst: 20}

// inviteRate bounds the invite peeks and redemptions per client address on a node that is not public.
var inviteRate = protocol.Rate{PerSecond: 2, Burst: 40}

// The ErrorInfo reasons of a refused provider sign-in, as FinishProviderSignInResponse lists
// them. Each names a fault of the caller's own request or of the rules, and never another
// person.
const (
	reasonProviderNotEnabled = "provider_not_enabled"
	reasonDomainNotAllowed   = "domain_not_allowed"
	reasonOrgRequired        = "org_or_team_required"
	reasonEmailUnverified    = "email_not_verified"
	reasonPersonRemoved      = "person_removed"
	reasonPersonSuspended    = "person_suspended"
	reasonRoleNotAllowed     = "role_not_allowed"
	reasonStateUnknown       = "state_unknown"
	reasonStateExpired       = "state_expired"
	reasonCodeRefused        = "code_refused"
	reasonUnavailable        = "provider_unavailable"
	reasonSecretMissing      = "secret_missing"
	reasonCancelled          = "cancelled"
	reasonSuperseded         = "superseded" // a newer sign-in of the same account took its place on the admin's list
)

// SignInConfig is the node's settings for the provider sign-in. A nil one on the Service leaves the
// sign-in off: every start is refused with provider_not_enabled.
type SignInConfig struct {
	// Secrets is each provider's OAuth client secret by name (provider.NameGoogle, NameGitHub),
	// read by the caller from identity.sso.<provider>.client_secret_file. It is never logged.
	Secrets map[string]forge.Secret
	// ClientIDs is each provider's public client id when the network's rules name none: the
	// build's own app (BuiltInClientIDs) unless identity.sso.<provider>.client_id overrides it.
	ClientIDs map[string]string
	// Device makes GitHub sign in by a code even with a secret (identity.sso.github.device).
	// Without a GitHub secret it always does.
	Device bool
	// Seed is the seed of the node's delegated key; the sealing key of the provider store derives
	// from it (D12).
	Seed []byte
	// Port is the port this gateway listens on, for the loopback return address.
	Port int
	// Founding is the providers a network founded on this node turns on in its first rules, each
	// with its public client id (FoundSignIn). Empty: no founding rules are written.
	Founding []*identityv1.ProviderConfig
	// Base is each provider's HTTP client, endpoints and clock; the zero value is the real
	// provider. A test points it at providertest.
	Base map[string]provider.Config
}

// signIns is the pending list of the sign-in, in memory (atlas/rfc/0059, 4.1): a restart drops
// every one, and the person starts again.
type signIns struct {
	mu       sync.Mutex
	byState  map[string]*signIn
	byID     map[string]*signIn
	byBegin  map[string]*signIn
	binds    map[[32]byte]*binding
	requests map[string]*signInRequest
	limit    *protocol.Limiter
	store    *sealedStore
	storeErr error
	claim    sync.Mutex // one founder claim binds at a time: the "no account is linked yet" check and the link are one step
}

// signIn is one started sign-in. The gateway's half (verifier, completion key, begin nonce,
// cookie) and the authority's (state, nonce, device key hash) live in one record.
type signIn struct {
	id, state, nonce   string
	provider           string
	redirect, verifier string
	challenge          string
	begin, cookie      string // the begin nonce, and the cookie its visit set; "" until then
	begun, mobile      bool
	completion         [32]byte
	deviceKeyHash      [32]byte
	deviceLabel        string
	expires            time.Time
	codeSeen           bool
	ev                 *identityv1.WatchSignInResponse
	changed            chan struct{}
	authURL            string
	terminal           bool
	device             *provider.Device   // set for a sign-in by a code; the gateway polls the provider
	cancel             context.CancelFunc // stops that poll; nil for a browser sign-in
	pollCtx            context.Context    // the poll's context, done when it is stopped
	request            string             // the pending request's id, when an admin must decide
	bind               *binding           // what that request would bind
	founder            bool               // started on this machine for the browser: may claim the founder (founder_signs_in_first)
	cancelled          bool
}

// binding is what a BIND_DEVICE answer promised: the person, the roles, the subject hash, the
// provider token to keep and the key the app committed to.
type binding struct {
	person        string // "" for a newcomer
	provider      string
	subject       []byte // the 33-byte subject hash
	roles         p2p.RoleSet
	label         string
	token         forge.Secret
	deviceKeyHash [32]byte
	expires       time.Time
	tries         int
	founder       bool // the founder's claim: the person is the node's own, the account is not linked yet
}

// signInRequest is a newcomer an admin must admit (RFC 0059, 4.1); the admin's screen and the
// decision is the next step (DecideSignInRequest); decideRequest is the one function it calls.
type signInRequest struct {
	id          string
	provider    string
	accountLbl  string
	deviceLabel string
	roles       p2p.RoleSet
	created     time.Time
	expires     time.Time
	in          *signIn
}

func randText(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (g *signIns) init() {
	if g.byState == nil {
		g.byState, g.byID, g.byBegin = map[string]*signIn{}, map[string]*signIn{}, map[string]*signIn{}
		g.binds, g.requests = map[[32]byte]*binding{}, map[string]*signInRequest{}
	}
}

// sweep drops what has expired. The caller holds mu.
func (g *signIns) sweep(now time.Time) {
	for k, p := range g.byState {
		if now.After(p.expires) {
			g.drop(p)
			delete(g.byState, k)
		}
	}
	for k, p := range g.byID { // a finished sign-in stays watchable for a minute, to say how it ended
		if now.After(p.expires.Add(time.Minute)) {
			delete(g.byID, k)
		}
	}
	for k, b := range g.binds {
		if now.After(b.expires) {
			delete(g.binds, k)
		}
	}
	for k, r := range g.requests {
		if now.After(r.expires) {
			delete(g.requests, k)
		}
	}
}

// drop removes p from the indexes a callback and a begin visit use, and tells a watcher it
// ended; byID keeps it for the sweep, so a watch still hears how it ended. The caller deletes
// the byState key.
func (g *signIns) drop(p *signIn) {
	delete(g.byBegin, p.begin)
	p.stop()
	if !p.terminal {
		p.set(&identityv1.WatchSignInResponse{State: identityv1.WatchSignInResponse_STATE_EXPIRED, Reason: reasonStateExpired})
	}
}

// set makes ev the sign-in's current event and wakes its watchers. The caller holds mu.
func (p *signIn) set(ev *identityv1.WatchSignInResponse) {
	p.ev = ev
	switch ev.GetState() {
	case identityv1.WatchSignInResponse_STATE_BIND_DEVICE, identityv1.WatchSignInResponse_STATE_REFUSED, identityv1.WatchSignInResponse_STATE_EXPIRED:
		p.terminal = true
		p.stop()
	}
	close(p.changed)
	p.changed = make(chan struct{})
}

// stop ends the background poll of a sign-in by a code, if there is one.
func (p *signIn) stop() {
	if p.cancel != nil {
		p.cancel()
	}
}

// refuse is a refusal with a reason; the app learns the same on its watch.
func (p *signIn) refuse(reason, label string) {
	p.set(&identityv1.WatchSignInResponse{State: identityv1.WatchSignInResponse_STATE_REFUSED, Reason: reason, AccountLabel: label})
}

func providerName(p identityv1.Provider) string {
	switch p {
	case identityv1.Provider_PROVIDER_GOOGLE:
		return provider.NameGoogle
	case identityv1.Provider_PROVIDER_GITHUB:
		return provider.NameGitHub
	}
	return ""
}

// signInRules is the rules in force, nil when the log has none.
func (s *Service) signInRules() *identityv1.SignInRules {
	b := s.log.Snapshot().SignInRules()
	if len(b) == 0 {
		return nil
	}
	var r identityv1.SignInRules
	if proto.Unmarshal(b, &r) != nil {
		return nil
	}
	return &r
}

// configOf is the rules' entry for a provider, nil when the provider is not on.
func configOf(r *identityv1.SignInRules, name string) *identityv1.ProviderConfig {
	for _, c := range r.GetProviders() {
		if providerName(c.GetProvider()) == name {
			return c
		}
	}
	return nil
}

// enabled is the rules' entry for a provider when this node can sign people in with it: the
// rules turn it on, the node holds its client secret (GitHub on a Mac needs none: it signs in
// by a code), and the client id (the phone's, for mobile) is set. It is the one test behind providerOf and the sign-in capabilities.
func (s *Service) enabled(r *identityv1.SignInRules, name string, mobile bool) (*identityv1.ProviderConfig, bool) {
	c := configOf(r, name)
	if c == nil || s.SignIn == nil {
		return nil, false
	}
	if s.SignIn.Secrets[name] == "" && (name != provider.NameGitHub || mobile) { // GitHub on a Mac signs in by a code with no secret
		return nil, false
	}
	return c, s.clientID(c, name, mobile) != ""
}

// clientID is the rules' public client id (the phone's, for mobile), else the node's own: the
// built-in app of this build or the one identity.sso.<provider>.client_id names. The phone has
// no built-in app.
func (s *Service) clientID(c *identityv1.ProviderConfig, name string, mobile bool) string {
	if mobile {
		return c.GetMobileClientId()
	}
	if id := c.GetClientId(); id != "" {
		return id
	}
	return s.SignIn.ClientIDs[name]
}

// byCode is whether a sign-in with this provider is made by a code: GitHub with no client
// secret, or with identity.sso.github.device set.
func (s *Service) byCode(name string, mobile bool) bool {
	return !mobile && name == provider.NameGitHub && (s.SignIn.Secrets[name] == "" || s.SignIn.Device)
}

// providerOf builds the provider for one sign-in from the rules' client id and the node's
// secret. ok is false when the rules do not turn it on or the secret file was not set.
func (s *Service) providerOf(r *identityv1.SignInRules, name string, mobile bool) (provider.Provider, *identityv1.ProviderConfig, bool) {
	c, ok := s.enabled(r, name, mobile)
	if !ok {
		return nil, nil, false
	}
	cfg := s.SignIn.Base[name]
	cfg.ClientID, cfg.ClientSecret = s.clientID(c, name, mobile), s.SignIn.Secrets[name]
	switch name {
	case provider.NameGoogle:
		return provider.NewGoogle(cfg), c, true
	case provider.NameGitHub:
		return provider.NewGitHub(cfg), c, true
	}
	return nil, nil, false
}

// allowedRedirect is the allow list of the browser's return address (atlas/rfc/0059, section
// 8): the gateway's own loopback address with a port of 1024 or more and nothing else in the
// URL, or, for the phone, exactly the app link the rules name. Nothing a caller sent is echoed.
func allowedRedirect(uri string, mobile bool, c *identityv1.ProviderConfig) bool {
	if mobile {
		return c.GetMobileRedirectUri() != "" && uri == c.GetMobileRedirectUri()
	}
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "http" || u.Opaque != "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != callbackPath {
		return false
	}
	if u.Hostname() != "127.0.0.1" {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port >= minCallbackPort && port <= 65535 && u.Host == "127.0.0.1:"+strconv.Itoa(port)
}

// signInStore is the sealed store, opened on first use. An error is kept, so a sign-in is
// refused with secret_missing rather than made over a store that does not open.
func (s *Service) signInStore() (*sealedStore, error) {
	g := &s.sso
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.store != nil || g.storeErr != nil {
		return g.store, g.storeErr
	}
	if s.root == nil || s.SignIn == nil {
		g.storeErr = errors.New("no folder or seed for the provider store")
		return nil, g.storeErr
	}
	g.store, g.storeErr = openSealed(s.root, s.SignIn.Seed)
	return g.store, g.storeErr
}

func (s *Service) offProvider() error {
	return protocol.ReasonStatus(codes.FailedPrecondition, reasonProviderNotEnabled, "this network does not sign people in with that provider", nil)
}

// StartProviderSignIn starts a sign-in. It makes the PKCE verifier, the state and the nonce,
// remembers the device key's hash, and answers the address the browser opens and what the app
// watches. It is the only place the return address is made, and it is made here, never taken
// from a caller.
func (s *Service) StartProviderSignIn(ctx context.Context, req *identityv1.StartProviderSignInRequest) (*identityv1.StartProviderSignInResponse, error) {
	if !s.on() {
		return nil, errOff
	}
	name := providerName(req.GetProvider())
	switch {
	case name == "":
		return nil, status.Error(codes.InvalidArgument, "the provider is google or github")
	case req.GetRedirectUri() != "" || req.GetCodeChallenge() != "":
		return nil, status.Error(codes.InvalidArgument, "the return address and the PKCE challenge are made by the gateway, not sent by an app")
	case len(req.GetDeviceKeyHash()) != sha256.Size:
		return nil, status.Error(codes.InvalidArgument, "device_key_hash is the SHA-256 of the key the app will bind")
	case !p2p.Text(req.GetDeviceLabel(), maxName):
		return nil, status.Errorf(codes.InvalidArgument, "a device label is at most %d bytes of UTF-8 with no control characters", maxName)
	}
	caller := protocol.CallerOf(ctx)
	// First check, before any work and with nothing written: in the founding window a caller on this machine's socket without the write token is told to
	// send it, not started as an ordinary sign-in that would wait on an empty admin list.
	if !req.GetMobile() && s.signInRules().GetFounderSignsInFirst() && caller.LocalSocket() && !caller.Console() && !s.log.Snapshot().HasLinks() {
		return nil, protocol.ReasonStatus(codes.PermissionDenied, protocol.ReasonWriteToken, "the first sign-in on this node needs the gateway's write token in the Ahto-Write header (`ahto write-token` prints it)", nil)
	}
	now := s.now()
	if wait := s.sso.limit.Take("start", now); wait > 0 {
		return nil, status.Errorf(codes.ResourceExhausted, "too many sign-ins started; try again in %d seconds", int(wait.Seconds())+1)
	}
	r := s.signInRules()
	prov, cfg, ok := s.providerOf(r, name, req.GetMobile())
	if !ok {
		return nil, s.offProvider()
	}
	port := s.SignIn.Port
	if p, ok := hostPort(caller.ReachedAt()); ok { // the port the caller reached the gateway on, so a published port works from the host
		port = p
	}
	if p := int(req.GetCallbackPort()); p != 0 {
		if p < minCallbackPort || p > 65535 {
			return nil, status.Error(codes.InvalidArgument, "callback_port is 1024 to 65535")
		}
		port = p
	}
	redirect := "http://127.0.0.1:" + strconv.Itoa(port) + callbackPath
	if req.GetMobile() {
		redirect = cfg.GetMobileRedirectUri()
	}
	if !allowedRedirect(redirect, req.GetMobile(), cfg) {
		return nil, status.Error(codes.FailedPrecondition, "the return address is not one this gateway may use")
	}
	p := &signIn{
		id: randText(32), state: randText(32), nonce: randText(16), provider: name, redirect: redirect,
		verifier: provider.Verifier(), mobile: req.GetMobile(), deviceLabel: req.GetDeviceLabel(),
		expires: now.Add(signInLife), changed: make(chan struct{}),
		founder: !req.GetMobile() && caller.Console(), // only the node's own console (this machine's socket plus the write token) may claim the founder
	}
	p.challenge = provider.Challenge(p.verifier)
	copy(p.deviceKeyHash[:], req.GetDeviceKeyHash())
	_, _ = rand.Read(p.completion[:])
	if s.full(now) { // before the provider is asked for a code that would only be dropped
		return nil, status.Error(codes.ResourceExhausted, "too many sign-ins are open on this node")
	}
	resp := &identityv1.StartProviderSignInResponse{
		ExpiresAt: timestamppb.New(p.expires), SignInId: p.id, CompletionKey: p.completion[:],
	}
	var authURL string
	if df, ok := prov.(provider.DeviceFlow); ok && s.byCode(name, req.GetMobile()) {
		dev, err := df.StartDevice(ctx)
		if err != nil {
			return nil, status.Error(codes.Unavailable, "the provider did not give a code")
		}
		p.device = dev
		if dev.Expiry.Before(p.expires) && !dev.Expiry.IsZero() {
			p.expires = dev.Expiry
			resp.ExpiresAt = timestamppb.New(p.expires)
		}
		resp.Device = &identityv1.DeviceAuthorization{
			UserCode: dev.UserCode, VerificationUri: dev.VerificationURI,
			ExpiresIn: int32(max(0, time.Until(p.expires).Seconds())), Interval: int32(dev.Interval / time.Second),
		}
	} else {
		var err error
		if authURL, err = prov.Start(provider.StartParams{RedirectURI: redirect, State: p.state, Nonce: p.nonce, Challenge: p.challenge}); err != nil {
			return nil, status.Error(codes.Internal, "the provider's address was not made")
		}
	}
	switch {
	case p.device != nil:
	case req.GetMobile():
		resp.AuthorizationUrl = authURL // the phone opens the provider itself; its app link comes back
	default:
		p.authURL, p.begin = authURL, randText(16)
		resp.BeginUrl = "http://127.0.0.1:" + strconv.Itoa(port) + "/signin/begin/" + p.begin
	}
	g := &s.sso
	g.mu.Lock()
	defer g.mu.Unlock()
	g.init()
	g.sweep(now)
	if len(g.byState) >= maxSignIns {
		return nil, status.Error(codes.ResourceExhausted, "too many sign-ins are open on this node")
	}
	g.byState[p.state], g.byID[p.id] = p, p
	if p.begin != "" {
		g.byBegin[p.begin] = p
	}
	p.ev = &identityv1.WatchSignInResponse{State: identityv1.WatchSignInResponse_STATE_WAITING_BROWSER}
	if p.device != nil {
		p.codeSeen = true // no callback or finish may take this state: the poll below is the only way in
		p.pollCtx, p.cancel = context.WithDeadline(context.Background(), p.expires)
		go s.pollDevice(p.pollCtx, p, prov.(provider.DeviceFlow))
	}
	return resp, nil
}

// full is whether the node already holds its most open sign-ins (after the expired ones go).
func (s *Service) full(now time.Time) bool {
	g := &s.sso
	g.mu.Lock()
	defer g.mu.Unlock()
	g.init()
	g.sweep(now)
	return len(g.byState) >= maxSignIns
}

// pollDevice is the gateway's side of a sign-in by a code: it polls the provider until the
// person has typed the code, then runs the same rules as the code flow. It ends on denial,
// expiry or a cancel (the context). The provider's token stays in this goroutine's Identity.
func (s *Service) pollDevice(ctx context.Context, p *signIn, df provider.DeviceFlow) {
	defer p.stop()
	out := s.admit(ctx, p, func(ctx context.Context, _ provider.Provider) (*provider.Identity, error) {
		return df.AwaitDevice(ctx, p.device)
	})
	g := &s.sso
	g.mu.Lock()
	defer g.mu.Unlock()
	if p.terminal { // cancelled or expired while polling: it already said so
		return
	}
	if p.cancelled { // cancelled while the provider answered: what the exchange made is dropped, the watch keeps "cancelled"
		g.forget(out)
		return
	}
	s.settle(p, out)
}

// hostPort is the port of a loopback Host (the address a caller reached the gateway on), when it
// is one a return address may use. Any other host gives none: the return address stays on
// 127.0.0.1, and with a port the gateway's own.
func hostPort(host string) (int, bool) {
	h, ps, err := net.SplitHostPort(host)
	if err != nil {
		return 0, false
	}
	if ip := net.ParseIP(h); h != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return 0, false
	}
	p, err := strconv.Atoi(ps)
	return p, err == nil && p >= minCallbackPort && p <= 65535
}

// begun spends the begin nonce: the cookie value the browser must send back, and the
// provider's address it goes to. A second visit, an unknown nonce or an expired one has none.
func (s *Service) begun(nonce string) (cookie, authURL string, ok bool) {
	g := &s.sso
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.byBegin[nonce]
	if p == nil || p.begun || s.now().After(p.expires) {
		return "", "", false
	}
	p.begun, p.cookie = true, randText(16)
	delete(g.byBegin, nonce)
	return p.cookie, p.authURL, true
}

// completeSignIn is the one function behind the gateway's loopback route, CompleteSignIn and the
// phone's relayed frame (atlas/rfc/0059, 4.1). A browser's call holds the cookie the begin
// route set; any other must hold the completion key, and a wrong one leaves the state usable.
// It answers "" when the exchange goes on, which it does on its own goroutine: no caller waits
// for the provider.
func (s *Service) completeSignIn(state, code string, key []byte, cookie string, browser bool) string {
	g := &s.sso
	g.mu.Lock()
	p := g.byState[state]
	switch {
	case p == nil:
		g.mu.Unlock()
		return reasonStateUnknown
	case s.now().After(p.expires):
		g.drop(p)
		delete(g.byState, state)
		g.mu.Unlock()
		return reasonStateExpired
	case browser && (p.cookie == "" || subtle.ConstantTimeCompare([]byte(cookie), []byte(p.cookie)) != 1 || p.mobile),
		!browser && subtle.ConstantTimeCompare(key, p.completion[:]) != 1,
		p.codeSeen:
		g.mu.Unlock()
		return reasonStateUnknown
	}
	p.codeSeen = true
	p.set(&identityv1.WatchSignInResponse{State: identityv1.WatchSignInResponse_STATE_EXCHANGING})
	verifier := p.verifier
	g.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.finish(ctx, p, code, verifier)
	}()
	return ""
}

// CompleteSignIn is the browser's answer brought by an app that listens on the loopback itself,
// or by the phone's relayed frame (which the identity service gets as a function).
func (s *Service) CompleteSignIn(_ context.Context, req *identityv1.CompleteSignInRequest) (*identityv1.CompleteSignInResponse, error) {
	if !s.on() {
		return nil, errOff
	}
	if reason := s.completeSignIn(req.GetState(), req.GetCode(), req.GetCompletionKey(), "", false); reason != "" {
		return nil, protocol.ReasonStatus(codes.FailedPrecondition, reason, "the sign-in is not open", nil)
	}
	return &identityv1.CompleteSignInResponse{}, nil
}

// PhoneSignIn is the function the phone link calls with a phone's relayed answer.
func (s *Service) PhoneSignIn(state, code string, key []byte) string {
	if !s.on() {
		return reasonProviderNotEnabled
	}
	return s.completeSignIn(state, code, key, "", false)
}

// FinishProviderSignIn is the gateway handing the authority the code and the verifier. The state
// must be an open one whose code was not seen, and the verifier must be the one whose hash the
// start sent the provider. The answer is the outcome; the app's watch hears the same.
func (s *Service) FinishProviderSignIn(ctx context.Context, req *identityv1.FinishProviderSignInRequest) (*identityv1.FinishProviderSignInResponse, error) {
	if !s.on() {
		return nil, errOff
	}
	g := &s.sso
	g.mu.Lock()
	p := g.byState[req.GetState()]
	switch {
	case p == nil || p.codeSeen:
		g.mu.Unlock()
		return refused(reasonStateUnknown, ""), nil
	case s.now().After(p.expires):
		g.mu.Unlock()
		return refused(reasonStateExpired, ""), nil
	case !provider.ChallengeMatches(req.GetCodeVerifier(), p.challenge):
		g.mu.Unlock()
		return refused(reasonCodeRefused, ""), nil
	}
	p.codeSeen = true
	p.set(&identityv1.WatchSignInResponse{State: identityv1.WatchSignInResponse_STATE_EXCHANGING})
	g.mu.Unlock()
	return s.finish(ctx, p, req.GetCode(), req.GetCodeVerifier()), nil
}

func refused(reason, label string) *identityv1.FinishProviderSignInResponse {
	return &identityv1.FinishProviderSignInResponse{Outcome: identityv1.FinishProviderSignInResponse_OUTCOME_REFUSED, Reason: reason, AccountLabel: label}
}

// finish is the authority's part: it trades the code with the provider, applies the rules, and
// sets the sign-in's event. The state is spent by the caller; a failure here ends the sign-in.
func (s *Service) finish(ctx context.Context, p *signIn, code, verifier string) *identityv1.FinishProviderSignInResponse {
	out := s.exchange(ctx, p, code, verifier)
	g := &s.sso
	g.mu.Lock()
	defer g.mu.Unlock()
	if p.cancelled { // cancelled while the provider answered: what the exchange made is dropped, the watch keeps "cancelled"
		g.forget(out)
		return refused(reasonCancelled, out.GetAccountLabel())
	}
	s.settle(p, out)
	return out
}

// settle sets the sign-in's event from the outcome. The caller holds mu.
func (s *Service) settle(p *signIn, out *identityv1.FinishProviderSignInResponse) {
	switch out.Outcome {
	case identityv1.FinishProviderSignInResponse_OUTCOME_BIND_DEVICE:
		p.set(&identityv1.WatchSignInResponse{
			State: identityv1.WatchSignInResponse_STATE_BIND_DEVICE, BindingToken: out.BindingToken, BindingExpiresAt: out.BindingExpiresAt,
			AccountLabel: out.AccountLabel, PersonName: out.PersonName, Role: out.Role, NetworkName: out.NetworkName,
		})
	case identityv1.FinishProviderSignInResponse_OUTCOME_PENDING_APPROVAL:
		p.set(&identityv1.WatchSignInResponse{
			State: identityv1.WatchSignInResponse_STATE_PENDING_APPROVAL, RequestId: out.RequestId, AccountLabel: out.AccountLabel, NetworkName: out.NetworkName,
		})
	default:
		p.refuse(out.Reason, out.AccountLabel)
	}
}

// exchange is the work that waits for the provider: the code for the proven person, the
// rules, and the answer. It holds no lock while it waits.
func (s *Service) exchange(ctx context.Context, p *signIn, code, verifier string) *identityv1.FinishProviderSignInResponse {
	return s.admit(ctx, p, func(ctx context.Context, prov provider.Provider) (*provider.Identity, error) {
		return prov.Exchange(ctx, provider.ExchangeParams{Code: code, Verifier: verifier, RedirectURI: p.redirect, Nonce: p.nonce})
	})
}

// admit proves the person with prove (the code exchange, or the poll of a code typed at the
// provider) and applies the rules: the one path from a proven account to BIND_DEVICE, a pending
// request or a refusal.
func (s *Service) admit(ctx context.Context, p *signIn, prove func(context.Context, provider.Provider) (*provider.Identity, error)) *identityv1.FinishProviderSignInResponse {
	r := s.signInRules()
	prov, _, ok := s.providerOf(r, p.provider, p.mobile)
	if !ok {
		return refused(reasonProviderNotEnabled, "")
	}
	st, err := s.signInStore()
	if err != nil {
		return refused(reasonSecretMissing, "")
	}
	id, err := prove(ctx, prov)
	switch {
	case errors.Is(err, provider.ErrDeviceExpired), errors.Is(err, context.DeadlineExceeded) && p.device != nil && ctx.Err() != nil:
		return refused(reasonStateExpired, "") // only the pending sign-in's own end is an expiry; a provider timeout is provider_unavailable below
	case errors.Is(err, provider.ErrDeviceDenied):
		return refused(reasonCodeRefused, "")
	case errors.Is(err, context.Canceled):
		return refused(reasonStateUnknown, "")
	case errors.Is(err, provider.ErrEmailUnverified):
		return refused(reasonEmailUnverified, "")
	case errors.Is(err, provider.ErrExchange), errors.Is(err, provider.ErrIDToken), errors.Is(err, provider.ErrNonce), errors.Is(err, provider.ErrAccount):
		return refused(reasonCodeRefused, "")
	case err != nil:
		return refused(reasonUnavailable, "")
	}
	snap := s.log.Snapshot()
	ver, key, err := st.subjectKey(!snap.HasLinks())
	if err != nil {
		return refused(reasonSecretMissing, id.Label)
	}
	sub := subjectHash(ver, key, s.log.Network(), p.provider, id.Subject)
	person, state := snap.Subject(sub)
	switch state {
	case p2p.SubjectRemoved:
		return refused(reasonPersonRemoved, id.Label)
	case p2p.SubjectSuspended:
		return refused(reasonPersonSuspended, id.Label)
	}
	var roles p2p.RoleSet
	founder := false
	if owner, held, ok := s.founderClaim(p, r, person, snap); ok {
		person, roles, founder = owner, held, true // the first account on this machine is the founder's: no rule decides it
	} else if rr, reason := s.rolesFor(ctx, prov, r, id); reason != "" {
		return refused(reason, id.Label)
	} else {
		roles = rr
	}
	b := &binding{person: person, provider: p.provider, subject: sub, roles: roles, label: id.Label, token: id.Token, deviceKeyHash: p.deviceKeyHash, founder: founder}
	out := &identityv1.FinishProviderSignInResponse{AccountLabel: id.Label, NetworkName: s.Network, Role: rolePB(roles).String()}
	if person != "" {
		out.PersonName = s.personPB(person).GetDisplayName()
	}
	if person == "" && r.GetAdmitByHand() {
		return s.wait(p, b, out)
	}
	return s.offer(b, out)
}

// founderClaim is the founder's sign-in (founder_signs_in_first): the rules say the first account
// on this machine is the founder's, the sign-in was started from the node's console (this machine's
// socket with the gateway's write token, Caller.Console) for a browser, the account is
// linked to no one and no account is linked at all. It answers the founder, the node's own
// person, and the roles that person already holds, never more. bindPerson checks it again under
// the claim lock, so two sign-ins that both pass here cannot both link.
func (s *Service) founderClaim(p *signIn, r *identityv1.SignInRules, person string, snap *p2p.Snapshot) (string, p2p.RoleSet, bool) {
	if person != "" || !p.founder || !r.GetFounderSignsInFirst() || snap.HasLinks() {
		return "", 0, false
	}
	owner, roles, err := s.founder()
	return owner, roles, err == nil
}

// founder is the person of this node's own admin key and the roles it holds.
func (s *Service) founder() (string, p2p.RoleSet, error) {
	k, err := p2p.KeyV2(s.Key)
	if err != nil {
		return "", 0, status.Error(codes.FailedPrecondition, "this node's admin key is not usable")
	}
	g, ok := s.log.Snapshot().Credential(k)
	if !ok {
		return "", 0, status.Error(codes.FailedPrecondition, "this node's key is not a person of the network")
	}
	return g.Person, g.Roles, nil
}

// offer makes the binding token of b and answers BIND_DEVICE.
func (s *Service) offer(b *binding, out *identityv1.FinishProviderSignInResponse) *identityv1.FinishProviderSignInResponse {
	var tok [32]byte
	_, _ = rand.Read(tok[:])
	b.expires = s.now().Add(bindLife)
	g := &s.sso
	g.mu.Lock()
	g.init()
	g.binds[sha256.Sum256(tok[:])] = b
	g.mu.Unlock()
	out.Outcome = identityv1.FinishProviderSignInResponse_OUTCOME_BIND_DEVICE
	out.BindingToken = base64.RawURLEncoding.EncodeToString(tok[:])
	out.BindingExpiresAt = timestamppb.New(b.expires)
	return out
}

// wait puts a newcomer on the admin's pending list. The decision is the next step: until it is
// built the request waits its day and expires.
func (s *Service) wait(p *signIn, b *binding, out *identityv1.FinishProviderSignInResponse) *identityv1.FinishProviderSignInResponse {
	now := s.now()
	g := &s.sso
	g.mu.Lock()
	g.init()
	g.sweep(now)
	for id, old := range g.requests { // one pending request per account: a repeat replaces the earlier one
		if ob := old.in.bind; ob != nil && ob.provider == b.provider && bytes.Equal(ob.subject, b.subject) {
			delete(g.requests, id)
			old.in.request = ""
			old.in.refuse(reasonSuperseded, old.accountLbl)
		}
	}
	if len(g.requests) >= maxRequests {
		g.mu.Unlock()
		return refused(p2p.ReasonJoinRequestsFull, b.label)
	}
	req := &signInRequest{id: randText(16), provider: p.provider, accountLbl: b.label, deviceLabel: p.deviceLabel, roles: b.roles, created: now, expires: now.Add(requestLife), in: p}
	g.requests[req.id] = req
	p.request, p.bind = req.id, b
	g.mu.Unlock()
	out.Outcome = identityv1.FinishProviderSignInResponse_OUTCOME_PENDING_APPROVAL
	out.RequestId = req.id
	return out
}

// rolesFor applies the rules to the proven account: the roles it gets, or the reason it does not.
// A role that needs co-signing is never given here (RFC 0059, section 5, rule 5), whatever the
// rules say; the log refuses such rules as well.
func (s *Service) rolesFor(ctx context.Context, prov provider.Provider, r *identityv1.SignInRules, id *provider.Identity) (p2p.RoleSet, string) {
	var names []string
	switch id.Provider {
	case provider.NameGoogle:
		// No domain named and every newcomer waits for an admin: the admin's list is the rule.
		if (len(r.GetAllowedDomains()) > 0 || !r.GetAdmitByHand()) && !id.InDomain(r.GetAllowedDomains()...) {
			return 0, reasonDomainNotAllowed
		}
		names = r.GetDefaultGrants()
	case provider.NameGitHub:
		matched, unknown := false, false
		for _, o := range r.GetOrgRules() {
			if o.GetTeam() != "" { // team membership is the role sync of a later step; a rule that needs it never matches
				continue
			}
			switch prov.Check(ctx, provider.Grant{Subject: id.Subject, Token: id.Token, Org: o.GetOrg()}).Verdict {
			case provider.OK:
				matched, names = true, o.GetGrants()
			case provider.Unknown:
				unknown = true
			}
			if matched {
				break
			}
		}
		switch {
		case matched:
		case len(r.GetOrgRules()) == 0 && r.GetAdmitByHand(): // no organisation named: the admin's list is the rule
			names = r.GetDefaultGrants()
		case unknown:
			return 0, reasonUnavailable
		default:
			return 0, reasonOrgRequired
		}
		if len(names) == 0 {
			names = r.GetDefaultGrants()
		}
	}
	roles, err := grantBits(names)
	if err != nil || roles&RoleAdmin != 0 {
		return 0, reasonRoleNotAllowed
	}
	if roles == 0 {
		roles = RoleMember
	}
	return roles, ""
}

// forget drops what an outcome made: its binding token, or its request on the admin's list.
// The caller holds mu.
func (g *signIns) forget(out *identityv1.FinishProviderSignInResponse) {
	if raw, err := base64.RawURLEncoding.DecodeString(out.GetBindingToken()); err == nil {
		delete(g.binds, sha256.Sum256(raw))
	}
	delete(g.requests, out.GetRequestId())
}

// CancelSignIn ends a sign-in its starting caller no longer wants: the state, the begin nonce, a
// binding token offered and a request waiting on an admin are spent as a finished sign-in's
// are, and a watch ends with the reason cancelled. It is idempotent. The completion key, which
// only the starting caller holds, is the capability; a wrong one changes nothing.
func (s *Service) CancelSignIn(_ context.Context, req *identityv1.CancelSignInRequest) (*identityv1.CancelSignInResponse, error) {
	if !s.on() {
		return nil, errOff
	}
	g := &s.sso
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.byID[req.GetSignInId()]
	if p == nil {
		return nil, status.Error(codes.NotFound, "no such sign-in: unknown or expired")
	}
	if subtle.ConstantTimeCompare(req.GetCompletionKey(), p.completion[:]) != 1 {
		return nil, status.Error(codes.PermissionDenied, "only the caller that started the sign-in may cancel it")
	}
	if p.cancelled {
		return &identityv1.CancelSignInResponse{}, nil
	}
	p.cancelled = true
	delete(g.byState, p.state)
	delete(g.byBegin, p.begin)
	delete(g.requests, p.request)
	if ev := p.ev; ev.GetState() == identityv1.WatchSignInResponse_STATE_BIND_DEVICE {
		g.forget(&identityv1.FinishProviderSignInResponse{BindingToken: ev.GetBindingToken()})
	}
	switch p.ev.GetState() {
	case identityv1.WatchSignInResponse_STATE_REFUSED, identityv1.WatchSignInResponse_STATE_EXPIRED: // it ended on its own: that reason stays
	default:
		p.set(&identityv1.WatchSignInResponse{State: identityv1.WatchSignInResponse_STATE_REFUSED, Reason: reasonCancelled})
	}
	return &identityv1.CancelSignInResponse{}, nil
}

// WatchSignIn streams the sign-in's steps until it is bound, refused or expired. The sign_in_id,
// 256 random bits that no URL carries, is the capability.
func (s *Service) WatchSignIn(req *identityv1.WatchSignInRequest, stream identityv1.IdentityService_WatchSignInServer) error {
	if !s.on() {
		return errOff
	}
	g := &s.sso
	g.mu.Lock()
	p := g.byID[req.GetSignInId()]
	g.mu.Unlock()
	if p == nil {
		return status.Error(codes.NotFound, "no such sign-in: unknown or expired")
	}
	tick := time.NewTicker(signInTick)
	defer tick.Stop()
	var last *identityv1.WatchSignInResponse
	for {
		g.mu.Lock()
		ev, ch, done := p.ev, p.changed, p.terminal
		if !done && s.now().After(p.expires) {
			g.drop(p)
			delete(g.byState, p.state)
			ev, ch, done = p.ev, p.changed, true
		}
		g.mu.Unlock()
		if ev != last {
			if err := stream.Send(ev); err != nil {
				return err
			}
			last = ev
		}
		if done {
			return nil
		}
		select {
		case <-ch:
		case <-tick.C:
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
}

// signInTick is how often a watch looks at the clock for an expiry nothing else would wake.
var signInTick = time.Second

// BindDeviceKey is the end of a sign-in: the person the provider proved gets the device key the
// app committed to. A newcomer is made a person (an invite the authority makes for 60 seconds,
// the join that spends it, the link); a known person gains a credential and a fresh link. The
// possession proof is over a nonce of CreateSignInChallenge, never of the binding token, and the
// key must hash to the device_key_hash of the start, so a stolen binding token binds nothing.
func (s *Service) BindDeviceKey(ctx context.Context, req *identityv1.BindDeviceKeyRequest) (*identityv1.BindDeviceKeyResponse, error) {
	if !s.on() {
		return nil, errOff
	}
	now := s.now()
	if wait := s.sso.limit.Take("bind", now); wait > 0 {
		return nil, status.Errorf(codes.ResourceExhausted, "too many binds; try again in %d seconds", int(wait.Seconds())+1)
	}
	raw, err := base64.RawURLEncoding.DecodeString(req.GetBindingToken())
	if err != nil || len(raw) != 32 {
		return nil, errBinding
	}
	h := sha256.Sum256(raw)
	g := &s.sso
	g.mu.Lock()
	b := g.binds[h]
	if b == nil || now.After(b.expires) {
		g.mu.Unlock()
		return nil, errBinding
	}
	g.mu.Unlock()
	if !p2p.Text(req.GetDisplayName(), maxName) {
		return nil, status.Errorf(codes.InvalidArgument, "a display name is at most %d bytes of UTF-8 with no control characters", maxName)
	}
	nc := req.GetCredential()
	if nc.GetDeviceKey() == nil {
		return nil, status.Error(codes.InvalidArgument, "the credential is a device key")
	}
	fp, err := s.challenged(ctx, req.GetNonce(), now)
	if err != nil {
		return nil, err
	}
	nk, err := s.credential(ctx, fp, req.GetNonce(), nc)
	if err != nil {
		return nil, err
	}
	key := nk.f[0]
	if sha256.Sum256(key) != b.deviceKeyHash {
		g.mu.Lock()
		if b.tries++; b.tries >= maxBindTries {
			delete(g.binds, h)
		}
		g.mu.Unlock()
		return nil, status.Error(codes.PermissionDenied, "this is not the key the sign-in was started for")
	}
	if err := s.spend(req.GetNonce(), now); err != nil {
		return nil, err
	}
	g.mu.Lock()
	if g.binds[h] != b { // two binds with one token: the second finds it gone
		g.mu.Unlock()
		return nil, errBinding
	}
	delete(g.binds, h)
	g.mu.Unlock()
	person, added, err := s.bindPerson(b, req.GetNonce(), nk, now)
	if err != nil {
		return nil, err
	}
	_ = s.counted(key, nk.count)
	n, err := s.open(ctx, person, key, now)
	if err != nil {
		return nil, err
	}
	if st, err := s.signInStore(); err == nil {
		_ = st.putToken(person, b.provider, b.token, b.label, now.Unix()) // the check works without it; the person is "unchecked"
	}
	s.note("sso.signin", person, hex.EncodeToString(key), b.provider, nil)
	c := credentialPB(key, person, nil)
	c.CreatedAt = timestamppb.New(now)
	return &identityv1.BindDeviceKeyResponse{Person: s.personPB(person), Session: s.sessionPB(n, true), Credential: c, Added: added}, nil
}

var errBinding = protocol.ReasonStatus(codes.Unauthenticated, "binding_token_invalid", "the binding token is not valid: unknown, used or expired", nil)

// bindPerson writes the entries of a bind and answers the person. The person and the subject are
// read again from the log: a person removed or suspended since the exchange is refused.
func (s *Service) bindPerson(b *binding, nonce []byte, nk newKey, now time.Time) (person string, added bool, err error) {
	key := nk.f[0]
	if b.founder { // the "no account is linked yet" check and the link are one step
		s.sso.claim.Lock()
		defer s.sso.claim.Unlock()
	}
	snap := s.log.Snapshot()
	who, state := snap.Subject(b.subject)
	switch {
	case state == p2p.SubjectRemoved || state == p2p.SubjectSuspended:
		return "", false, protocol.ReasonStatus(codes.PermissionDenied, reasonPersonRemoved, "the person is not in force", nil)
	case b.founder && (who != "" || snap.HasLinks()):
		return "", false, status.Error(codes.FailedPrecondition, "the founder was claimed by another sign-in while this one was open")
	case !b.founder && who != b.person:
		return "", false, status.Error(codes.FailedPrecondition, "the account was linked to another person while the sign-in was open")
	}
	person = b.person
	if person == "" {
		maker, err := s.authorityPerson()
		if err != nil {
			return "", false, err
		}
		var tok [32]byte
		_, _ = rand.Read(tok[:])
		th := sha256.Sum256(tok[:])
		person = joinID(nonce)
		if _, err := s.write(p2p.Draft{Kind: p2p.KindInvite, Arg: uint64(b.roles), Expires: uint64(now.Unix()) + provInviteLife, F: [][]byte{th[:], []byte(maker)}}, nil, ""); err != nil {
			return "", false, err
		}
		if _, err := s.write(p2p.Draft{Kind: p2p.KindJoin, Arg: nk.flags, F: append([][]byte{th[:], []byte(person)}, nk.f...)}, nil, ""); err != nil {
			return "", false, joinRefused(err)
		}
		added = true
	} else if g, ok := snap.Credential(key); !ok {
		// The invites this person made as an admin before their last key was revoked do not come back with a new one.
		if err := s.closeInvites(person); err != nil {
			return "", false, err
		}
		if _, err := s.write(p2p.Draft{Kind: p2p.KindCredential, Arg: nk.flags, F: append([][]byte{[]byte(person)}, nk.f...)}, nil, ""); err != nil {
			return "", false, joinRefused(err)
		}
		added = true
	} else if g.Person != person {
		return "", false, status.Error(codes.FailedPrecondition, "the key belongs to another person")
	}
	if _, err := s.write(p2p.Draft{Kind: p2p.KindLink, Arg: uint64(now.Unix()), F: [][]byte{[]byte(person), []byte(b.provider), b.subject}}, nil, ""); err != nil {
		return "", false, err
	}
	return person, added, nil
}

func joinRefused(err error) error {
	if status.Code(err) == codes.FailedPrecondition {
		return status.Error(codes.FailedPrecondition, "the log refused the key: it is a credential already")
	}
	return err
}

// authorityPerson is the person the node's own admin key belongs to: the maker of the invites
// the authority writes for a provider's newcomers.
func (s *Service) authorityPerson() (string, error) {
	person, _, err := s.founder()
	return person, err
}

// decideRequest is an admin's answer to a pending newcomer: approved, the app's watch hears
// BIND_DEVICE with the binding token; declined, it hears REFUSED. The rpc and its admin check
// are the next step; this is the one function behind it.
func (s *Service) decideRequest(id string, approve bool) error {
	g := &s.sso
	g.mu.Lock()
	r := g.requests[id]
	if r == nil || s.now().After(r.expires) {
		g.mu.Unlock()
		return status.Error(codes.NotFound, "no such request: unknown, decided or expired")
	}
	delete(g.requests, id)
	p, b := r.in, r.in.bind
	g.mu.Unlock()
	if !approve {
		g.mu.Lock()
		p.refuse(reasonRoleNotAllowed, r.accountLbl)
		g.mu.Unlock()
		return nil
	}
	out := s.offer(b, &identityv1.FinishProviderSignInResponse{AccountLabel: r.accountLbl, NetworkName: s.Network, Role: rolePB(b.roles).String()})
	g.mu.Lock()
	defer g.mu.Unlock()
	p.set(&identityv1.WatchSignInResponse{
		State: identityv1.WatchSignInResponse_STATE_BIND_DEVICE, BindingToken: out.BindingToken, BindingExpiresAt: out.BindingExpiresAt,
		AccountLabel: out.AccountLabel, Role: out.Role, NetworkName: out.NetworkName,
	})
	return nil
}
