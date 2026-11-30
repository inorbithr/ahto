// Package egress keeps a secret out of the process that uses it. A Route is a local
// listener that forwards plain HTTP to one fixed upstream over TLS and adds the real
// credential on the way out, so the client only ever holds a placeholder.
//
// It knows nothing about agents: anything that speaks HTTP to one API can sit behind it.
package egress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog"
)

// Route is one upstream and the credential added to every request sent to it.
type Route struct {
	// Upstream is the base URL requests go to. It must be https. A path in it is
	// joined in front of the request's path.
	Upstream string
	// Header is the header that carries the credential, such as "x-api-key".
	Header string
	// Value is the credential. It is never logged.
	Value string
	// Prefix, when set, is the only request path the route forwards ("/v1/"). Any
	// other path is refused with 403.
	Prefix string
	// Transport sends the requests upstream. Nil means a transport of the route's own,
	// like http.DefaultTransport.
	Transport http.RoundTripper
}

// dropped are the auth headers a client may send; every one is removed before the
// route sets its own.
var dropped = []string{"Authorization", "X-Api-Key", "Proxy-Authorization"}

// Server is a running Route.
type Server struct {
	url  string
	srv  *http.Server
	own  *http.Transport // closed with the server; nil when the route gave its own
	done chan struct{}   // closed when Serve has returned
	once sync.Once
}

// Start listens on a random port of 127.0.0.1 and serves r until ctx ends or Close.
func Start(ctx context.Context, r Route) (*Server, error) {
	up, err := url.Parse(r.Upstream)
	if err != nil || up.Scheme != "https" || up.Host == "" {
		return nil, fmt.Errorf("egress: upstream %q is not an https URL", r.Upstream)
	}
	if http.CanonicalHeaderKey(r.Header) == "" || r.Value == "" {
		return nil, errors.New("egress: a route needs a header and a value")
	}
	s := &Server{done: make(chan struct{})}
	rt := r.Transport
	if rt == nil {
		s.own = http.DefaultTransport.(*http.Transport).Clone()
		rt = s.own
	}
	log := zerolog.Ctx(ctx).With().Str("upstream", up.Host).Logger()
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(up)
			for _, h := range dropped {
				pr.Out.Header.Del(h)
			}
			pr.Out.Header.Del(r.Header)
			pr.Out.Header.Set(r.Header, r.Value)
		},
		Transport:     rt,
		FlushInterval: -1, // server-sent events flow as they come
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			log.Warn().Str("method", req.Method).Str("path", req.URL.Path).Err(err).Msg("egress: upstream request failed")
			w.WriteHeader(http.StatusBadGateway)
		},
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if !allowed(req.URL.Path, r.Prefix) {
			log.Warn().Str("method", req.Method).Str("path", req.URL.Path).Msg("egress: path refused")
			http.Error(w, "egress: path not allowed", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, req)
	})
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("egress: listen: %w", err)
	}
	s.url = "http://" + lis.Addr().String()
	s.srv = &http.Server{Handler: handler, ReadHeaderTimeout: 30 * time.Second}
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

// URL is the route's base URL, such as http://127.0.0.1:41234.
func (s *Server) URL() string { return s.url }

// Close stops the listener, ends requests in flight and waits for the server to stop.
// It is safe to call more than once.
func (s *Server) Close() {
	s.once.Do(func() {
		_ = s.srv.Close()
		<-s.done
		if s.own != nil {
			s.own.CloseIdleConnections()
		}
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
