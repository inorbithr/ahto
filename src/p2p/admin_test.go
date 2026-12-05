package p2p

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/protocol"
)

// The admin gateway (atlas/rfc/0014, note of 2026-12-05) serves P2PService on loopback
// and nothing else, and never binds a non-loopback address.
func TestAdminGatewayServesOnlyP2P(t *testing.T) {
	local, err := NewServer(nil, nil).Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.NewAdmin(context.Background(), "127.0.0.1:0", "test", "", zerolog.Nop(), local)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	srv := httptest.NewServer(g.Router())
	defer srv.Close()
	// httptest listens on 127.0.0.1, so the guard sees a loopback peer and Host.
	for path, want := range map[string]int{
		"/v1/p2p/networks":  http.StatusOK,
		"/v1/base/ping":     http.StatusNotFound, // base.* is not in the catalog
		"/v1/base/info":     http.StatusNotFound,
		"/v1/base/services": http.StatusNotFound,
	} {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("GET %s: %d, want %d", path, res.StatusCode, want)
		}
	}
	for _, r := range g.Rpcs() {
		if r.Backend != "p2p" {
			t.Errorf("the admin gateway serves %s", r.Name)
		}
	}
	// A request from another machine is refused even though the gateway has no sign-in.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/p2p/networks", nil)
	req.RemoteAddr = "10.0.0.5:4000"
	rec := httptest.NewRecorder()
	g.Router().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("remote peer: %d, want 403", rec.Code)
	}
}

func TestAdminGatewayRefusesNonLoopback(t *testing.T) {
	local, _ := NewServer(nil, nil).Local()
	for _, addr := range []string{"0.0.0.0:8081", "10.0.0.5:8081", "example.com:8081", ":8081", "nonsense"} {
		if _, err := protocol.NewAdmin(context.Background(), addr, "test", "", zerolog.Nop(), local); err == nil {
			t.Errorf("NewAdmin(%q) took a non-loopback address", addr)
		}
	}
	var s protocol.Settings
	s.SetDefaults()
	s.AdminListen = "0.0.0.0:8081"
	if s.Validate() == nil {
		t.Error("protocol.admin_listen 0.0.0.0 passed Validate")
	}
	s.AdminListen = "127.0.0.1:8081"
	if err := s.Validate(); err != nil {
		t.Error(err)
	}
}

// An admin gateway made with a write token (#937) refuses a write without it, accepts it
// with the Ahto-Write header, and still answers reads without one. Without a token the
// loopback boundary alone applies, as before.
func TestAdminGatewayWriteToken(t *testing.T) {
	local, err := NewServer(nil, nil).Local()
	if err != nil {
		t.Fatal(err)
	}
	post := func(g *protocol.Gateway, token string) int {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/p2p/networks", strings.NewReader(`{"network":"acme"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:4000"
		req.Host = "127.0.0.1:8081"
		if token != "" {
			req.Header.Set(protocol.WriteHeader, token)
		}
		rec := httptest.NewRecorder()
		g.Router().ServeHTTP(rec, req)
		return rec.Code
	}
	g, err := protocol.NewAdmin(context.Background(), "127.0.0.1:0", "test", "s3cret", zerolog.Nop(), local)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	if c := post(g, ""); c != http.StatusForbidden {
		t.Errorf("write without the token: %d, want 403", c)
	}
	if c := post(g, "wrong"); c != http.StatusForbidden {
		t.Errorf("write with a wrong token: %d, want 403", c)
	}
	if c := post(g, "s3cret"); c == http.StatusForbidden {
		t.Errorf("write with the token was refused: %d", c)
	}
	rec := httptest.NewRecorder()
	get := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/p2p/networks", nil)
	get.RemoteAddr = "127.0.0.1:4000"
	get.Host = "127.0.0.1:8081"
	g.Router().ServeHTTP(rec, get)
	if rec.Code != http.StatusOK {
		t.Errorf("read without the token: %d, want 200", rec.Code)
	}
	open, err := protocol.NewAdmin(context.Background(), "127.0.0.1:0", "test", "", zerolog.Nop(), local)
	if err != nil {
		t.Fatal(err)
	}
	defer open.Close()
	if c := post(open, ""); c == http.StatusForbidden {
		t.Errorf("no token set: write refused %d", c)
	}
}
