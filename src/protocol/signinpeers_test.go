package protocol

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// protocol.sign_in_peers lets the sign-in routes take a browser that came through a container's
// published port: the bridge peer with a loopback Host, no forwarding header. A peer outside the
// list, a Host that is not this machine's, a proxy header and a gateway without allow_remote are
// not taken, and the flag is never Loopback.
func TestSignInPeers(t *testing.T) {
	const bridge = "172.17.0.1:5555"
	run := func(t *testing.T, s Settings, remote, host string, hdr ...string) (code int, c *Caller) {
		t.Helper()
		g, err := New(t.Context(), s, Options{Version: "test", Environment: "development"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		h := g.guard(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { c = CallerOf(r.Context()) }))
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/signin/callback", nil)
		r.RemoteAddr, r.Host = remote, host
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, c
	}
	on := Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: "t", SignInPeers: AddressList{"172.17.0.0/16"}}
	t.Run("loopback browser is local", func(t *testing.T) {
		if _, c := run(t, Settings{}, "127.0.0.1:5000", "127.0.0.1:8088"); !c.LocalBrowser() {
			t.Error("a loopback socket must be a local browser")
		}
	})
	t.Run("bridge peer with the setting", func(t *testing.T) {
		code, c := run(t, on, bridge, "127.0.0.1:8088", "Origin", "http://127.0.0.1:8088")
		if code != 200 || !c.LocalBrowser() || !c.SignInLocal || c.Loopback || c.LocalSocket() {
			t.Errorf("code %d caller %+v: want SignInLocal only", code, c)
		}
	})
	t.Run("bridge peer without the setting", func(t *testing.T) {
		off := on
		off.SignInPeers = nil
		if _, c := run(t, off, bridge, "127.0.0.1:8088"); c.LocalBrowser() {
			t.Error("a bridge peer must not be local when the setting is empty")
		}
	})
	for name, tc := range map[string]struct {
		remote, host string
		hdr          []string
	}{
		"lan peer":           {"192.168.1.20:5555", "127.0.0.1:8088", nil},
		"lan host":           {bridge, "192.168.1.5:8088", nil},
		"foreign origin":     {bridge, "127.0.0.1:8088", []string{"Origin", "https://evil.example"}},
		"forwarding header":  {bridge, "127.0.0.1:8088", []string{"X-Forwarded-For", "203.0.113.9"}},
		"rebinding hostname": {bridge, "evil.example:8088", nil},
	} {
		t.Run(name, func(t *testing.T) {
			if _, c := run(t, on, tc.remote, tc.host, tc.hdr...); c != nil && c.LocalBrowser() {
				t.Errorf("%s must not be a local browser", name)
			}
		})
	}
	t.Run("trusted proxy wins", func(t *testing.T) {
		both := on
		both.TrustedProxies = AddressList{"172.17.0.1"}
		if _, c := run(t, both, bridge, "127.0.0.1:8088"); c.LocalBrowser() {
			t.Error("a listed proxy is never a local browser")
		}
	})
	t.Run("validation", func(t *testing.T) {
		for _, s := range []Settings{
			{AllowRemote: true, Listen: "0.0.0.0:8080", SignInPeers: AddressList{"0.0.0.0/0"}},
			{AllowRemote: true, Listen: "0.0.0.0:8080", SignInPeers: AddressList{"nope"}},
			{SignInPeers: AddressList{"172.17.0.1"}}, // no allow_remote
		} {
			if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "sign_in_peers") {
				t.Errorf("%v: Validate = %v, want a sign_in_peers error", s.SignInPeers, err)
			}
		}
	})
}
