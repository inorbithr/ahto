package protocol

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// protocol.sign_in_peers lets the sign-in routes take a browser that came through a container's
// published port: the bridge peer with a loopback Host, no forwarding header. A peer outside the
// list, a Host that is not this machine's, a proxy header and a gateway without allow_remote are
// not taken, and the flag is never Loopback.
func TestSignInPeers(t *testing.T) {
	const bridge = "172.17.0.1:5555"
	runAt := func(t *testing.T, path string, s Settings, remote, host string, hdr ...string) (code int, c *Caller) {
		t.Helper()
		g, err := New(t.Context(), s, Options{Version: "test", Environment: "development"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		h := g.guard(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { c = CallerOf(r.Context()) }))
		r := httptest.NewRequestWithContext(t.Context(), "GET", path, nil)
		r.RemoteAddr, r.Host = remote, host
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code, c
	}
	run := func(t *testing.T, s Settings, remote, host string, hdr ...string) (int, *Caller) {
		t.Helper()
		return runAt(t, "/signin/callback", s, remote, host, hdr...)
	}
	on := Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: "t", SignInPeers: AddressList{"172.17.0.1/32"}}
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
	t.Run("only the sign-in paths", func(t *testing.T) {
		for _, path := range []string{"/rpc", "/api/healthz", "/v1/base/watch", "/signinx", "/", "/signin/../rpc/x", "/signin/%2e%2e/rpc/x", "/signin/./../api/healthz"} {
			if _, c := runAt(t, path, on, bridge, "127.0.0.1:8088"); c != nil && (c.SignInLocal || c.LocalBrowser()) {
				t.Errorf("%s: a bridge peer must not be a local browser outside /signin/", path)
			}
		}
		if _, c := runAt(t, "/signin/begin/x", on, bridge, "127.0.0.1:8088"); !c.SignInLocal {
			t.Error("/signin/begin: a bridge peer is a local browser")
		}
		// A gRPC call to a /signin/ path is no browser.
		g, err := New(t.Context(), on, Options{Version: "test", Environment: "development"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		var gc *Caller
		h := g.guard(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { gc = CallerOf(r.Context()) }))
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/signin/begin/x", nil)
		r.ProtoMajor, r.RemoteAddr, r.Host = 2, bridge, "127.0.0.1:8088"
		r.Header.Set("Content-Type", "application/grpc")
		h.ServeHTTP(httptest.NewRecorder(), r)
		if gc != nil && (gc.SignInLocal || gc.LocalBrowser()) {
			t.Error("a gRPC request must not be a local browser")
		}
		// Another container on the bridge is not the listed gateway address.
		if _, c := run(t, on, "172.17.0.7:5555", "127.0.0.1:8088"); c.LocalBrowser() {
			t.Error("a container that is not the listed address must not be a local browser")
		}
	})
	t.Run("never the console", func(t *testing.T) {
		// A bridge peer that sends the gateway's write token is still no console: SignInLocal feeds
		// neither ConsoleToken nor Console(), and the founder claim reads Console().
		_, c := runAt(t, "/signin/begin/x", on, bridge, "127.0.0.1:8088", "Ahto-Write", "t")
		if !c.SignInLocal || c.ConsoleToken || c.Console() || c.IsLoopback() || c.LocalSocket() {
			t.Errorf("caller %+v: want SignInLocal alone", c)
		}
		if (&Caller{SignInLocal: true, ConsoleToken: true}).Console() {
			t.Error("Console() must not read SignInLocal")
		}
	})
	t.Run("trusted proxy wins", func(t *testing.T) {
		both := on
		both.TrustedProxies = AddressList{"172.17.0.1"}
		if _, c := run(t, both, bridge, "127.0.0.1:8088"); c.LocalBrowser() {
			t.Error("a listed proxy is never a local browser")
		}
	})
	t.Run("one address is valid", func(t *testing.T) {
		for _, e := range []string{"172.17.0.1", "172.17.0.1/32", "fd00::1", "fd00::1/128"} {
			if _, err := ParseSignInPeers(AddressList{e}); err != nil {
				t.Errorf("%s: %v", e, err)
			}
		}
	})
	t.Run("validation", func(t *testing.T) {
		for _, s := range []Settings{
			{AllowRemote: true, Listen: "0.0.0.0:8080", SignInPeers: AddressList{"0.0.0.0/0"}},
			{AllowRemote: true, Listen: "0.0.0.0:8080", SignInPeers: AddressList{"nope"}},
			{AllowRemote: true, Listen: "0.0.0.0:8080", SignInPeers: AddressList{"172.17.0.0/16"}}, // a range
			{AllowRemote: true, Listen: "0.0.0.0:8080", SignInPeers: AddressList{"fd00::/64"}},
			{SignInPeers: AddressList{"172.17.0.1"}}, // no allow_remote
		} {
			if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "sign_in_peers") {
				t.Errorf("%v: Validate = %v, want a sign_in_peers error", s.SignInPeers, err)
			}
		}
	})
}

// LocalBrowser is the one reader of Caller.SignInLocal outside the guard that sets it: nothing
// else (a write gate, the console, the founder claim) may take the flag as locality.
func TestSignInLocalHasOneReader(t *testing.T) {
	root := filepath.Join("..", "..")
	allowed := map[string]bool{
		filepath.Join(root, "src", "protocol", "principal.go"): true, // the field and LocalBrowser
		filepath.Join(root, "src", "protocol", "http.go"):      true, // the guard sets it
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git" || d.Name() == "target") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || allowed[path] {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(b), "SignInLocal") {
			t.Errorf("%s reads SignInLocal: use LocalBrowser, and only in the sign-in routes", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
