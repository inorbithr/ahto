package protocol

import (
	"bytes"
	"context"
	"crypto/subtle"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	yaml "go.yaml.in/yaml/v4"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/protocol/keyrule"
)

// Headers of idempotent requests (atlas/rfc/0032).
const (
	// HeaderIdempotencyKey names one write a client may send again: the gateway runs it
	// once and answers a repeat with the first answer.
	HeaderIdempotencyKey = keyrule.HeaderIdempotencyKey
	// HeaderIdempotencyReplayed is "true" on an answer given again for a repeated key.
	HeaderIdempotencyReplayed = keyrule.HeaderIdempotencyReplayed
	// MaxIdempotencyKey is the longest key, in bytes.
	MaxIdempotencyKey = keyrule.MaxIdempotencyKey
)

// Defaults of Limits.
const (
	DefaultClientRate      = 20
	DefaultClientBurst     = 200
	DefaultWrongTokenRate  = 1.0 / 12
	DefaultWrongTokenBurst = 5
	DefaultGlobalRate      = 1000
	DefaultGlobalBurst     = 2000
	DefaultPersonStreams   = 8
	DefaultTesterFactor    = 10 // a tester's requests and calls are this many times a client's (atlas/prd/0017)
	DefaultIdempotencyTTL  = 24 * time.Hour
	DefaultIdempotencyKey  = 7 * 24 * time.Hour // how long a key is remembered after its answer is gone (atlas/rfc/0049)
	DefaultIdempotencyMax  = 64 << 20
	DefaultSettleWindow    = 30 * time.Second
	maxBuckets             = 100_000   // per limiter; past it full buckets go, then all
	DefaultIdempotencyKeys = 1_000_000 // rows of the record; at it a new key is refused (ResourceExhausted), no row is evicted
	idempotencyAnswerShare = 16        // one answer takes at most max_bytes / this
)

// Limits bound what clients on the network send (atlas/rfc/0032). A client is the
// address a request came from, or, from a proxy on this machine, the address the proxy
// names; a request from this machine that names none is not limited.
type Limits struct {
	// Requests bounds the HTTP requests of one client, on every surface and route.
	Requests Rate `yaml:"requests"`
	// Calls bounds the rpc calls of one client: a JSON-RPC batch, a WebSocket or an MQTT
	// connection makes many calls in one request.
	Calls Rate `yaml:"calls"`
	// Global bounds the calls of all limited clients together, so clients that change
	// their address cannot add up to more.
	Global Rate `yaml:"global"`
	// WrongToken bounds the wrong write tokens of one client (an attempt to guess it). Over
	// the limit a wrong token is refused with when to retry; a correct token is never limited
	// and takes nothing from it. Default 5 at once, then one every 12 seconds.
	WrongToken Rate `yaml:"wrong_token"`
	// Tester bounds the requests and calls of one signed-in tester (Identity.Tester): a person who
	// may only read, counted by person (all their keys together) and never by address. The global
	// limit still caps the calls of all limited clients together. Off until a gateway sets it; a
	// field left out of a set tester is ten times the client's.
	Tester Tester `yaml:"tester"`
	// TesterProxy lets a proxy on this machine class the requests it forwards as testers by
	// address (the temporary tester link, atlas/rfc/0032 update 2026-12-21). Off until secret_file is set.
	TesterProxy TesterProxy `yaml:"tester_proxy"`
	// Idempotency keeps the answers of writes sent with an Idempotency-Key.
	Idempotency Idempotency `yaml:"idempotency"`
	// Streams bounds the long-lived server streams (a watch of a run; the rpcs that set
	// long_lived) one person, or one client when there is no person, holds open at once. Default 8. A caller on this
	// machine with identity off is not limited.
	Streams int `yaml:"streams"`
}

// Tester is the rates of a signed-in person Identity.Tester names (atlas/prd/0017): the same
// two limits as a client's, at a higher rate. It is off until a gateway sets any of it: unset, a
// read-only person is limited as a client is. Set, a field left out is ten times the client's.
type Tester struct {
	Requests Rate `yaml:"requests"`
	Calls    Rate `yaml:"calls"`
	on       bool // set by setDefaults: a field was set
}

// On says whether the gateway sets a tester tier.
func (t Tester) On() bool { return t.on }

// DefaultTesterProxyHeader is the header a proxy sets when the person at the other end passed its password.
const DefaultTesterProxyHeader = "X-Ahto-Tester"

// TesterProxy names a header a proxy on this machine sets, to the secret in SecretFile, on the requests of
// people it let in with a password. Such a request is limited at the tester rates, counted per client
// address (one tester behind a proxy cannot starve another), when its socket peer is loopback and the header
// equals the secret (compared in constant time). Any other request keeps the tier it had. The proxy must remove
// the header from every client's request first. Setting it turns the tester tier on.
type TesterProxy struct {
	Header     string `yaml:"header"`      // default X-Ahto-Tester
	SecretFile string `yaml:"secret_file"` // at least 32 bytes; read once at start. Empty: off
}

// On says whether a proxy may name testers.
func (t TesterProxy) On() bool { return t.SecretFile != "" }

// Rate is a token bucket: Burst at once, then PerSecond. Off turns it off.
type Rate struct {
	PerSecond float64 `yaml:"per_second"`
	Burst     int     `yaml:"burst"`
	Off       bool    `yaml:"off"`
}

// Keep is how long the gateway remembers something: a positive duration, or Forever.
type Keep time.Duration

// Forever is a Keep that never ends. YAML spells it "forever".
const Forever Keep = -1

// Over reports whether a Keep that began at t has ended by now.
func (k Keep) Over(t, now time.Time) bool { return k != Forever && now.Sub(t) > time.Duration(k) }

func (k Keep) String() string {
	if k == Forever {
		return "forever"
	}
	return time.Duration(k).String()
}

// MarshalYAML writes the duration as text, or the word forever.
func (k Keep) MarshalYAML() (any, error) { return k.String(), nil }

// UnmarshalYAML reads a duration such as 24h, or the word forever.
func (k *Keep) UnmarshalYAML(n *yaml.Node) error {
	var text string
	if err := n.Decode(&text); err != nil {
		return err
	}
	if text == "forever" {
		*k = Forever
		return nil
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return fmt.Errorf("%q is not a duration such as 24h or the word forever", text)
	}
	*k = Keep(d)
	return nil
}

// Idempotency says how long and how much the gateway keeps of keyed answers. The record is
// a table in a DuckDB file of its own (atlas/rfc/0049), so a restart keeps it.
type Idempotency struct {
	// TTL is how long the answer of a keyed write is kept for a repeat. Default 24 hours;
	// forever keeps it until max_bytes pushes it out.
	TTL Keep `yaml:"ttl"`
	// KeyTTL is how long the fact "this key was used" is kept after the answer is gone, so
	// a late repeat is refused and never applied again. Default 7 days; forever keeps it.
	KeyTTL Keep `yaml:"key_ttl"`
	// MaxBytes is the most answer bytes kept; the oldest answers go first, and their keys
	// stay. An answer larger than a sixteenth of it is not kept. Default 64 MiB.
	MaxBytes int64 `yaml:"max_bytes"`
	// MaxKeys is the most rows (keys) the record holds. At it a call with a new key is
	// refused with ResourceExhausted until keys pass key_ttl; no key is evicted, because a
	// key is what stops a second apply. Default 1,000,000 (about 340 MB of disk; docs/gateway.md).
	MaxKeys int64 `yaml:"max_keys"`
	// MaxKeysPerCaller is the most rows one caller (the signed-in person, else the client
	// address) may hold, so one caller cannot fill the record: a caller over it is refused
	// with ResourceExhausted and others are not. Default a quarter of max_keys.
	MaxKeysPerCaller int64 `yaml:"max_keys_per_caller"`
	// SettleWindow is how long after a start the gateway answers operation_in_progress to
	// a repeat that meets a call the last process left running, while it finishes its own
	// recovery. After it the repeat is answered operation_outcome_unknown unless the
	// service says what happened (Options.Outcome). Default 30 seconds.
	SettleWindow time.Duration `yaml:"settle_window"`
	// Path is the DuckDB file of the record, which `ahto serve` opens (record/duck) and
	// gives the gateway as Options.Records; it defaults to protocol/requests.duckdb in the
	// data folder. A gateway given no table (any other command, a test, the light build,
	// which has no DuckDB) keeps the record in memory and a restart loses it.
	Path string `yaml:"path"`
}

func (r *Rate) setDefaults(perSecond float64, burst int) {
	if r.PerSecond == 0 {
		r.PerSecond = perSecond
	}
	if r.Burst == 0 {
		r.Burst = burst
	}
}

func (l *Limits) setDefaults() {
	l.Requests.setDefaults(DefaultClientRate, DefaultClientBurst)
	l.Calls.setDefaults(DefaultClientRate, DefaultClientBurst)
	l.Tester.on = l.Tester.on || l.Tester.Requests != (Rate{}) || l.Tester.Calls != (Rate{}) || l.TesterProxy.On()
	if l.TesterProxy.On() && l.TesterProxy.Header == "" {
		l.TesterProxy.Header = DefaultTesterProxyHeader
	}
	l.Tester.Requests.setDefaults(l.Requests.PerSecond*DefaultTesterFactor, l.Requests.Burst*DefaultTesterFactor)
	l.Tester.Calls.setDefaults(l.Calls.PerSecond*DefaultTesterFactor, l.Calls.Burst*DefaultTesterFactor)
	if l.Tester.on {
		l.Tester.Requests.Off = l.Tester.Requests.Off || l.Requests.Off // a limit that is off is off for a tester too
		l.Tester.Calls.Off = l.Tester.Calls.Off || l.Calls.Off
	}
	l.Global.setDefaults(DefaultGlobalRate, DefaultGlobalBurst)
	if l.Streams == 0 {
		l.Streams = DefaultPersonStreams
	}
	l.WrongToken.setDefaults(DefaultWrongTokenRate, DefaultWrongTokenBurst)
	if l.Idempotency.TTL == 0 {
		l.Idempotency.TTL = Keep(DefaultIdempotencyTTL)
	}
	if l.Idempotency.KeyTTL == 0 {
		l.Idempotency.KeyTTL = Keep(DefaultIdempotencyKey)
	}
	if l.Idempotency.SettleWindow == 0 {
		l.Idempotency.SettleWindow = DefaultSettleWindow
	}
	if l.Idempotency.MaxBytes == 0 {
		l.Idempotency.MaxBytes = DefaultIdempotencyMax
	}
	if l.Idempotency.MaxKeys == 0 {
		l.Idempotency.MaxKeys = DefaultIdempotencyKeys
	}
	if l.Idempotency.MaxKeysPerCaller == 0 && l.Idempotency.MaxKeys > 0 {
		l.Idempotency.MaxKeysPerCaller = max(l.Idempotency.MaxKeys/4, 1)
	}
}

func (l Limits) validate() []error {
	var errs []error
	rates := map[string]Rate{"requests": l.Requests, "calls": l.Calls, "global": l.Global, "wrong_token": l.WrongToken}
	if l.Tester.on {
		rates["tester.requests"], rates["tester.calls"] = l.Tester.Requests, l.Tester.Calls
	}
	for name, r := range rates {
		if r.Off {
			continue
		}
		if !(r.PerSecond > 0) || math.IsInf(r.PerSecond, 0) {
			errs = append(errs, fmt.Errorf("protocol.limits.%s.per_second must be above 0", name))
		}
		if r.Burst < 1 {
			errs = append(errs, fmt.Errorf("protocol.limits.%s.burst must be 1 or more", name))
		}
	}
	if l.Streams < 1 {
		errs = append(errs, fmt.Errorf("protocol.limits.streams must be 1 or more"))
	}
	if l.Idempotency.TTL <= 0 && l.Idempotency.TTL != Forever {
		errs = append(errs, fmt.Errorf("protocol.limits.idempotency.ttl must be above 0 or forever"))
	}
	if l.Idempotency.KeyTTL <= 0 && l.Idempotency.KeyTTL != Forever {
		errs = append(errs, fmt.Errorf("protocol.limits.idempotency.key_ttl must be above 0 or forever"))
	}
	if k, t := l.Idempotency.KeyTTL, l.Idempotency.TTL; k != Forever && k > 0 && (t == Forever || t > k) {
		errs = append(errs, fmt.Errorf("protocol.limits.idempotency.key_ttl must be at least ttl: a key forgotten while its answer is kept would let the call run twice"))
	}
	if l.Idempotency.SettleWindow < 0 {
		errs = append(errs, fmt.Errorf("protocol.limits.idempotency.settle_window must be 0 or more"))
	}
	if l.Idempotency.MaxBytes <= 0 {
		errs = append(errs, fmt.Errorf("protocol.limits.idempotency.max_bytes must be above 0"))
	}
	if l.Idempotency.MaxKeys <= 0 {
		errs = append(errs, fmt.Errorf("protocol.limits.idempotency.max_keys must be above 0"))
	}
	if c := l.Idempotency.MaxKeysPerCaller; c <= 0 || c > l.Idempotency.MaxKeys {
		errs = append(errs, fmt.Errorf("protocol.limits.idempotency.max_keys_per_caller must be above 0 and at most max_keys"))
	}
	return errs
}

// visit is what the guard learned of one HTTP request, for the calls it makes.
type visit struct {
	client string                   // the limited client; "" for one that is not limited
	tester string                   // the person Options.Tester named, "" for none: limited as that person, not as the client
	link   bool                     // tester is a client address a proxy vouched for (TesterProxy), not a person
	header http.Header              // the response's, for the surfaces whose status comes from a call
	key    string                   // the Idempotency-Key
	keyed  atomic.Bool              // a call took the key
	mu     sync.Mutex               // guards header
	by     atomic.Pointer[Identity] // the value that decided the latest call (admittedBy)
}

type visitKey struct{}

func withVisit(ctx context.Context, v *visit) context.Context {
	return context.WithValue(ctx, visitKey{}, v)
}

func visitOf(ctx context.Context) *visit {
	v, _ := ctx.Value(visitKey{}).(*visit)
	return v
}

// decidedBy keeps the value that decides a call of the visit.
func (v *visit) decidedBy(id *Identity) {
	if v != nil {
		v.by.Store(id)
	}
}

// setHeader sets a response header where one call answers the request with its status:
// REST and gRPC. Elsewhere the answer is in the body, or the request is a connection
// that many calls share.
func (v *visit) setHeader(surface, name, value string) {
	if v == nil || v.header == nil || (surface != SurfaceREST && surface != SurfaceGRPC) {
		return
	}
	v.mu.Lock()
	v.header.Set(name, value)
	v.mu.Unlock()
}

// clientOf is the client a request is limited as, "" for one that is not. A peer on the
// network is its address, an IPv6 one its /64, since one host holds many of those. A
// peer on this machine is a proxy such as Caddy when it names the client in
// CF-Connecting-IP, X-Real-IP or X-Forwarded-For (the last entry, the one the proxy
// added); else it is the person at this machine, who is not limited. A client that
// reaches the gateway past the proxy cannot claim another address: its peer is not
// loopback.
func clientOf(r *http.Request) string {
	if !loopback.Addr(r.RemoteAddr) {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		return clientKey(host)
	}
	for _, h := range []string{"CF-Connecting-IP", "X-Real-IP"} {
		if v := strings.TrimSpace(r.Header.Get(h)); v != "" {
			return clientKey(v)
		}
	}
	if all := r.Header.Values("X-Forwarded-For"); len(all) > 0 {
		hops := strings.Split(all[len(all)-1], ",")
		if v := strings.TrimSpace(hops[len(hops)-1]); v != "" {
			return clientKey(v)
		}
	}
	return ""
}

// testerLink holds what the gateway needs to class a proxy's requests as testers.
type testerLink struct {
	header string // canonical
	secret []byte
}

// minTesterSecret is the shortest secret accepted: 32 random bytes in hex are 64 characters.
const minTesterSecret = 32

// newTesterLink reads the secret once. A missing, short or unreadable file is an error that names the
// file and never its content.
func newTesterLink(t TesterProxy) (*testerLink, error) {
	if !t.On() {
		return nil, nil
	}
	raw, err := os.ReadFile(t.SecretFile)
	if err != nil {
		return nil, fmt.Errorf("protocol.limits.tester_proxy.secret_file: %w", err)
	}
	secret := bytes.TrimSpace(raw)
	if len(secret) < minTesterSecret {
		return nil, fmt.Errorf("protocol.limits.tester_proxy.secret_file %s holds fewer than %d characters", t.SecretFile, minTesterSecret)
	}
	return &testerLink{header: http.CanonicalHeaderKey(t.Header), secret: secret}, nil
}

// of is the tester bucket of a request a proxy vouched for, "" for any other: the socket peer must be loopback
// and the header must hold the secret. The header is removed so nothing later can echo it. A request without it
// costs one map lookup.
func (l *testerLink) of(r *http.Request, client string) string {
	vals, ok := r.Header[l.header]
	if !ok {
		return ""
	}
	delete(r.Header, l.header)
	if client == "" || len(vals) != 1 || !loopback.Addr(r.RemoteAddr) || subtle.ConstantTimeCompare([]byte(vals[0]), l.secret) != 1 {
		return ""
	}
	return "tester-link:" + client
}

func clientKey(addr string) string {
	a, err := netip.ParseAddr(addr)
	switch {
	case err != nil:
		return "?" + addr[:min(len(addr), 64)]
	case a.Is4() || a.Is4In6():
		return a.Unmap().String()
	default:
		p, _ := a.WithZone("").Prefix(64)
		return p.String()
	}
}

// limiter is a token bucket per key.
type limiter struct {
	rate, burst float64
	mu          sync.Mutex
	buckets     map[string]*bucket
}

type bucket struct {
	tokens float64
	at     time.Time
}

func newLimiter(r Rate) *limiter {
	if r.Off {
		return nil
	}
	return &limiter{rate: r.PerSecond, burst: float64(r.Burst), buckets: map[string]*bucket{}}
}

// take spends a token of key: 0 when there was one, else how long until there is.
func (l *limiter) take(key string, now time.Time) time.Duration {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		if len(l.buckets) >= maxBuckets {
			l.prune(now)
		}
		b = &bucket{tokens: l.burst, at: now}
		l.buckets[key] = b
	} else if now.After(b.at) {
		b.tokens = min(l.burst, b.tokens+now.Sub(b.at).Seconds()*l.rate)
		b.at = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return 0
	}
	return time.Duration((1 - b.tokens) / l.rate * float64(time.Second))
}

// Limiter is the token bucket per key of RFC 0032 for a service that limits a call of its own
// (the identity service's provider sign-in starts, RFC 0059), so there is one bucket
// implementation.
type Limiter struct{ l *limiter }

// NewLimiter is a Limiter of rate r; an r that is Off never refuses.
func NewLimiter(r Rate) *Limiter { return &Limiter{newLimiter(r)} }

// Take spends a token of key: 0 when there was one, else how long until there is.
func (l *Limiter) Take(key string, now time.Time) time.Duration { return l.l.take(key, now) }

// prune drops the buckets that are full again, which a new one would equal; when that
// is not enough, all of them.
func (l *limiter) prune(now time.Time) {
	for k, b := range l.buckets {
		if b.tokens+now.Sub(b.at).Seconds()*l.rate >= l.burst {
			delete(l.buckets, k)
		}
	}
	if len(l.buckets) >= maxBuckets {
		clear(l.buckets)
	}
}

// holds counts what a key has open at once: the streams of one person.
type holds struct {
	mu sync.Mutex
	n  map[string]int
}

// acquire takes one of max for key; false when key already holds max.
func (h *holds) acquire(key string, max int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.n[key] >= max {
		return false
	}
	if h.n == nil {
		h.n = map[string]int{}
	}
	h.n[key]++
	return true
}

func (h *holds) release(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.n[key] <= 1 {
		delete(h.n, key)
		return
	}
	h.n[key]--
}

// errTooManyStreams is the refusal of a person who holds the most open streams.
func errTooManyStreams(max int) error {
	return ReasonStatus(codes.ResourceExhausted, ReasonTooManyStreams,
		fmt.Sprintf("you already hold %d open streams, the most one person may; close one (a watch of a run polls the run table every second) and try again", max), nil)
}

// retryAfter is a wait in whole seconds, at least 1.
func retryAfter(wait time.Duration) int {
	return max(1, int(math.Ceil(wait.Seconds())))
}

// tooMany is the refusal of a client over a limit.
func tooMany(what string, wait time.Duration) error {
	return status.Errorf(codes.ResourceExhausted, "too many %s from this client; try again in %ds", what, retryAfter(wait))
}

// admitRequest spends a request of the tester, else of the client, or answers 429 with Retry-After.
func (g *Gateway) admitRequest(w http.ResponseWriter, v *visit) bool {
	if v.client == "" {
		return true
	}
	var wait time.Duration
	if v.tester != "" {
		wait = g.testerRequests.take(v.tester, time.Now())
	} else {
		wait = g.requests.take(v.client, time.Now())
	}
	if wait == 0 {
		return true
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter(wait)))
	writeProblem(w, FromError(tooMany("requests", wait)))
	return false
}

// admitCall spends a call of the tester, else of the client, and one of all clients.
func (g *Gateway) admitCall(v *visit, surface string) error {
	if v == nil || v.client == "" {
		return nil
	}
	now := time.Now()
	var wait time.Duration
	if v.tester != "" {
		wait = g.testerCalls.take(v.tester, now)
	} else {
		wait = g.calls.take(v.client, now)
	}
	if wait == 0 {
		wait = g.global.take("", now)
	}
	if wait == 0 {
		return nil
	}
	v.setHeader(surface, "Retry-After", strconv.Itoa(retryAfter(wait)))
	return tooMany("calls", wait)
}

// errBadKey is the refusal of a key that keyrule.ValidKey does not take.
func errBadKey(name string) error {
	return status.Errorf(codes.InvalidArgument, "%s must be 1 to %d printable ASCII characters", name, MaxIdempotencyKey)
}

// callVisit is the visit of one call on a connection that carries many (WebSocket,
// MQTT): the client of the connection, the tester the upgrade request named ("" for none),
// and the key of this call's frame or user
// property. The key of the upgrade request names none. The key is checked here, so a
// frame, a user property and a header share one rule.
func callVisit(client, tester, key, name string) (*visit, error) {
	if key != "" && !keyrule.ValidKey(key) {
		return nil, errBadKey(name)
	}
	return &visit{client: client, tester: tester, key: key}, nil
}

// KeyedMethod says whether a call to the gRPC method (the "/package.Service/Method" path)
// may carry an Idempotency-Key: the gateway's own rule (keyrule.Rpc), applied to the method's
// descriptor in this binary. A method this binary does not know is not keyed. A client uses
// it to send a key on a write and none on a read, from the same table the gateway reads.
func KeyedMethod(fullMethod string) bool { return keyrule.Method(fullMethod) }
