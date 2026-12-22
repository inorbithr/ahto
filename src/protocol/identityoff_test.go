package protocol

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"
)

// A gateway with no identity service answers a call to an identity route with the reason, not a bare
// "no route"; a route that is no identity route stays a 404.
func TestIdentityOffReason(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		off    func(context.Context) (string, string)
		want   int
		reason string
	}{
		"no hook":          {nil, http.StatusNotFound, ""},
		"off":              {func(context.Context) (string, string) { return ReasonIdentityOff, "found a network" }, http.StatusBadRequest, ReasonIdentityOff},
		"restart required": {func(context.Context) (string, string) { return ReasonRestartRequired, "restart it" }, http.StatusBadRequest, ReasonRestartRequired},
	} {
		t.Run(name, func(t *testing.T) {
			g, err := New(ctx, Settings{}, Options{Logger: zerolog.Nop(), Local: []Local{echo(t, "echo")}, IdentityOff: tc.off})
			if err != nil {
				t.Fatal(err)
			}
			defer g.Close()
			do := func(method, path string) *httptest.ResponseRecorder {
				w := httptest.NewRecorder()
				g.RESTHandler().ServeHTTP(w, httptest.NewRequestWithContext(ctx, method, path, strings.NewReader("{}")))
				return w
			}
			w := do(http.MethodPost, "/v1/identity/provider/start")
			if w.Code != tc.want || !strings.Contains(w.Body.String(), tc.reason) {
				t.Fatalf("start: %d %s, want %d %q", w.Code, w.Body, tc.want, tc.reason)
			}
			if w := do(http.MethodPost, "/v1/nothing/here"); w.Code != http.StatusNotFound {
				t.Fatalf("not an identity route: %d", w.Code)
			}
		})
	}
}

// The address the caller reached the gateway on is the Host header; X-Forwarded-Host counts only with
// allow_remote and a peer on this machine or in trusted_proxies.
func TestReachedAt(t *testing.T) {
	ctx := context.Background()
	mk := func(s Settings) *Gateway {
		g, err := New(ctx, s, Options{Logger: zerolog.Nop(), Local: []Local{echo(t, "echo")}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		return g
	}
	req := func(peer, host, fwd string) *http.Request {
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
		r.RemoteAddr, r.Host = peer, host
		if fwd != "" {
			r.Header.Set("X-Forwarded-Host", fwd)
		}
		return r
	}
	plain, remote := mk(Settings{}), mk(Settings{AllowRemote: true, WriteToken: "t", TrustedProxies: []string{"10.0.0.0/8"}})
	for name, tc := range map[string]struct {
		g    *Gateway
		r    *http.Request
		want string
	}{
		"host":                         {plain, req("127.0.0.1:5", "127.0.0.1:8088", ""), "127.0.0.1:8088"},
		"forwarded ignored, no remote": {plain, req("127.0.0.1:5", "127.0.0.1:8088", "127.0.0.1:9"), "127.0.0.1:8088"},
		"forwarded from loopback":      {remote, req("127.0.0.1:5", "gw:8088", "127.0.0.1:9090, other"), "127.0.0.1:9090"},
		"forwarded from trusted":       {remote, req("10.1.2.3:5", "gw:8088", "127.0.0.1:9090"), "127.0.0.1:9090"},
		"forwarded from a stranger":    {remote, req("203.0.113.9:5", "gw:8088", "127.0.0.1:9090"), "gw:8088"},
	} {
		if got := tc.g.reachedAt(tc.r); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
