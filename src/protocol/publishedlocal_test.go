package protocol

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// The container rule (atlas/rfc/0053): a caller on this machine counts as ThisMachine, one from
// outside does not. In a container the caller on this machine arrives from the bridge's gateway
// address, which Options.PublishedPeers names; another container and a remote caller do not, and
// protocol.allow_remote alone makes nobody this machine.
func TestThisMachine(t *testing.T) {
	peers, err := ParsePublishedPeers("history.container_peer", AddressList{"172.17.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePublishedPeers("history.container_peer", AddressList{"172.17.0.0/16"}); err == nil {
		t.Error("a range admits every container: want it refused")
	}
	native := Settings{}
	open := Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: "t"}
	const bridge, local = "172.17.0.1:5555", "127.0.0.1:8088"
	for _, tc := range []struct {
		name         string
		s            Settings
		peer         bool
		path, remote string
		host         string
		hdr          []string
		want         bool
	}{
		{"loopback", native, false, "/v1/history/status", "127.0.0.1:5000", local, nil, true},
		{"container, published port", open, true, "/v1/history/status", bridge, local, []string{"Origin", "http://127.0.0.1:8088"}, true},
		{"container, a path with a colon", open, true, "/v1/history:forget", bridge, local, nil, true},
		{"container, setting empty", open, false, "/v1/history/status", bridge, local, nil, false},
		{"another container", open, true, "/v1/history/status", "172.17.0.3:5555", local, nil, false},
		{"remote caller", open, true, "/v1/history/status", "203.0.113.9:5555", local, nil, false},
		{"remote caller with the write token", open, true, "/v1/history/status", "203.0.113.9:5555", local, []string{WriteHeader, "t"}, false},
		{"outside name", open, true, "/v1/history/status", bridge, "192.168.1.5:8088", nil, false},
		{"rebinding name", open, true, "/v1/history/status", bridge, "evil.example:8088", nil, false},
		{"another site's page", open, true, "/v1/history/status", bridge, local, []string{"Origin", "https://evil.example"}, false},
		{"behind a proxy", open, true, "/v1/history/status", bridge, local, []string{"X-Forwarded-For", "203.0.113.9"}, false},
		{"loopback, allow_remote, no token", open, true, "/v1/history/status", "127.0.0.1:5000", local, nil, false},
		{"loopback, allow_remote, token", open, true, "/v1/history/status", "127.0.0.1:5000", local, []string{WriteHeader, "t"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := Options{Version: "test", Environment: "development"}
			if tc.peer {
				opts.PublishedPeers = peers
			}
			g, err := New(t.Context(), tc.s, opts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(g.Close)
			var c *Caller
			h := g.guard(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { c = CallerOf(r.Context()) }))
			r := httptest.NewRequestWithContext(t.Context(), "GET", tc.path, nil)
			r.RemoteAddr, r.Host = tc.remote, tc.host
			for i := 0; i+1 < len(tc.hdr); i += 2 {
				r.Header.Set(tc.hdr[i], tc.hdr[i+1])
			}
			h.ServeHTTP(httptest.NewRecorder(), r)
			if c.ThisMachine() != tc.want {
				t.Errorf("ThisMachine = %v, want %v (%+v)", c.ThisMachine(), tc.want, c)
			}
		})
	}
}
