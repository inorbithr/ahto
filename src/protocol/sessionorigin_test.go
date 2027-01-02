package protocol

import (
	"context"
	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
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

// secondPart is the second part of a page's session secret in these tests.
var secondPart = strings.Repeat("ef", 32)

// asPage is the headers of a page of the gateway at url that holds the session of secret and secondPart.
func asPage(url, secret string) []string {
	return []string{"Cookie", pageCookie(strings.TrimPrefix(url, "http://")) + "=" + secret, PageHeader, secondPart}
}

func allowAll(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "p1", nil }

// A WebSocket upgrade that carries the session cookie needs the gateway's own origin, as a write does,
// with allow_remote on or off: the connection it opens makes writes. A session in the header, which a
// browser does not attach, and an upgrade with no Origin (a program) are not held to it.
func TestWebSocketSessionCookieOrigin(t *testing.T) {
	secret := strings.Repeat("ab", 32)
	for _, remote := range []bool{false, true} {
		_, url := serveWith(t, Settings{AllowRemote: remote, WriteToken: "t"}, Options{Identity: Identity{Authorize: allowAll}})
		page := func(h ...string) []string { return append(asPage(url, secret), h...) }
		for _, path := range []string{"/ws", "/mqtt"} {
			for _, tc := range []struct {
				name   string
				header []string
				ok     bool
			}{
				{"cookie, foreign origin", page("Origin", "https://example.com"), false},
				{"cookie, other loopback port", page("Origin", "http://127.0.0.1:1"), false},
				{"cookie, own origin", page("Origin", url), true},
				{"cookie, no origin", page(), true},
				{"cookie, cross-site fetch metadata", page("Sec-Fetch-Site", "cross-site"), false},
				{"session header and cookie, foreign origin", page(SessionHeader, secret, "Origin", "https://example.com"), remote}, // with allow_remote off the foreign Origin is refused as not local, header or not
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
	_, url := serveWith(t, Settings{AllowRemote: true, WriteToken: "t"}, Options{Identity: Identity{Authorize: allowAll}})
	secret := strings.Repeat("ab", 32)
	cookie := append(asPage(url, secret), "Ahto-Write", "t")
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
	_, url := serveWith(t, Settings{}, Options{Identity: Identity{Authorize: allowAll}})
	secret := strings.Repeat("ab", 32)
	other := strings.Repeat("cd", 32)
	body := `{"count":1,"interval_ms":1}`
	both := append([]string{SessionHeader, secret}, append(asPage(url, other), "Origin", "http://127.0.0.1:1")...)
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
	_, url := serveWith(t, Settings{AllowRemote: true, WriteToken: "t", TrustedProxies: AddressList{"127.0.0.1"}}, Options{Identity: Identity{Authorize: allowAll}})
	secret := strings.Repeat("ab", 32)
	h := func(origin, xfh string) []string {
		return append(asPage(url, secret), "Origin", origin, "X-Forwarded-Host", xfh, "X-Forwarded-For", "203.0.113.9", "Ahto-Write", "t")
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

// Every rpc with a GET binding, on any of its routes, is a read: a cookie-authenticated GET is exempt
// from the origin rule unless its rpc is declared a write, where the gateway holds the GET to the rule
// too (rest). So an rpc with a write need (tasks.write, source.write; runs.dispatch and network.admin
// also cover reads, so they say nothing) must not pass as read-only, or the rule would skip it. The
// services are the ones every backend registers.
func TestGetBindingsAreReads(t *testing.T) {
	seen := 0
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
				if n := Needs(rpc); (n == optionsv1.Need_NEED_TASKS_WRITE || n == optionsv1.Need_NEED_SOURCE_WRITE) && keyrule.ReadOnly(rpc) {
					t.Errorf("%s has a GET binding, needs %s and passes as read-only, so the origin rule would skip it", name, NeedName(n))
				}
			}
		}
		return true
	})
	if seen < 20 {
		t.Fatalf("walked %d GET rpcs; the registry is not loaded", seen)
	}
}

// getWriteBackend is a service with one GET route its proto declares a write (read_only false), like
// the phone link's WatchLink.
func getWriteBackend(t *testing.T) Local {
	t.Helper()
	opts := &descriptorpb.MethodOptions{}
	proto.SetExtension(opts, annotations.E_Http, &annotations.HttpRule{Pattern: &annotations.HttpRule_Get{Get: "/v1/getwrite/take"}})
	proto.SetExtension(opts, basev1.E_Tool, &basev1.ToolHints{ReadOnly: proto.Bool(false)})
	file, err := protodesc.NewFile(&descriptorpb.FileDescriptorProto{
		Name: proto.String("test/getwrite/v1/gw.proto"), Package: proto.String("test.getwrite.v1"), Syntax: proto.String("proto3"),
		Dependency:  []string{"google/api/annotations.proto", "ahto/base/v1/base.proto"},
		MessageType: []*descriptorpb.DescriptorProto{{Name: proto.String("TakeRequest")}, {Name: proto.String("TakeResponse")}},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("TakeService"), Method: []*descriptorpb.MethodDescriptorProto{{
			Name: proto.String("Take"), InputType: proto.String(".test.getwrite.v1.TakeRequest"), OutputType: proto.String(".test.getwrite.v1.TakeResponse"), Options: opts,
		}}}},
	}, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	files := new(protoregistry.Files)
	if err := files.RegisterFile(file); err != nil {
		t.Fatal(err)
	}
	out := file.Messages().ByName("TakeResponse")
	return Local{Name: "getwrite", Files: files, Impl: struct{}{}, Desc: &grpc.ServiceDesc{
		ServiceName: "test.getwrite.v1.TakeService", HandlerType: (*any)(nil), Metadata: "test/getwrite/v1/gw.proto",
		Methods: []grpc.MethodDesc{{MethodName: "Take", Handler: func(_ any, _ context.Context, _ func(any) error, _ grpc.UnaryServerInterceptor) (any, error) {
			return dynamicpb.NewMessage(out), nil
		}}},
	}}
}

// A GET to an rpc declared a write is held to the origin rule like a write: the cookie from a foreign
// origin is refused, the gateway's own origin and a session in the header pass. A read stays exempt.
func TestSessionGetToDeclaredWrite(t *testing.T) {
	_, url := serveWith(t, Settings{AllowRemote: true, WriteToken: "t"}, Options{Local: []Local{getWriteBackend(t)}, Identity: Identity{Authorize: allowAll}})
	secret := strings.Repeat("ab", 32)
	cookie := append(asPage(url, secret), "Ahto-Write", "t")
	with := func(h ...string) []string { return append(append([]string{}, cookie...), h...) }
	const path = "/v1/getwrite/take"
	if code, out := do(t, "GET", url+path, "", with("Origin", "https://example.com")...); code != 403 || !strings.Contains(out, ReasonForeignOrigin) {
		t.Errorf("cookie, foreign origin: %d %s; want 403 %s", code, out, ReasonForeignOrigin)
	}
	if code, out := do(t, "GET", url+path, "", with("Origin", url)...); code != 200 {
		t.Errorf("cookie, own origin: %d %s; want 200", code, out)
	}
	if code, out := do(t, "GET", url+path, "", SessionHeader, secret, "Ahto-Write", "t", "Origin", "https://example.com"); code != 200 {
		t.Errorf("header session, foreign origin: %d %s; want 200", code, out)
	}
}
