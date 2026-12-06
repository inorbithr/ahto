package egress

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/internal/loopback"
)

// Passthrough forwards to one fixed upstream with the client's own credential: the
// client already holds its key (an agent the person signed in), so there is nothing to
// keep from it, and the route only decides where its requests may go. The upstream is
// https, or plain http on a loopback host (a model server on this machine). Requests
// leave asking for no encoding, so the transport takes gzip upstream and hands back plain
// bytes, which a tee can read as they pass.
type Passthrough struct {
	proxy *httputil.ReverseProxy
	log   zerolog.Logger
	stop  func()
}

// NewPassthrough checks upstream and builds its handler. rt nil means a transport of its
// own. Close it when no request is left.
func NewPassthrough(ctx context.Context, upstream string, rt http.RoundTripper) (*Passthrough, error) {
	up, err := url.Parse(upstream)
	if err != nil || up.Host == "" || (up.Scheme != "https" && (up.Scheme != "http" || !loopback.Host(up.Hostname()))) {
		return nil, fmt.Errorf("egress: upstream %q is neither https nor http on loopback", upstream)
	}
	rt, stop := transport(rt)
	p := &Passthrough{stop: stop, log: zerolog.Ctx(ctx).With().Str("upstream", up.Host).Logger()}
	p.proxy = newProxy(up, rt, &p.log, func(out http.Header) {
		out.Del("Proxy-Authorization")
		out.Del("Accept-Encoding")
	})
	return p, nil
}

// ServeHTTP forwards req unless its path holds a "." or ".." segment.
func (p *Passthrough) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if !allowed(req.URL.Path, "") {
		p.log.Warn().Str("method", req.Method).Str("path", req.URL.Path).Msg("egress: path refused")
		http.Error(w, "egress: path not allowed", http.StatusForbidden)
		return
	}
	p.proxy.ServeHTTP(w, req)
}

// Close drops the idle upstream connections of a transport of its own. It is safe to call
// more than once.
func (p *Passthrough) Close() { p.stop() }
