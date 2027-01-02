package protocol

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// TestAuthorizeCaller proves the guard hands Identity.Authorize the caller it saw (the
// session from the header, else the cookie, hashed; loopback) and that a refusal never
// reaches the backend.
func TestAuthorizeCaller(t *testing.T) {
	var (
		mu   sync.Mutex
		seen []Caller
	)
	_, url := serveWith(t, Settings{}, Options{Identity: Identity{Authorize: func(c *Caller, rpc *transcode.Rpc, _ proto.Message) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, *c)
		if rpc.Short == "base.GetInfo" {
			return "", status.Error(codes.PermissionDenied, "no")
		}
		return "p1", nil
	}}})
	secret := strings.Repeat("ab", 32)
	hash := sha256.Sum256(must(hex.DecodeString(secret)))

	for _, tc := range []struct {
		name    string
		path    string
		header  []string
		code    int
		session bool
	}{
		{"header", "/v1/base/ping?message=hi", []string{SessionHeader, secret}, 200, true},
		{"cookie alone", "/v1/base/ping?message=hi", asPage(url, secret)[:2], 200, false},
		{"cookie of a program", "/v1/base/ping?message=hi", []string{"Cookie", "theme=dark; " + SessionCookie + "=" + secret}, 200, true},
		{"cookie of a program from a page", "/v1/base/ping?message=hi", []string{"Cookie", SessionCookie + "=" + secret, PageHeader, PageNew}, 200, false},
		{"cookie of a program from a browser", "/v1/base/ping?message=hi", []string{"Cookie", SessionCookie + "=" + secret, "Sec-Fetch-Site", "same-site"}, 200, false},
		{"second part alone", "/v1/base/ping?message=hi", asPage(url, secret)[2:], 200, false},
		{"page that holds no second part", "/v1/base/ping?message=hi", append(asPage(url, secret)[:2], PageHeader, PageNew), 200, false},
		{"header first", "/v1/base/ping?message=hi", append([]string{SessionHeader, secret}, asPage(url, strings.Repeat("00", 32))...), 200, true},
		{"short secret", "/v1/base/ping?message=hi", []string{SessionHeader, "abcd"}, 200, false},
		{"none", "/v1/base/ping?message=hi", nil, 200, false},
		{"refused", "/v1/base/info", []string{SessionHeader, secret}, 403, true},
	} {
		mu.Lock()
		seen = seen[:0]
		mu.Unlock()
		code, body := do(t, "GET", url+tc.path, "", tc.header...)
		mu.Lock()
		if code != tc.code || len(seen) != 1 {
			t.Errorf("%s: %d %s, %d calls; want %d", tc.name, code, body, len(seen), tc.code)
		} else if c := seen[0]; c.HasSession != tc.session || (tc.session && c.Session != hash) || !c.Loopback {
			t.Errorf("%s: caller %+v", tc.name, c)
		}
		mu.Unlock()
	}

	// A page's session is the one both parts name; the first part as a program would send it names another.
	both := sha256.Sum256(must(hex.DecodeString(secret + secondPart)))
	seen = seen[:0]
	do(t, "GET", url+"/v1/base/ping?message=hi", "", asPage(url, secret)...)
	if c := seen[0]; !c.HasSession || c.Session != both || !c.Page {
		t.Errorf("both parts: caller %+v", c)
	}
}

// Identity.Redact is asked once for each call Authorize let through and edits the answer every
// surface sends; a call it returns nil for is answered as the backend sent it.
func TestRedactEditsAnswers(t *testing.T) {
	asked := 0
	_, url := serveWith(t, Settings{}, Options{
		Identity: Identity{Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "p1", nil }, Redact: func(_ *Caller, rpc *transcode.Rpc) func(proto.Message) error {
			asked++
			if rpc.Short != "base.Ping" {
				return nil
			}
			return func(m proto.Message) error {
				r := m.ProtoReflect()
				fd := r.Descriptor().Fields().ByName("message")
				if r.Get(fd).String() == "hidden" {
					return status.Error(codes.NotFound, "no such record")
				}
				r.Set(fd, protoreflect.ValueOfString("redacted"))
				return nil
			}
		}},
	})
	if _, body := do(t, "GET", url+"/v1/base/ping?message=hi", ""); !strings.Contains(body, "redacted") || strings.Contains(body, "hi") {
		t.Errorf("the answer was not edited: %s", body)
	}
	if _, body := do(t, "GET", url+"/v1/base/info", ""); strings.Contains(body, "redacted") {
		t.Errorf("a call Redact declined was edited: %s", body)
	}
	if code, body := do(t, "GET", url+"/v1/base/ping?message=hidden", ""); code != 404 || strings.Contains(body, "hidden") {
		t.Errorf("a refused answer: %d %s", code, body)
	}
	if asked != 3 {
		t.Errorf("Redact asked %d times for 3 calls", asked)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// A message of a stream that Redact refuses is left out; the stream goes on with the next one.
func TestRedactLeavesARefusedMessageOutOfAStream(t *testing.T) {
	g, _ := serveWith(t, Settings{}, Options{
		Identity: Identity{Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "p1", nil }, Redact: func(*Caller, *transcode.Rpc) func(proto.Message) error {
			return func(m proto.Message) error {
				r := m.ProtoReflect()
				if r.Get(r.Descriptor().Fields().ByName("sequence")).Int() == 2 {
					return status.Error(codes.NotFound, "no such record")
				}
				return nil
			}
		}},
	})
	rpc := &transcode.Rpc{Backend: BaseBackend, Method: basev1.File_ahto_base_v1_base_proto.Services().ByName("BaseService").Methods().ByName("Watch"), Bindings: []transcode.Binding{{Verb: http.MethodGet}}}
	s, err := g.Invoke(WithCaller(t.Context(), &Caller{Loopback: true}), SurfaceREST, rpc, &basev1.WatchRequest{Count: 3, IntervalMs: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var got []int64
	for {
		m, err := s.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		r := m.ProtoReflect()
		got = append(got, r.Get(r.Descriptor().Fields().ByName("sequence")).Int())
	}
	if !slices.Equal(got, []int64{1, 3}) {
		t.Errorf("the stream sent %v, want 1 and 3", got)
	}
}

// A remote caller's loopback Origin is dropped: it does not speak for this machine's pages,
// so a passkey ceremony cannot be bound to them. A loopback caller and a real origin keep it.
func TestCallerOrigin(t *testing.T) {
	for _, tc := range []struct {
		origin   string
		loopback bool
		want     string
		host     string // the Host the request was sent to; "localhost:3000" when empty
	}{
		{"http://localhost:3000", false, "", ""},
		{"http://127.0.0.1:5173", false, "", ""},
		{"http://localhost:3000", true, "http://localhost:3000", ""},
		{"http://127.0.0.1:5173", true, "", "127.0.0.1:8080"}, // a page on another port is not the gateway's own
		{"http://127.0.0.1:8080", true, "http://127.0.0.1:8080", "127.0.0.1:8080"},
		{"https://app.example", false, "https://app.example", ""},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.Host = cmp.Or(tc.host, "localhost:3000")
		r.Header.Set("Origin", tc.origin)
		if got := callerOf(httptest.NewRecorder(), r, tc.loopback).Origin; got != tc.want {
			t.Errorf("%s, loopback %v: origin %q; want %q", tc.origin, tc.loopback, got, tc.want)
		}
	}
}

// A backend learns a caller is on this machine from MDLoopback, which the gateway writes
// for a loopback caller only.
func TestCallerLoopbackMetadata(t *testing.T) {
	for _, loop := range []bool{true, false} {
		ctx := (&Caller{Loopback: loop}).outgoing(context.Background(), "p1", SurfaceMCP, "", false)
		md, _ := metadata.FromOutgoingContext(ctx)
		if got := md.Get(MDLoopback); (len(got) == 1 && got[0] == "1") != loop || len(got) > 1 {
			t.Errorf("loopback %t: %q", loop, got)
		}
		if got := md.Get(MDSurface); len(got) != 1 || got[0] != SurfaceMCP {
			t.Errorf("surface: %q", got)
		}
	}
}

// The gateway's caller keys are authoritative: a value already in the outgoing metadata
// (here forged ones for every key, plus an unrelated one) is replaced by the gateway's, or
// dropped for a key the gateway sets nothing for, and the backend reads only the gateway's.
func TestOutgoingCallerKeysReplaceAnyValue(t *testing.T) {
	forged := metadata.Pairs(MDPerson, "forged", MDOrigin, "forged", MDClient, "forged", MDSurface, "forged",
		MDAddr, "forged", MDSession, "forged", MDLoopback, "1", "x-trace-id", "t1")
	base := metadata.NewOutgoingContext(context.Background(), forged)
	c := &Caller{Origin: "https://o", Client: "ua"}
	in := func(ctx context.Context) context.Context {
		md, _ := metadata.FromOutgoingContext(c.outgoing(ctx, "p1", SurfaceREST, "", false))
		return metadata.NewIncomingContext(context.Background(), md)
	}
	got := in(base)
	for key, want := range map[string]string{MDPerson: "p1", MDOrigin: "https://o", MDClient: "ua", MDSurface: SurfaceREST,
		MDAddr: "", MDSession: "", MDLoopback: ""} {
		if v := FromGateway(got, key); v != want {
			t.Errorf("%s: backend read %q; want %q", key, v, want)
		}
		if n := len(metadata.ValueFromIncomingContext(got, key)); n > 1 {
			t.Errorf("%s: %d values", key, n)
		}
	}
	if v := FromGateway(got, "x-trace-id"); v != "t1" {
		t.Errorf("unrelated key: %q; want t1", v)
	}
	c = &Caller{Addr: "203.0.113.7", HasSession: true, Loopback: true}
	got = in(base)
	if v := FromGateway(got, MDAddr); v != "203.0.113.7" {
		t.Errorf("addr %q", v)
	}
	if v := FromGateway(got, MDLoopback); v != "1" {
		t.Errorf("loopback %q", v)
	}
	if v := FromGateway(got, MDSession); v == "forged" || len(v) != 64 {
		t.Errorf("session %q", v)
	}
}

func BenchmarkCallerOutgoing(b *testing.B) {
	c := &Caller{Origin: "https://o", Client: "ua", Addr: "203.0.113.7", HasSession: true, Loopback: true}
	b.Run("empty", func(b *testing.B) {
		ctx := context.Background()
		b.ReportAllocs()
		for b.Loop() {
			_ = c.outgoing(ctx, "p1", SurfaceREST, "", false)
		}
	})
	b.Run("withTrace", func(b *testing.B) {
		ctx := metadata.AppendToOutgoingContext(context.Background(), "x-trace-id", "t1")
		b.ReportAllocs()
		for b.Loop() {
			_ = c.outgoing(ctx, "p1", SurfaceREST, "", false)
		}
	})
}

// A request that carries the gateway's own metadata names as headers (a client of another
// machine can send any header) does not make its caller a loopback one: the backend's metadata
// is built from the Caller the gateway derived from the socket, and the client's headers are
// not copied into it.
func TestForgedLoopbackHeaderIgnored(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/v1/x", nil)
	r.Header.Set(MDLoopback, "1")
	r.Header.Set(MDPerson, "p1")
	r.Header.Set(MDAddr, "198.51.100.77")
	c := callerOf(httptest.NewRecorder(), r, false)
	md, _ := metadata.FromOutgoingContext(c.outgoing(r.Context(), "", SurfaceREST, "", false))
	if got := md.Get(MDLoopback); len(got) != 0 {
		t.Errorf("forged loopback header reached the backend: %q", got)
	}
	if got := md.Get(MDPerson); len(got) != 1 || got[0] != "" {
		t.Errorf("forged person header reached the backend: %q", got)
	}
	// The address the limiter keys is the gateway's own, never a client's header named ahto-addr.
	for _, v := range md.Get(MDAddr) {
		if v == "198.51.100.77" {
			t.Errorf("forged ahto-addr header reached the backend: %q", md.Get(MDAddr))
		}
	}
}

// TestSessionWriteOwnOrigin: a state-changing request authenticated by the session cookie must name the
// gateway's own origin (or Sec-Fetch-Site same-origin or none when it sends no Origin). A session in the
// header, a read, and a request with no browser headers are not held to it.
func TestSessionWriteOwnOrigin(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{Identity: Identity{Authorize: func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "p1", nil }}})
	secret := strings.Repeat("ab", 32)
	cookie := asPage(url, secret)
	host := strings.TrimPrefix(url, "http://")
	with := func(h ...string) []string { return append(append([]string{}, cookie...), h...) }
	const body = `{"count":1,"interval_ms":1}`
	for _, tc := range []struct {
		name, method, path string
		header             []string
		code               int
	}{
		{"other port, text/plain", "POST", "/v1/base/watch", with("Origin", "http://127.0.0.1:1", "Content-Type", "text/plain"), 403},
		{"other loopback name", "POST", "/v1/base/watch", with("Origin", "http://localhost:"+strings.Split(host, ":")[1]), 403},
		{"null origin", "POST", "/v1/base/watch", with("Origin", "null"), 403},
		{"other site", "POST", "/v1/base/watch", with("Origin", "https://example.com"), 403},
		{"MCP post, other port", "POST", "/mcp", with("Origin", "http://127.0.0.1:1", "Content-Type", "text/plain"), 403},
		{"same site fetch metadata", "POST", "/v1/base/watch", with("Sec-Fetch-Site", "same-site"), 403},
		{"cross site fetch metadata", "POST", "/v1/base/watch", with("Sec-Fetch-Site", "cross-site"), 403},
		{"own origin", "POST", "/v1/base/watch", with("Origin", url), 200},
		{"forwarded host", "POST", "/v1/base/watch", with("Origin", "https://demo.example", "X-Forwarded-Host", "demo.example"), 403}, // a forwarded request is refused earlier without allow_remote
		{"same-origin metadata", "POST", "/v1/base/watch", with("Sec-Fetch-Site", "same-origin"), 200},
		{"none metadata", "POST", "/v1/base/watch", with("Sec-Fetch-Site", "none"), 200},
		{"no browser headers", "POST", "/v1/base/watch", cookie, 200},
		{"session header, other port", "POST", "/v1/base/watch", []string{SessionHeader, secret, "Origin", "http://127.0.0.1:1"}, 200},
		{"no session, other port", "POST", "/v1/base/watch", []string{"Origin", "http://127.0.0.1:1"}, 200},
		{"read, other port", "GET", "/v1/base/ping?message=hi", with("Origin", "http://127.0.0.1:1"), 200},
	} {
		b := ""
		if tc.method == "POST" && tc.path != "/mcp" {
			b = body
		}
		if tc.path == "/mcp" {
			b = `{"jsonrpc":"2.0","id":1,"method":"ping"}`
		}
		code, out := do(t, tc.method, url+tc.path, b, tc.header...)
		if code != tc.code {
			t.Errorf("%s: %d %s, want %d", tc.name, code, out, tc.code)
		}
		if tc.code == 403 && !slices.Contains([]string{"forwarded host", "null origin", "other site"}, tc.name) && !strings.Contains(out, ReasonForeignOrigin) {
			t.Errorf("%s: body %s lacks the reason %s", tc.name, out, ReasonForeignOrigin)
		}
	}
}

// TestSessionWriteForwardedHost: behind a proxy (allow_remote) the Origin is the public one, and the
// Host the proxy forwards is either that or the backend's.
func TestSessionWriteForwardedHost(t *testing.T) {
	c := &Caller{HasSession: true}
	mk := func(origin, host, xfh string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/v1/x", nil)
		r.Host = host
		r.Header.Set("Origin", origin)
		if xfh != "" {
			r.Header.Set("X-Forwarded-Host", xfh)
		}
		return r
	}
	for _, tc := range []struct {
		name string
		r    *http.Request
		want bool
	}{
		{"public host kept", mk("https://demo.example", "demo.example", ""), false},
		{"forwarded host", mk("https://demo.example", "127.0.0.1:8080", "demo.example"), false},
		{"other site", mk("https://evil.example", "demo.example", "demo.example"), true},
	} {
		if got := sessionWriteRefused(tc.r, c); got != tc.want {
			t.Errorf("%s: refused = %v, want %v", tc.name, got, tc.want)
		}
	}
}
