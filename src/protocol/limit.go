package protocol

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// Headers of idempotent requests (atlas/rfc/0032).
const (
	// HeaderIdempotencyKey names one write a client may send again: the gateway runs it
	// once and answers a repeat with the first answer.
	HeaderIdempotencyKey = "Idempotency-Key"
	// HeaderIdempotencyReplayed is "true" on an answer given again for a repeated key.
	HeaderIdempotencyReplayed = "Idempotency-Replayed"
	// MaxIdempotencyKey is the longest key, in bytes.
	MaxIdempotencyKey = 255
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
	DefaultIdempotencyTTL  = 24 * time.Hour
	DefaultIdempotencyMax  = 64 << 20
	maxBuckets             = 100_000 // per limiter; past it full buckets go, then all
	maxIdempotencyEntries  = 100_000
	idempotencyAnswerShare = 16 // one answer takes at most max_bytes / this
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
	// Idempotency keeps the answers of writes sent with an Idempotency-Key.
	Idempotency Idempotency `yaml:"idempotency"`
	// Streams bounds the long-lived server streams (a watch of a run; the rpcs that set
	// long_lived) one person, or one client when there is no person, holds open at once. Default 8. A caller on this
	// machine with identity off is not limited.
	Streams int `yaml:"streams"`
}

// Rate is a token bucket: Burst at once, then PerSecond. Off turns it off.
type Rate struct {
	PerSecond float64 `yaml:"per_second"`
	Burst     int     `yaml:"burst"`
	Off       bool    `yaml:"off"`
}

// Idempotency says how long and how much the gateway keeps of keyed answers.
type Idempotency struct {
	// TTL is how long a key is remembered. Default 24 hours.
	TTL time.Duration `yaml:"ttl"`
	// MaxBytes is the most answer bytes kept; the oldest keys go first. An answer larger
	// than a sixteenth of it is not kept: a repeat runs again. Default 64 MiB.
	MaxBytes int64 `yaml:"max_bytes"`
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
	l.Global.setDefaults(DefaultGlobalRate, DefaultGlobalBurst)
	if l.Streams == 0 {
		l.Streams = DefaultPersonStreams
	}
	l.WrongToken.setDefaults(DefaultWrongTokenRate, DefaultWrongTokenBurst)
	if l.Idempotency.TTL == 0 {
		l.Idempotency.TTL = DefaultIdempotencyTTL
	}
	if l.Idempotency.MaxBytes == 0 {
		l.Idempotency.MaxBytes = DefaultIdempotencyMax
	}
}

func (l Limits) validate() []error {
	var errs []error
	for name, r := range map[string]Rate{"requests": l.Requests, "calls": l.Calls, "global": l.Global, "wrong_token": l.WrongToken} {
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
	if l.Idempotency.TTL <= 0 {
		errs = append(errs, fmt.Errorf("protocol.limits.idempotency.ttl must be above 0"))
	}
	if l.Idempotency.MaxBytes <= 0 {
		errs = append(errs, fmt.Errorf("protocol.limits.idempotency.max_bytes must be above 0"))
	}
	return errs
}

// visit is what the guard learned of one HTTP request, for the calls it makes.
type visit struct {
	client string      // the limited client; "" for one that is not limited
	header http.Header // the response's, for the surfaces whose status comes from a call
	key    string      // the Idempotency-Key
	keyed  atomic.Bool // a call took the key
	mu     sync.Mutex  // guards header
}

type visitKey struct{}

func withVisit(ctx context.Context, v *visit) context.Context {
	return context.WithValue(ctx, visitKey{}, v)
}

func visitOf(ctx context.Context) *visit {
	v, _ := ctx.Value(visitKey{}).(*visit)
	return v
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

// admitRequest spends a request of the client, or answers 429 with Retry-After.
func (g *Gateway) admitRequest(w http.ResponseWriter, v *visit) bool {
	if v.client == "" {
		return true
	}
	wait := g.requests.take(v.client, time.Now())
	if wait == 0 {
		return true
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter(wait)))
	writeProblem(w, FromError(tooMany("requests", wait)))
	return false
}

// admitCall spends a call of the client and one of all clients.
func (g *Gateway) admitCall(v *visit, surface string) error {
	if v == nil || v.client == "" {
		return nil
	}
	now := time.Now()
	wait := g.calls.take(v.client, now)
	if wait == 0 {
		wait = g.global.take("", now)
	}
	if wait == 0 {
		return nil
	}
	v.setHeader(surface, "Retry-After", strconv.Itoa(retryAfter(wait)))
	return tooMany("calls", wait)
}

// validKey reports whether an Idempotency-Key is one the gateway takes: 1 to 255
// printable ASCII characters.
func validKey(k string) bool {
	if k == "" || len(k) > MaxIdempotencyKey {
		return false
	}
	for i := range len(k) {
		if k[i] < 0x20 || k[i] > 0x7e {
			return false
		}
	}
	return true
}

// errBadKey is the refusal of a key that validKey does not take.
func errBadKey(name string) error {
	return status.Errorf(codes.InvalidArgument, "%s must be 1 to %d printable ASCII characters", name, MaxIdempotencyKey)
}

// callVisit is the visit of one call on a connection that carries many (WebSocket,
// MQTT): the client of the connection, and the key of this call's frame or user
// property. The key of the upgrade request names none. The key is checked here, so a
// frame, a user property and a header share one rule.
func callVisit(client, key, name string) (*visit, error) {
	if key != "" && !validKey(key) {
		return nil, errBadKey(name)
	}
	return &visit{client: client, key: key}, nil
}

// keyed says whether an Idempotency-Key applies to a call: a unary write that is not a
// sign-in or sign-out, nor one that carries a secret (Secret). A request over REST,
// JSON-RPC, GraphQL, gRPC or MCP is one call under its header; a WebSocket or MQTT call
// has the key of its own frame (callVisit).
func keyed(rpc *transcode.Rpc) bool {
	return !rpc.Streaming() && !ReadOnly(rpc) && rpc.Method.Parent().FullName() != sessionService &&
		!Secret(rpc)
}

// idempotency keeps the answers of keyed writes, by client, person and key.
type idempotency struct {
	ttl, maxBytes int64 // ttl in nanoseconds
	mu            sync.Mutex
	entries       map[string]*idemEntry
	order         []*idemEntry // oldest first; an entry no longer in entries is skipped
	size          int64
}

type idemEntry struct {
	scope   string
	print   [sha256.Size]byte
	pending bool
	answer  []byte
	expires time.Time
}

// idemClaim is a keyed call that runs: finish keeps its answer, drop forgets the key.
type idemClaim struct {
	store *idempotency
	entry *idemEntry
	done  bool
}

func newIdempotency(s Idempotency) *idempotency {
	return &idempotency{ttl: int64(s.TTL), maxBytes: s.MaxBytes, entries: map[string]*idemEntry{}}
}

// claim starts a keyed call. A key seen before with the same request gives its answer to
// replay, or Aborted while that first call still runs; with another request it is
// InvalidArgument.
func (g *Gateway) claim(v *visit, surface, person string, rpc *transcode.Rpc, req proto.Message) (*idemClaim, proto.Message, error) {
	if v == nil || v.key == "" || !keyed(rpc) {
		return nil, nil, nil
	}
	if !v.keyed.CompareAndSwap(false, true) {
		return nil, nil, status.Error(codes.InvalidArgument, "an Idempotency-Key covers one call, and this request makes more")
	}
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return nil, nil, status.Errorf(codes.Internal, "idempotency: %v", err)
	}
	h := sha256.New()
	h.Write([]byte(rpc.FullMethod()))
	h.Write([]byte{0})
	h.Write(body)
	var print [sha256.Size]byte
	h.Sum(print[:0])
	scope := v.client + "\x00" + person + "\x00" + v.key

	s := g.idem
	now := time.Now()
	s.mu.Lock()
	e := s.entries[scope]
	if e != nil && now.After(e.expires) {
		s.forget(e)
		e = nil
	}
	switch {
	case e == nil:
		e = &idemEntry{scope: scope, print: print, pending: true, expires: now.Add(time.Duration(s.ttl))}
		s.entries[scope] = e
		s.order = append(s.order, e)
		s.evict(now)
		s.mu.Unlock()
		return &idemClaim{store: s, entry: e}, nil, nil
	case e.print != print:
		s.mu.Unlock()
		return nil, nil, status.Error(codes.InvalidArgument, "this Idempotency-Key was used for another request")
	case e.pending:
		s.mu.Unlock()
		return nil, nil, status.Error(codes.Aborted, "a request with this Idempotency-Key is still running")
	}
	answer := e.answer
	s.mu.Unlock()
	out := dynamicpb.NewMessage(rpc.Method.Output())
	if err := proto.Unmarshal(answer, out); err != nil {
		return nil, nil, status.Errorf(codes.Internal, "idempotency: %v", err)
	}
	v.setHeader(surface, HeaderIdempotencyReplayed, "true")
	return nil, out, nil
}

// finish keeps the answer of a call that went well; one too large is not kept.
func (c *idemClaim) finish(out proto.Message) {
	if c == nil || c.done {
		return
	}
	c.done = true
	s := c.store
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(out)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.entries[c.entry.scope] != c.entry {
		return
	}
	if err != nil || int64(len(b)) > s.maxBytes/idempotencyAnswerShare {
		s.forget(c.entry)
		return
	}
	c.entry.pending, c.entry.answer = false, b
	c.entry.expires = time.Now().Add(time.Duration(s.ttl))
	s.size += int64(len(b))
	s.evict(time.Now())
}

// drop forgets the key of a call that failed or was never read to the end, so it may be
// sent again.
func (c *idemClaim) drop() {
	if c == nil || c.done {
		return
	}
	c.done = true
	c.store.mu.Lock()
	if c.store.entries[c.entry.scope] == c.entry {
		c.store.forget(c.entry)
	}
	c.store.mu.Unlock()
}

// forget removes an entry; its place in order is skipped later. Callers hold mu.
func (s *idempotency) forget(e *idemEntry) {
	delete(s.entries, e.scope)
	s.size -= int64(len(e.answer))
}

// evict drops entries from the oldest while there are too many or too many bytes, or the
// oldest has expired. A running call is kept unless the count is over. Callers hold mu.
func (s *idempotency) evict(now time.Time) {
	for len(s.order) > 0 {
		e := s.order[0]
		live := s.entries[e.scope] == e
		over := len(s.entries) > maxIdempotencyEntries || (s.size > s.maxBytes && !e.pending)
		if live && !over && !now.After(e.expires) {
			break
		}
		if live && (over || !e.pending) {
			s.forget(e)
		} else if live {
			break // an expired running call: its claim ends it
		}
		s.order[0] = nil
		s.order = s.order[1:]
	}
	// Keys forgotten behind a live entry stay in order until it leaves; calls that keep
	// failing would grow it for a whole ttl, so it is rebuilt once it is mostly dead.
	if len(s.order) > 2*len(s.entries)+1024 {
		live := s.order[:0]
		for _, e := range s.order {
			if s.entries[e.scope] == e {
				live = append(live, e)
			}
		}
		clear(s.order[len(live):])
		s.order = live
	}
}

// ValidKey reports whether k is an Idempotency-Key a gateway takes: 1 to 255 printable
// ASCII characters. A client checks its key with it before any call.
func ValidKey(k string) bool { return validKey(k) }

// KeyedMethod says whether a call to the gRPC method (the "/package.Service/Method" path)
// may carry an Idempotency-Key: the gateway's own rule (keyed), applied to the method's
// descriptor in this binary. A method this binary does not know is not keyed. A client uses
// it to send a key on a write and none on a read, from the same table the gateway reads.
func KeyedMethod(fullMethod string) bool {
	name := protoreflect.FullName(strings.ReplaceAll(strings.TrimPrefix(fullMethod, "/"), "/", "."))
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(name)
	if err != nil {
		return false
	}
	md, ok := d.(protoreflect.MethodDescriptor)
	if !ok {
		return false
	}
	// The backend is the second part of the package, "identity" in ahto.identity.v1: Secret
	// reads it in the tool name (openapi.go names backends the same way).
	parts := strings.Split(string(md.ParentFile().Package()), ".")
	if len(parts) < 2 {
		return false
	}
	rpcs, err := transcode.Rpcs(parts[1], []protoreflect.ServiceDescriptor{md.Parent().(protoreflect.ServiceDescriptor)})
	if err != nil {
		return false
	}
	for i := range rpcs {
		if rpcs[i].Method == md {
			return keyed(&rpcs[i])
		}
	}
	return false
}
