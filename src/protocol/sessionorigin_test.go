package protocol

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	_ "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1" // register every service the walk below reads
	_ "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	_ "github.com/inorbithr/ahto/sdk/go/ahto/decide/v1"
	_ "github.com/inorbithr/ahto/sdk/go/ahto/deps/v1"
	_ "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	_ "github.com/inorbithr/ahto/sdk/go/ahto/identity/v1"
	optionsv1 "github.com/inorbithr/ahto/sdk/go/ahto/options/v1"
	_ "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	_ "github.com/inorbithr/ahto/sdk/go/ahto/security/v1"
	_ "github.com/inorbithr/ahto/sdk/go/ahto/settings/v1"
	_ "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	_ "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol/keyrule"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

func allowAll(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "p1", nil }

// A WebSocket upgrade that carries the session cookie needs the gateway's own origin, as a write does,
// with allow_remote on or off: the connection it opens makes writes. A session in the header, which a
// browser does not attach, and an upgrade with no Origin (a program) are not held to it.
func TestWebSocketSessionCookieOrigin(t *testing.T) {
	secret := strings.Repeat("ab", 32)
	cookie := "Cookie"
	cv := SessionCookie + "=" + secret
	for _, remote := range []bool{false, true} {
		_, url := serveWith(t, Settings{AllowRemote: remote, WriteToken: "t"}, Options{Authorize: allowAll})
		for _, path := range []string{"/ws", "/mqtt"} {
			for _, tc := range []struct {
				name   string
				header []string
				ok     bool
			}{
				{"cookie, foreign origin", []string{cookie, cv, "Origin", "https://example.com"}, false},
				{"cookie, other loopback port", []string{cookie, cv, "Origin", "http://127.0.0.1:1"}, false},
				{"cookie, own origin", []string{cookie, cv, "Origin", url}, true},
				{"cookie, no origin", []string{cookie, cv}, true},
				{"cookie, cross-site fetch metadata", []string{cookie, cv, "Sec-Fetch-Site", "cross-site"}, false},
				{"session header and cookie, foreign origin", []string{SessionHeader, secret, cookie, cv, "Origin", "https://example.com"}, remote}, // with allow_remote off the foreign Origin is refused as not local, header or not
				{"no session, foreign origin", []string{"Origin", "https://example.com"}, remote},
			} {
				t.Run(path+" remote="+map[bool]string{false: "off", true: "on"}[remote]+" "+tc.name, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
					defer cancel()
					opts := &websocket.DialOptions{HTTPHeader: http.Header{}}
					for i := 0; i+1 < len(tc.header); i += 2 {
						opts.HTTPHeader.Set(tc.header[i], tc.header[i+1])
					}
					if path == "/mqtt" {
						opts.Subprotocols = []string{"mqtt"}
					}
					c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(url, "http")+path, opts) //nolint:bodyclose // the library closes it
					if err == nil {
						_ = c.CloseNow()
					}
					if tc.ok && err != nil {
						t.Fatalf("refused: %v", err)
					}
					if !tc.ok && (err == nil || resp == nil || resp.StatusCode != http.StatusForbidden) {
						t.Fatalf("err %v, resp %v; want a 403", err, resp)
					}
				})
			}
		}
	}
}

// PUT, PATCH and DELETE with the session cookie from a foreign origin are refused by the guard before
// routing, like POST; from the gateway's own origin they pass the guard (the route then answers).
func TestSessionWriteOtherMethods(t *testing.T) {
	_, url := serveWith(t, Settings{AllowRemote: true, WriteToken: "t"}, Options{Authorize: allowAll})
	secret := strings.Repeat("ab", 32)
	cookie := []string{"Cookie", SessionCookie + "=" + secret, "Ahto-Write", "t"}
	for _, m := range []string{"PUT", "PATCH", "DELETE"} {
		code, out := do(t, m, url+"/v1/base/watch", "{}", append(append([]string{}, cookie...), "Origin", "https://example.com")...)
		if code != 403 || !strings.Contains(out, ReasonForeignOrigin) {
			t.Errorf("%s foreign origin: %d %s; want 403 %s", m, code, out, ReasonForeignOrigin)
		}
		code, out = do(t, m, url+"/v1/base/watch", "{}", append(append([]string{}, cookie...), "Origin", url)...)
		if code == 403 {
			t.Errorf("%s own origin: %d %s; want it past the guard", m, code, out)
		}
	}
}

// A session in the header (the key a program sends) wins over a cookie that comes with it, so the
// origin rule does not apply: callerOf reads the header first, and sessionWriteRefused lets a header
// session through. The cookie alone is held to the rule.
func TestSessionHeaderWinsOverCookie(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{Authorize: allowAll})
	secret := strings.Repeat("ab", 32)
	other := strings.Repeat("cd", 32)
	body := `{"count":1,"interval_ms":1}`
	both := []string{SessionHeader, secret, "Cookie", SessionCookie + "=" + other, "Origin", "http://127.0.0.1:1"}
	if code, out := do(t, "POST", url+"/v1/base/watch", body, both...); code != 200 {
		t.Errorf("header and cookie, foreign origin: %d %s; want 200", code, out)
	}
	if code, _ := do(t, "POST", url+"/v1/base/watch", body, both[2:]...); code != 403 {
		t.Errorf("cookie alone, foreign origin: %d; want 403", code)
	}
}

// Behind a trusted proxy (allow_remote) the proxy sets X-Forwarded-Host to the public host and the
// browser's Origin is that host: the write passes the guard and reaches the backend.
func TestSessionWriteForwardedHostAllowed(t *testing.T) {
	_, url := serveWith(t, Settings{AllowRemote: true, WriteToken: "t", TrustedProxies: AddressList{"127.0.0.1"}}, Options{Authorize: allowAll})
	secret := strings.Repeat("ab", 32)
	h := func(origin, xfh string) []string {
		return []string{"Cookie", SessionCookie + "=" + secret, "Origin", origin, "X-Forwarded-Host", xfh, "X-Forwarded-For", "203.0.113.9", "Ahto-Write", "t"}
	}
	const body = `{"count":1,"interval_ms":1}`
	if code, out := do(t, "POST", url+"/v1/base/watch", body, h("https://demo.example", "demo.example")...); code != 200 {
		t.Errorf("origin equals X-Forwarded-Host: %d %s; want 200", code, out)
	}
	if code, out := do(t, "POST", url+"/v1/base/watch", body, h("https://evil.example", "demo.example")...); code != 403 || !strings.Contains(out, ReasonForeignOrigin) {
		t.Errorf("origin differs from X-Forwarded-Host: %d %s; want 403", code, out)
	}
}

// Hosts as the browser and a proxy spell them: an IPv6 host in brackets, a default port left out of the
// Origin or put in the Host, and the other way round, are one origin; another port or host is not.
func TestOwnOriginSpellings(t *testing.T) {
	for _, tc := range []struct {
		origin, host string
		want         bool
	}{
		{"http://[::1]:8080", "[::1]:8080", true},
		{"http://[::1]:8080", "[::1]:8081", false},
		{"http://[::1]", "[::1]:80", true},
		{"https://[::1]", "[::1]:443", true},
		{"https://[::1]:443", "[::1]", true},
		{"http://[::1]", "[::1]", true},
		{"http://[::1]:8080", "[::2]:8080", false},
		{"http://h.example", "h.example:80", true},
		{"https://h.example", "h.example:443", true},
		{"http://h.example:80", "h.example", true},
		{"https://h.example:443", "h.example", true},
		{"http://h.example", "h.example:443", false},
		{"https://h.example", "h.example:80", false},
		{"http://h.example", "h.example:8080", false},
		{"HTTP://H.Example", "h.example", true},
		{"http://h.example", "", false},
		{"null", "h.example", false},
	} {
		if got := OwnOrigin(tc.origin, tc.host); got != tc.want {
			t.Errorf("OwnOrigin(%q, %q) = %v, want %v", tc.origin, tc.host, got, tc.want)
		}
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/v1/x", nil)
		r.Host = tc.host
		r.Header.Set("Origin", tc.origin)
		if got := !sessionWriteRefused(r, &Caller{HasSession: true}); got != tc.want {
			t.Errorf("write, Origin %q, Host %q: allowed = %v, want %v", tc.origin, tc.host, got, tc.want)
		}
	}
}

// knownGetWrites are rpcs with a GET binding that their own proto declares a write (a stream that takes
// something over); a cookie-authenticated GET is exempt from the origin rule, so each is listed here
// with its follow-up and the test fails when one is added, or when one is fixed and still listed.
var knownGetWrites = map[protoreflect.FullName]string{
	"ahto.p2p.v1.PhoneLinkService.WatchLink": "declares read_only: false (it takes the link from the running app); a proto change is its own PR",
}

// Every rpc with a GET binding, on any of its routes, is a read: a cookie-authenticated GET is exempt
// from the origin rule, so none may change state. Its declared need is not tasks.write or source.write
// (runs.dispatch and network.admin also cover reads, so they say nothing), its tool hint does not say it
// writes, and it is read-only by keyrule. The services are the ones every backend registers.
func TestGetBindingsAreReads(t *testing.T) {
	seen, listed := 0, map[protoreflect.FullName]bool{}
	protoregistry.GlobalFiles.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		if !strings.HasPrefix(string(fd.Package()), "ahto.") {
			return true
		}
		for i := range fd.Services().Len() {
			svc := fd.Services().Get(i)
			rpcs, err := transcode.Rpcs("x", []protoreflect.ServiceDescriptor{svc})
			if err != nil {
				t.Fatal(err)
			}
			for j := range rpcs {
				rpc := &rpcs[j]
				get := false
				for _, b := range rpc.Bindings {
					get = get || b.Verb == http.MethodGet
				}
				if !get {
					continue
				}
				seen++
				name := rpc.Method.FullName()
				var bad []string
				if n := Needs(rpc); n == optionsv1.Need_NEED_TASKS_WRITE || n == optionsv1.Need_NEED_SOURCE_WRITE {
					bad = append(bad, "needs "+NeedName(n))
				}
				if h := keyrule.Hints(rpc); h != nil && h.ReadOnly != nil && !h.GetReadOnly() {
					bad = append(bad, "its tool hint says it is not read-only")
				}
				if !keyrule.ReadOnly(rpc) {
					bad = append(bad, "it is not read-only")
				}
				if _, known := knownGetWrites[name]; known {
					listed[name] = true
				} else if len(bad) > 0 {
					t.Errorf("%s has a GET binding but %s", name, strings.Join(bad, ", "))
				}
			}
		}
		return true
	})
	for name := range knownGetWrites {
		if !listed[name] {
			t.Errorf("%s is listed as a GET write but no longer has a GET binding; drop it from knownGetWrites", name)
		}
	}
	if seen < 20 {
		t.Fatalf("walked %d GET rpcs; the registry is not loaded", seen)
	}
}
