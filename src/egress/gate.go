package egress

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/rs/zerolog"
)

// Gate is a CONNECT proxy that opens a tunnel only to a listed host and port, and only to
// a public address. A client uses it through HTTPS_PROXY set to Server.ProxyURL: every
// request must carry the gate's token as the password of Proxy-Authorization Basic, or it
// is refused with 407 before anything else is checked. The bytes in the tunnel (TLS from
// the client to the host) pass through untouched and are never logged.
type Gate struct {
	// Hosts are the names a tunnel may go to: an exact name ("api.example.com") or a
	// suffix pattern ("*.example.com", any name below example.com, not example.com
	// itself). An IP address is reachable only when it is listed as is.
	Hosts []string
	// Ports are the ports a tunnel may go to. Empty means 443 only.
	Ports []uint16
	// Listen is the address the gate listens on. It must be a loopback address. Empty
	// means 127.0.0.1:0.
	Listen string
	// MaxTunnels caps the tunnels open (or being dialed) at once; one more is refused
	// with 503. Zero means 64.
	MaxTunnels int
	// IdleTimeout ends a tunnel that moved no byte either way for this long. Zero means
	// 5 minutes.
	IdleTimeout time.Duration
	// DialTimeout bounds the lookup and the dial together. Zero means 10 seconds.
	DialTimeout time.Duration
	// Resolver looks up a listed name. Nil means net.DefaultResolver.
	Resolver Resolver
	// Dial connects to an address that passed the check, always "ip:port". Nil means a
	// net.Dialer whose Control checks the address again at the socket.
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// Decided, when set, hears every CONNECT the gate decided on a valid target: the host
	// and port asked for and whether a tunnel opened. A try refused while its question to
	// the owner is still open is not decided and not told. It runs on the request's
	// goroutine and must not block. A run's summary lists the hosts it reached from it
	// (RFC 0030).
	Decided func(host string, port uint16, allowed bool)
	// Route, when set, serves every request that is not a CONNECT, such as a Handler: a
	// client that may not hold the real credential sends its API calls to the gate's own
	// address with a per-run token, and the Route adds the credential on the host. The
	// Route checks its own token, so the proxy credentials are not asked for. Nil means
	// such a request is refused with 405.
	Route http.Handler
	// Ask, when set, lets the gate ask the owner about a host or port the lists above do
	// not allow, instead of refusing it (RFC 0061). Nil, the default, asks nobody.
	Ask *Asking

	// refuse replaces refusal in tests, which may not name a real public address. The
	// check against the host's own addresses always runs after it.
	refuse func(netip.Addr) string
}

// Resolver looks up the addresses of a host. *net.Resolver is one.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// gate is a running Gate.
type gate struct {
	Gate
	token    string              // the client's secret, checked on every request
	names    map[string]bool     // exact names
	suffixes []string            // ".example.com" for "*.example.com"
	ips      map[netip.Addr]bool // listed IP addresses
	slots    chan struct{}       // one per tunnel open or being dialed
	ctx      context.Context     // ends on Close; cancels lookups and dials
	cancel   context.CancelFunc
	held     *atomic.Bool // when set, no CONNECT is served until it is true (RFC 0061 R25)

	mu      sync.Mutex
	closed  bool
	conns   map[net.Conn]struct{} // both ends of every tunnel
	running sync.WaitGroup        // one per tunnel

	log     zerolog.Logger
	asked   map[target]*question // by host and port; only with Ask
	pending int                  // questions not ended
	waiting int                  // requests waiting for an answer
	shown   int                  // questions a person was, or may have been, shown
	hushed  *refused             // set when nothing more is asked, with why
	// askCtx carries the open questions: it ends with ctx, or earlier by hush.
	askCtx    context.Context
	askCancel context.CancelFunc
}

// StartGate checks g and serves it until ctx ends or Close.
func StartGate(ctx context.Context, g Gate) (*Server, error) {
	gt, err := newGate(ctx, g)
	if err != nil {
		return nil, err
	}
	return serve(ctx, gt.Listen, gt.token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gt.serveHTTP(gt.log, w, r)
	}), gt.stop)
}

// newGate checks g and fills in its defaults.
func newGate(ctx context.Context, g Gate) (*gate, error) {
	gt := &gate{Gate: g, token: newToken(), names: map[string]bool{}, ips: map[netip.Addr]bool{}, conns: map[net.Conn]struct{}{}}
	for _, raw := range g.Hosts {
		h := strings.TrimSuffix(strings.ToLower(raw), ".")
		if a, err := netip.ParseAddr(h); err == nil {
			gt.ips[a] = true
			continue
		}
		name, wild := strings.CutPrefix(h, "*.")
		if !ValidName(name) {
			return nil, fmt.Errorf("egress: gate host %q is not a name, a *.name pattern or an IP address", raw)
		}
		if wild {
			gt.suffixes = append(gt.suffixes, "."+name)
		} else {
			gt.names[name] = true
		}
	}
	if g.Ask != nil {
		a, err := g.Ask.withDefaults()
		if err != nil {
			return nil, err
		}
		gt.Ask, gt.asked = a, map[target]*question{}
	}
	if len(g.Hosts) == 0 && g.Route == nil && g.Ask == nil {
		return nil, errors.New("egress: a gate needs at least one host or a route")
	}
	if len(gt.Ports) == 0 {
		gt.Ports = []uint16{443}
	}
	if gt.Listen == "" {
		gt.Listen = "127.0.0.1:0"
	}
	if gt.MaxTunnels <= 0 {
		gt.MaxTunnels = 64
	}
	if gt.IdleTimeout <= 0 {
		gt.IdleTimeout = 5 * time.Minute
	}
	if gt.DialTimeout <= 0 {
		gt.DialTimeout = 10 * time.Second
	}
	if gt.Resolver == nil {
		gt.Resolver = net.DefaultResolver
	}
	if gt.refuse == nil {
		gt.refuse = refusal
	}
	if gt.Dial == nil {
		gt.Dial = (&net.Dialer{Control: gt.control}).DialContext
	}
	gt.slots = make(chan struct{}, gt.MaxTunnels)
	gt.ctx, gt.cancel = context.WithCancel(context.WithoutCancel(ctx))
	gt.askCtx, gt.askCancel = context.WithCancel(gt.ctx)
	gt.log = zerolog.Ctx(ctx).With().Str("egress", "gate").Logger()
	return gt, nil
}

// CheckName checks one host of an allow list: a host name, not a wildcard or an address.
func CheckName(h string) error {
	switch {
	case strings.Contains(h, "*"):
		return fmt.Errorf("egress host %q is a wildcard; name each host", h)
	case net.ParseIP(strings.Trim(h, "[]")) != nil:
		return fmt.Errorf("egress host %q is an address; name the host", h)
	case !ValidName(h):
		return fmt.Errorf("egress host %q is not a host name", h)
	}
	return nil
}

// ValidName reports whether h is a DNS name of letters, digits, hyphens and dots.
func ValidName(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for label := range strings.SplitSeq(h, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' && c != '_' {
				return false
			}
		}
	}
	return true
}

// refused is a request the gate turned down, with its status and the reason it logs.
type refused struct {
	status int
	reason string
	say    string // when set, what the client is told, in the status line and the body
	// undecided marks a try refused while its question is open: Decided does not hear it.
	undecided bool
}

func (e *refused) Error() string { return e.reason }

func (gt *gate) serveHTTP(log zerolog.Logger, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect && gt.Route != nil {
		gt.Route.ServeHTTP(w, r) // checks its own token first
		return
	}
	// First, so a client without the token learns nothing about the allow list.
	if !gt.authorized(r) {
		log.Warn().Str("decision", "refuse").Str("reason", "no valid proxy credentials").Msg("egress: gate refused")
		w.Header().Set("Proxy-Authenticate", `Basic realm="ahto"`)
		http.Error(w, "egress: proxy authentication required", http.StatusProxyAuthRequired)
		return
	}
	if r.Method != http.MethodConnect {
		log.Warn().Str("method", r.Method).Str("decision", "refuse").Str("reason", "not CONNECT").Msg("egress: gate refused")
		w.Header().Set("Allow", http.MethodConnect)
		http.Error(w, "egress: only CONNECT", http.StatusMethodNotAllowed)
		return
	}
	if gt.held != nil && !gt.held.Load() {
		log.Warn().Str("decision", "refuse").Str("reason", "no hold yet").Msg("egress: gate refused")
		http.Error(w, "egress: the run has not started", http.StatusServiceUnavailable)
		return
	}
	host, port, err := splitTarget(r.URL.Host) // the request target; a Host header cannot stand in for it
	if err != nil {
		log.Warn().Str("decision", "refuse").Str("reason", "bad target").Msg("egress: gate refused")
		http.Error(w, "egress: bad CONNECT target", http.StatusBadRequest)
		return
	}
	ev := log.With().Str("host", host).Uint16("port", port).Logger()
	upstream, addr, err := gt.open(r.Context(), host, port)
	if err != nil {
		var no *refused
		if !errors.As(err, &no) {
			no = &refused{status: http.StatusBadGateway, reason: err.Error()}
		}
		ev.Warn().Str("decision", "refuse").Str("reason", no.reason).Msg("egress: gate refused")
		if !no.undecided {
			gt.decided(host, port, false)
		}
		if no.say != "" {
			tell(w, no.status, no.say)
			return
		}
		http.Error(w, "egress: "+http.StatusText(no.status), no.status)
		return
	}
	defer gt.leave()
	ev = ev.With().Str("addr", addr.String()).Logger()
	hj, ok := w.(http.Hijacker)
	if !ok {
		_ = upstream.Close()
		http.Error(w, "egress: cannot hijack", http.StatusInternalServerError)
		return
	}
	client, rw, err := hj.Hijack()
	if err != nil {
		_ = upstream.Close()
		return
	}
	if !gt.track(client, upstream) {
		return
	}
	defer gt.untrack(client, upstream)
	// Decided hears the allow before the client hears 200, so a client that saw the tunnel
	// open never finds its host missing from the report.
	gt.decided(host, port, true)
	_ = client.SetWriteDeadline(time.Now().Add(gt.IdleTimeout))
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	ev.Info().Str("decision", "allow").Msg("egress: gate tunnel open")
	// Bytes the client sent after the CONNECT line, already read into rw, go first.
	var early []byte
	if n := rw.Reader.Buffered(); n > 0 {
		early, _ = rw.Peek(n)
	}
	up, down := gt.splice(client, upstream, early)
	ev.Debug().Int64("up", up).Int64("down", down).Msg("egress: gate tunnel closed")
}

// authorized reports whether r carries Proxy-Authorization Basic with the gate's token as
// the password. The user name may be anything.
func (gt *gate) authorized(r *http.Request) bool {
	// BasicAuth parses only Authorization; hand it the proxy header under that name.
	h := http.Header{"Authorization": {r.Header.Get("Proxy-Authorization")}}
	_, pass, ok := (&http.Request{Header: h}).BasicAuth()
	return ok && tokenOK(pass, gt.token)
}

// splitTarget parses a CONNECT target "host:port" into a lowercase host without a
// trailing dot and its port.
func splitTarget(target string) (string, uint16, error) {
	h, p, err := net.SplitHostPort(target)
	if err != nil {
		return "", 0, err
	}
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil || n == 0 {
		return "", 0, fmt.Errorf("bad port %q", p)
	}
	h = strings.TrimSuffix(strings.ToLower(h), ".")
	if h == "" {
		return "", 0, errors.New("no host")
	}
	return h, uint16(n), nil
}

// open checks host and port, asking the owner about one that is not listed when Ask is
// set, takes a tunnel slot, resolves host and dials the first public address that
// answers. On success the caller owns the slot and must leave.
func (gt *gate) open(ctx context.Context, host string, port uint16) (net.Conn, netip.AddrPort, error) {
	ip, literal := parseHost(host)
	why := ""
	if !slices.Contains(gt.Ports, port) {
		why = "port not allowed"
	} else if !gt.listed(host, ip, literal) {
		why = "host not allowed"
	}
	if why != "" {
		if gt.Ask == nil {
			return nil, netip.AddrPort{}, &refused{status: http.StatusForbidden, reason: why}
		}
		// The owner must learn of an unknown host, whatever the port.
		if why == "port not allowed" && !gt.listed(host, ip, literal) {
			why = "host and port not allowed"
		}
		if err := gt.ask(ctx, host, port, ip, literal, why); err != nil {
			return nil, netip.AddrPort{}, err
		}
	}
	if why := gt.enter(); why != "" {
		return nil, netip.AddrPort{}, &refused{status: http.StatusServiceUnavailable, reason: why}
	}
	ok := false
	defer func() {
		if !ok {
			gt.leave()
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, gt.DialTimeout)
	defer cancel()
	defer context.AfterFunc(gt.ctx, cancel)()

	// A host the owner allowed is looked up and checked like a listed one, each time.
	public, err := gt.resolve(ctx, host, port, ip, literal)
	if err != nil {
		return nil, netip.AddrPort{}, err
	}
	var last error
	for _, ap := range public {
		c, err := gt.Dial(ctx, "tcp", ap.String())
		if err == nil {
			ok = true
			return c, ap, nil
		}
		last = err
	}
	var no *refused
	if errors.As(last, &no) {
		return nil, netip.AddrPort{}, no
	}
	return nil, netip.AddrPort{}, &refused{status: http.StatusBadGateway, reason: "dial failed"}
}

// resolve looks host up and keeps the addresses the gate may dial.
func (gt *gate) resolve(ctx context.Context, host string, port uint16, ip netip.Addr, literal bool) ([]netip.AddrPort, error) {
	addrs := []netip.Addr{ip}
	if !literal {
		var err error
		if addrs, err = gt.Resolver.LookupNetIP(ctx, "ip", host); err != nil {
			return nil, &refused{status: http.StatusBadGateway, reason: "lookup failed"}
		}
	}
	var public []netip.AddrPort
	reason := "no address"
	for _, a := range addrs {
		if r := gt.addrRefusal(a); r != "" {
			reason = "address refused: " + r
			continue
		}
		public = append(public, netip.AddrPortFrom(a.Unmap(), port))
	}
	if len(public) == 0 {
		return nil, &refused{status: http.StatusForbidden, reason: reason}
	}
	return public, nil
}

// parseHost reports whether host is an IP address, and which.
func parseHost(host string) (netip.Addr, bool) {
	a, err := netip.ParseAddr(host)
	return a, err == nil
}

// listed reports whether host is on the allow list. An IP address must be listed as is;
// a name matches an exact entry or a *. pattern.
func (gt *gate) listed(host string, ip netip.Addr, literal bool) bool {
	if literal {
		return gt.ips[ip]
	}
	if gt.names[host] {
		return true
	}
	for _, s := range gt.suffixes {
		if strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

// addrRefusal says why the gate must not dial a: an address that is not public, or one of
// the host's own addresses, public ones too, so a guest cannot reach a host service.
func (gt *gate) addrRefusal(a netip.Addr) string {
	if r := gt.refuse(a); r != "" {
		return r
	}
	return hostRefusal(a)
}

// control refuses, at the socket, an address that is not public: a second check on what
// the default dialer is about to connect to.
func (gt *gate) control(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return &refused{status: http.StatusForbidden, reason: "address refused: unparsed"}
	}
	if r := gt.addrRefusal(ap.Addr()); r != "" {
		return &refused{status: http.StatusForbidden, reason: "address refused: " + r}
	}
	return nil
}

// enter takes a tunnel slot and counts a running tunnel. It says why not when the gate is
// full or closed.
func (gt *gate) enter() string {
	gt.mu.Lock()
	defer gt.mu.Unlock()
	if gt.closed {
		return "gate closed"
	}
	select {
	case gt.slots <- struct{}{}:
		gt.running.Add(1)
		return ""
	default:
		return "tunnel limit"
	}
}

func (gt *gate) leave() {
	<-gt.slots
	gt.running.Done()
}

// track records both ends of a tunnel so Close can end it. It closes them and reports
// false when the gate is already closed.
func (gt *gate) track(cs ...net.Conn) bool {
	gt.mu.Lock()
	defer gt.mu.Unlock()
	if gt.closed {
		for _, c := range cs {
			_ = c.Close()
		}
		return false
	}
	for _, c := range cs {
		gt.conns[c] = struct{}{}
	}
	return true
}

func (gt *gate) untrack(cs ...net.Conn) {
	gt.mu.Lock()
	defer gt.mu.Unlock()
	for _, c := range cs {
		_ = c.Close()
		delete(gt.conns, c)
	}
}

// shut refuses every request from now on and then ends the lookups, dials and tunnels in
// flight. The order matters: a request in flight finds the gate closed before it could put
// a new tunnel in the place of one that was closed. It does not wait for the handlers.
func (gt *gate) shut() {
	gt.mu.Lock()
	defer gt.mu.Unlock()
	gt.closed = true
	gt.cancel()
	for c := range gt.conns {
		_ = c.Close()
	}
}

// stop is shut, and waits for the handlers of the tunnels to return.
func (gt *gate) stop() {
	gt.shut()
	gt.running.Wait()
}

// splice copies bytes both ways until both directions end, then closes both ends. When
// one direction ends it half-closes the other side's write, so a reply still in flight
// gets through. It returns the bytes sent up (client to host) and down.
func (gt *gate) splice(client, upstream net.Conn, early []byte) (up, down int64) {
	var last atomic.Int64 // unix nanos of the last byte moved either way
	last.Store(time.Now().UnixNano())
	done := make(chan struct{})
	go func() {
		defer close(done)
		down = gt.pipe(client, upstream, nil, &last)
	}()
	up = gt.pipe(upstream, client, early, &last)
	<-done
	return up, down
}

// pipe copies src to dst until src ends, an error, or no byte moved either way for
// IdleTimeout. It then half-closes dst, or closes both when dst cannot half-close.
func (gt *gate) pipe(dst, src net.Conn, early []byte, last *atomic.Int64) int64 {
	var n int64
	defer func() {
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = dst.Close()
			_ = src.Close()
		}
	}()
	write := func(b []byte) bool {
		_ = dst.SetWriteDeadline(time.Now().Add(gt.IdleTimeout))
		w, err := dst.Write(b)
		n += int64(w)
		last.Store(time.Now().UnixNano())
		return err == nil
	}
	if len(early) > 0 && !write(early) {
		return n
	}
	buf := make([]byte, 32<<10)
	for {
		_ = src.SetReadDeadline(time.Now().Add(gt.IdleTimeout))
		r, err := src.Read(buf)
		if r > 0 && !write(buf[:r]) {
			return n
		}
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() && time.Since(time.Unix(0, last.Load())) < gt.IdleTimeout {
				continue // the other direction is busy
			}
			return n
		}
	}
}

// decided tells Decided, when set, what the gate did with a CONNECT.
func (gt *gate) decided(host string, port uint16, allowed bool) {
	if gt.Decided != nil {
		gt.Decided(host, port, allowed)
	}
}
