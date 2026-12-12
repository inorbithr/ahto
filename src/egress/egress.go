// Package egress decides what may leave a process and keeps a secret out of it. A Route
// is a local listener that forwards plain HTTP to one fixed upstream over TLS and adds
// the real credential on the way out, so the client only ever holds the route's per-run
// token, which is good for nothing but this route. A Gate is a local CONNECT proxy that
// opens tunnels only to listed hosts and only to public addresses. Both serve only a
// client that presents their token.
//
// It knows nothing about agents: anything that speaks HTTP can sit behind it.
package egress

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/internal/loopback"
)

// Route is one upstream and the credential added to every request sent to it.
type Route struct {
	// Upstream is the base URL requests go to. It must be https, or http to a loopback host. A path in it
	// is joined in front of the request's path.
	Upstream string
	// Header is the header that carries the credential, such as "x-api-key". The client
	// sends the route's token in the same header: "Bearer <token>" when it is
	// Authorization, the token alone otherwise. Any other request gets 401.
	Header string
	// Value is the credential. It is never logged.
	Value string
	// NoCredential, instead of Value, sends the request on with no credential of the
	// route's: only the guest's own auth headers are dropped. Only for an http upstream
	// on a loopback host, which already decides what a loopback caller may do.
	NoCredential bool
	// Prefix, when set, is the only request path the route forwards ("/v1/"). Any
	// other path is refused with 403.
	Prefix string
	// Path, when set, is the only request path the route forwards, exactly: "/mcp" does not
	// pass "/mcpx" or "/mcp/". Prefix and Path may both be set.
	Path string
	// Send, when set, is the header the upstream gets the credential in, where Header is the
	// header the client sends its token in. The client's own Send header is always dropped.
	Send string
	// Transport sends the requests upstream. Nil means a transport of the route's own,
	// like http.DefaultTransport.
	Transport http.RoundTripper
}

// dropped are the auth headers a client may send; every one is removed before the
// route sets its own.
var dropped = []string{"Authorization", "X-Api-Key", "Proxy-Authorization"}

// Server is a running Route or Gate.
type Server struct {
	url   string
	token string // the client's secret for this server; never logged
	srv   *http.Server
	stop  func()        // runs once Serve has returned: closes what the server owns
	done  chan struct{} // closed when Serve has returned
	once  sync.Once
}

// Start listens on a random port of 127.0.0.1 and serves r until ctx ends or Close. The
// returned Server's Token is the key a client must send.
func Start(ctx context.Context, r Route) (*Server, error) {
	h, err := NewHandler(ctx, r)
	if err != nil {
		return nil, err
	}
	return serve(ctx, "127.0.0.1:0", h.token, h, h.Close)
}

// Handler is a Route served by a listener that is not its own, such as a Gate's
// (Gate.Route): a client in a sandbox reaches it at the gate's address, so the real
// credential stays on the host. Like a started Route it checks the client's token first.
type Handler struct {
	header string // the header that carries the token and the credential
	want   string // the token as the client sends it
	token  string // never logged
	prefix string
	path   string
	proxy  *httputil.ReverseProxy
	log    zerolog.Logger
	stop   func()
	sent   atomic.Int64
}

// NewHandler checks r and builds its handler. Its Token is the key a client must send.
// Close it when no request is left.
func NewHandler(ctx context.Context, r Route) (*Handler, error) {
	up, err := url.Parse(r.Upstream)
	if err != nil || !loopback.HTTPSOrLocal(up) {
		return nil, fmt.Errorf("egress: upstream %q is not an https URL (http only to a loopback host)", r.Upstream)
	}
	if http.CanonicalHeaderKey(r.Header) == "" || (r.Value == "") == !r.NoCredential {
		return nil, errors.New("egress: a route needs a header and a value (or NoCredential, with no value)")
	}
	if r.NoCredential && up.Scheme != "http" {
		return nil, errors.New("egress: NoCredential is only for an http upstream on a loopback host")
	}
	rt, stop := transport(r.Transport)
	h := &Handler{header: r.Header, token: newToken(), prefix: r.Prefix, path: r.Path, stop: stop,
		log: zerolog.Ctx(ctx).With().Str("upstream", up.Host).Logger()}
	h.want = h.token
	if http.CanonicalHeaderKey(r.Header) == "Authorization" {
		h.want = "Bearer " + h.token
	}
	h.proxy = newProxy(up, rt, &h.log, func(out http.Header) {
		for _, k := range dropped {
			out.Del(k)
		}
		out.Del(r.Header)
		send := cmp.Or(r.Send, r.Header)
		out.Del(send) // the client's own copy of the header the credential goes in
		if !r.NoCredential {
			out.Set(send, r.Value)
		}
	})
	return h, nil
}

// transport is rt, or a transport of the caller's own like http.DefaultTransport when rt
// is nil; stop drops the idle connections of a transport made here.
func transport(rt http.RoundTripper) (http.RoundTripper, func()) {
	if rt != nil {
		return rt, func() {}
	}
	own := http.DefaultTransport.(*http.Transport).Clone()
	return own, own.CloseIdleConnections
}

// copyBuffers hands a reverse proxy its copy buffers from a pool, so a response does not
// allocate httputil's 32 KB default each time. It stores *[]byte so Put does not allocate.
type copyBuffers struct{ pool sync.Pool }

func newCopyBuffers() *copyBuffers {
	return &copyBuffers{pool: sync.Pool{New: func() any {
		b := make([]byte, 32*1024)
		return &b
	}}}
}

func (c *copyBuffers) Get() []byte  { return *c.pool.Get().(*[]byte) }
func (c *copyBuffers) Put(b []byte) { c.pool.Put(&b) }

// proxyBuffers is shared by every proxy this package builds.
var proxyBuffers httputil.BufferPool = newCopyBuffers()

// newProxy forwards to up, with headers set by header on the way out. Responses stream:
// server-sent events flow as they come.
func newProxy(up *url.URL, rt http.RoundTripper, log *zerolog.Logger, header func(http.Header)) *httputil.ReverseProxy {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(up)
			header(pr.Out.Header)
		},
		Transport:     rt,
		BufferPool:    proxyBuffers,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			log.Warn().Str("method", req.Method).Str("path", req.URL.Path).Err(err).Msg("egress: upstream request failed")
			w.WriteHeader(http.StatusBadGateway)
		},
	}
}

// ServeHTTP checks the client token and the path, then forwards with the real credential.
func (h *Handler) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	// First: a client without the token is never forwarded and learns nothing else.
	if !tokenOK(req.Header.Get(h.header), h.want) {
		h.log.Warn().Str("method", req.Method).Str("path", req.URL.Path).Msg("egress: no valid client token")
		http.Error(w, "egress: missing or wrong client token", http.StatusUnauthorized)
		return
	}
	if !allowed(req.URL.Path, h.prefix) || (h.path != "" && req.URL.Path != h.path) {
		h.log.Warn().Str("method", req.Method).Str("path", req.URL.Path).Msg("egress: path refused")
		http.Error(w, "egress: path not allowed", http.StatusForbidden)
		return
	}
	h.sent.Add(1)
	h.proxy.ServeHTTP(w, req)
}

// Mux serves a request whose path starts with prefix ("/ahto/") with h, and any other
// with def. h sees the path without the prefix and without the client's query, so a
// client cannot add to the query its route's upstream fixes. A gate's Route is one
// handler; Mux is how it serves a second route beside the model's. The path is matched
// as it is sent, with no cleaning or redirect, so def sees what it saw before.
func Mux(def http.Handler, prefix string, h http.Handler) http.Handler {
	trim := strings.TrimSuffix(prefix, "/")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, prefix) {
			def.ServeHTTP(w, r)
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path, r2.URL.RawPath, r2.URL.RawQuery = strings.TrimPrefix(r.URL.Path, trim), "", ""
		h.ServeHTTP(w, r2)
	})
}

// Token is the secret a client must send in the route's header: a fresh random value
// per handler, good for nothing else. Never log it.
func (h *Handler) Token() string { return h.token }

// Sent is how many requests passed the checks and went upstream.
func (h *Handler) Sent() int64 { return h.sent.Load() }

// Close drops the handler's idle upstream connections. It is safe to call more than once.
func (h *Handler) Close() { h.stop() }

// serve listens on addr, which must be a loopback address, and serves h until ctx ends
// or Close. token is the server's client secret, which h checks. stop runs in Close once
// Serve has returned, and at once when serve fails.
func serve(ctx context.Context, addr, token string, h http.Handler, stop func()) (*Server, error) {
	if !loopback.Addr(addr) {
		stop()
		return nil, fmt.Errorf("egress: listen address %q is not loopback", addr)
	}
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		stop()
		return nil, fmt.Errorf("egress: listen: %w", err)
	}
	s := &Server{url: "http://" + lis.Addr().String(), token: token, stop: stop, done: make(chan struct{})}
	s.srv = &http.Server{Handler: h, ReadHeaderTimeout: 30 * time.Second}
	go func() {
		defer close(s.done)
		_ = s.srv.Serve(lis)
	}()
	go func() {
		select {
		case <-ctx.Done():
			s.Close()
		case <-s.done:
		}
	}()
	return s, nil
}

// URL is the server's base URL, such as http://127.0.0.1:41234. It holds no secret and
// may be logged.
func (s *Server) URL() string { return s.url }

// Token is the secret a client must present: a fresh random value per server. A Route
// takes it in its header (after "Bearer " for Authorization); a Gate takes it as the
// password of Proxy-Authorization Basic. Never log it.
func (s *Server) Token() string { return s.token }

// ProxyURL is URL with the token as its password, such as
// http://ahto:<token>@127.0.0.1:41234: the value to put in HTTPS_PROXY for a Gate. It
// carries the secret; never log it.
func (s *Server) ProxyURL() string {
	u, _ := url.Parse(s.url)
	u.User = url.UserPassword("ahto", s.token)
	return u.String()
}

// Close stops the listener, ends requests and tunnels in flight and waits for them to
// stop. It is safe to call more than once.
func (s *Server) Close() {
	s.once.Do(func() {
		_ = s.srv.Close()
		<-s.done
		s.stop()
	})
}

// allowed reports whether p may be forwarded: no "." or ".." segment, and under prefix
// when one is set.
func allowed(p, prefix string) bool {
	if strings.Contains(p+"/", "/../") || strings.Contains(p+"/", "/./") {
		return false
	}
	return prefix == "" || strings.HasPrefix(p, prefix)
}
