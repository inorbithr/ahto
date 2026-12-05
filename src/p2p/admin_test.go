package p2p

import (
	"context"
	"net/http"
	"net/http/httptest"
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
	g, err := protocol.NewAdmin(context.Background(), "127.0.0.1:0", "test", zerolog.Nop(), local)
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
		if _, err := protocol.NewAdmin(context.Background(), addr, "test", zerolog.Nop(), local); err == nil {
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
