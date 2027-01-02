package protocol

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// TestRemoteWriteRule is the truth table of the write rule for a gateway that accepts remote
// callers (atlas/adr/0071): with sign-in off a write needs the configured write token,
// whatever the listen address and whoever the caller is. A loopback caller, a loopback bind
// and a trusted proxy open nothing. Sign-in, a read and a self-call are unchanged, and so
// is a gateway without allow_remote.
func TestRemoteWriteRule(t *testing.T) {
	ctx := t.Context()
	auth := func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }
	const token = "s3cret-write-token"
	remote := Settings{AllowRemote: true, Listen: "0.0.0.0:8080", WriteToken: token}
	loBind := Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: token, TrustedProxies: AddressList{"127.0.0.1"}}
	cases := []struct {
		name   string
		set    Settings
		opts   Options
		caller *Caller
		rpc    string
		reason string // "" passes
	}{
		{"loopback bind: a forwarded write without the token is refused", loBind, Options{}, &Caller{}, "echo_say", ReasonRemoteWrite},
		{"loopback bind: a loopback caller without the token is refused", loBind, Options{}, &Caller{Loopback: true}, "echo_say", ReasonRemoteWrite},
		{"loopback bind: the write token passes", loBind, Options{}, &Caller{WriteToken: token}, "echo_say", ""},
		{"remote bind: a write without the token is refused", remote, Options{}, &Caller{}, "echo_say", ReasonRemoteWrite},
		{"remote bind: a loopback caller without the token is refused", remote, Options{}, &Caller{Loopback: true}, "echo_say", ReasonRemoteWrite},
		{"remote bind: a wrong token is refused", remote, Options{}, &Caller{WriteToken: "guess"}, "echo_say", ReasonWriteTokenInvalid},
		{"remote bind: the write token passes", remote, Options{}, &Caller{WriteToken: token}, "echo_say", ""},
		{"empty host binds every address", Settings{AllowRemote: true, Listen: ":8080", WriteToken: token}, Options{}, &Caller{}, "echo_say", ReasonRemoteWrite},
		{"self-call passes", remote, Options{}, nil, "echo_say", ""},
		{"read passes", remote, Options{}, &Caller{}, "find_find", ""},
		{"signed-in gateway passes without a token", Settings{AllowRemote: true, Listen: "127.0.0.1:8080"}, Options{Identity: Identity{Authorize: auth}}, &Caller{}, "echo_say", ""},
		{"loopback gateway: the token is missing", Settings{WriteToken: token}, Options{}, &Caller{Loopback: true}, "echo_say", ReasonWriteToken},
		{"loopback gateway: the token is sent", Settings{WriteToken: token}, Options{}, &Caller{Loopback: true, WriteToken: token}, "echo_say", ""},
		{"loopback gateway without a token is unchanged", Settings{}, Options{}, &Caller{Loopback: true}, "echo_say", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.opts.Logger, tc.opts.Local = zerolog.Nop(), []Local{echo(t, "echo"), find(t)}
			g, err := New(ctx, tc.set, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			defer g.Close()
			rpc, ok := g.Lookup(tc.rpc)
			if !ok {
				t.Fatal(tc.rpc, "not found")
			}
			in := ctx
			if tc.caller != nil {
				in = WithCaller(ctx, tc.caller)
			}
			s, err := g.Invoke(in, "rest", rpc, proto.Message(dynamicpb.NewMessage(rpc.Method.Input())))
			if s != nil {
				s.Close()
			}
			if refused := status.Code(err) == codes.PermissionDenied; refused != (tc.reason != "") {
				t.Fatalf("refused %v, want reason %q (%v)", refused, tc.reason, err)
			}
			if tc.reason != "" && reasonOf(err) != tc.reason {
				t.Errorf("refusal reason %q, want %q", reasonOf(err), tc.reason)
			}
			if tc.reason == ReasonRemoteWrite && (!strings.Contains(err.Error(), "sign-in") || !strings.Contains(err.Error(), "protocol.write_token")) {
				t.Errorf("the refusal does not name the fix: %v", err)
			}
		})
	}

	// A write rpc that appears after start (a remote backend whose descriptors load later)
	// on a gateway with no write token is refused too: the rule does not lean on New.
	g, err := New(ctx, Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: token}, Options{Logger: zerolog.Nop(), Local: []Local{echo(t, "echo")}})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	g.writeToken = ""
	rpc, _ := g.Lookup("echo_say")
	s, err := g.Invoke(WithCaller(ctx, &Caller{Loopback: true}), "rest", rpc, proto.Message(dynamicpb.NewMessage(rpc.Method.Input())))
	if s != nil {
		s.Close()
	}
	if reasonOf(err) != ReasonRemoteWrite {
		t.Errorf("no token, allow_remote, loopback caller: %v, want %s", err, ReasonRemoteWrite)
	}
}

// Through the router as a proxy on this machine forwards it: a loopback bind with
// allow_remote, a loopback socket peer and the Host rewritten to localhost. A forwarded
// write without the token is refused with remote_write, and passes with it.
func TestRemoteWriteForwarded(t *testing.T) {
	const token = "s3cret-write-token"
	g, err := New(t.Context(), Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: token},
		Options{Logger: zerolog.Nop(), Local: []Local{echo(t, "echo")}})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	for _, tc := range []struct {
		name   string
		header map[string]string
		code   int
	}{
		{"forwarded, no token", map[string]string{"X-Forwarded-For": "198.51.100.5"}, http.StatusForbidden},
		{"no forwarding header, no token", nil, http.StatusForbidden},
		{"forwarded, with the token", map[string]string{"X-Forwarded-For": "198.51.100.5", WriteHeader: token}, http.StatusOK},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://localhost:8080/v1/echo/say", strings.NewReader(`{"text":"x"}`))
		req.RemoteAddr = "127.0.0.1:5000"
		req.Header.Set("Content-Type", "application/json")
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		g.Router().ServeHTTP(rec, req)
		if rec.Code != tc.code {
			t.Errorf("%s: %d, want %d: %s", tc.name, rec.Code, tc.code, rec.Body)
		}
		if tc.code == http.StatusForbidden && !strings.Contains(rec.Body.String(), ReasonRemoteWrite) {
			t.Errorf("%s: the refusal is not remote_write: %s", tc.name, rec.Body)
		}
	}
}

// Which requests the guard takes for a caller on this machine. A header can take locality
// away, never give it: a Host rewritten to localhost from another machine is not local.
// With allow_remote a forwarding header or a socket peer in trusted_proxies makes a loopback
// peer remote, and a loopback peer without the write token is not local either (a proxy that
// adds no header looks the same); without allow_remote nothing changes.
func TestGuardLoopback(t *testing.T) {
	const tok = "s3cret-write-token"
	gw := func(s Settings) *Gateway {
		g, err := New(t.Context(), s, Options{Logger: zerolog.Nop()})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(g.Close)
		return g
	}
	remote := gw(Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: tok})
	untokened := gw(Settings{AllowRemote: true, Listen: "127.0.0.1:8080"})
	proxied := gw(Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: tok, TrustedProxies: AddressList{"127.0.0.1"}})
	local := gw(Settings{})
	with := func(h ...string) map[string]string {
		m := map[string]string{WriteHeader: tok}
		for i := 0; i+1 < len(h); i += 2 {
			m[h[i]] = h[i+1]
		}
		return m
	}
	for _, tc := range []struct {
		name         string
		g            *Gateway
		peer         string
		host         string
		header       map[string]string
		want, socket bool // Caller.Loopback, Caller.SocketLocal
	}{
		{"loopback peer and host with the token", remote, "127.0.0.1:5000", "localhost:8080", with(), true, true},
		{"loopback peer and host without the token", remote, "127.0.0.1:5000", "localhost:8080", nil, false, true},
		{"loopback peer, a wrong token", remote, "127.0.0.1:5000", "localhost:8080", map[string]string{WriteHeader: "guess"}, false, true},
		{"loopback peer on a gateway with no token", untokened, "127.0.0.1:5000", "localhost:8080", nil, false, true},
		{"Host rewritten to localhost from another machine", remote, "198.51.100.5:5000", "localhost:8080", with(), false, false},
		{"loopback peer, public Host", remote, "127.0.0.1:5000", "demo.example", with(), false, false},
		{"X-Forwarded-For from a loopback peer", remote, "127.0.0.1:5000", "localhost:8080", with("X-Forwarded-For", "127.0.0.1"), false, false},
		{"Forwarded from a loopback peer", remote, "127.0.0.1:5000", "localhost:8080", with("Forwarded", "for=127.0.0.1"), false, false},
		{"X-Real-IP from a loopback peer", remote, "127.0.0.1:5000", "127.0.0.1:8080", with("X-Real-IP", "127.0.0.1"), false, false},
		{"X-Forwarded-Proto from a loopback peer", remote, "127.0.0.1:5000", "127.0.0.1:8080", with("X-Forwarded-Proto", "https"), false, false},
		{"loopback peer named in trusted_proxies", proxied, "127.0.0.1:5000", "localhost:8080", with(), false, false},
		{"another loopback peer, not named", proxied, "[::1]:5000", "localhost:8080", with(), true, true},
		{"no allow_remote, loopback peer", local, "127.0.0.1:5000", "localhost:8080", nil, true, true},
	} {
		var got, socket, reached bool
		h := tc.g.guard(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			c := CallerOf(r.Context())
			reached, got, socket = true, c.Loopback, c.SocketLocal
		}))
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+tc.host+"/healthz", nil)
		req.RemoteAddr = tc.peer
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		if !reached || got != tc.want || socket != tc.socket {
			t.Errorf("%s: reached %v, loopback %v socket %v, want %v %v", tc.name, reached, got, socket, tc.want, tc.socket)
		}
	}
}

// Without allow_remote a request that came through a proxy (any forwarding header) is not
// local, so it is refused with a message that names allow_remote, and the page it asked for
// does not carry the write token. Without the header the page carries it as before.
func TestForwardedWithoutAllowRemote(t *testing.T) {
	const tok = "s3cret-write-token"
	app := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><head></head><body></body>")}}
	g, err := New(t.Context(), Settings{WriteToken: tok}, Options{Logger: zerolog.Nop(), UI: app})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	for _, h := range []string{"", "X-Forwarded-For", "Forwarded", "X-Forwarded-Host", "X-Forwarded-Prefix", "X-Real-IP", "CF-Connecting-IP"} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:8080/", nil)
		req.RemoteAddr = "127.0.0.1:5000"
		req.Header.Set("Accept", "text/html")
		if h != "" {
			req.Header.Set(h, "x")
		}
		rec := httptest.NewRecorder()
		g.Router().ServeHTTP(rec, req)
		body := rec.Body.String()
		switch {
		case h == "" && (rec.Code != http.StatusOK || !strings.Contains(body, "ahtoWriteToken")):
			t.Errorf("no forwarding header: %d, want the page with the token: %.200s", rec.Code, body)
		case h != "" && (rec.Code != http.StatusForbidden || strings.Contains(body, "ahtoWriteToken") || !strings.Contains(body, "protocol.allow_remote")):
			t.Errorf("%s: %d %.200s, want a refusal naming allow_remote and no token", h, rec.Code, body)
		}
	}
}

// The three decisions that read "on this machine" get it from the gateway: identity's
// Authorize reads Caller.Loopback (the lease check), and the settings and agent services
// read the ahto-loopback metadata Caller.outgoing writes from it. With allow_remote and
// sign-in on, a same-host proxy's request without the write token reaches Authorize as not
// local, and no ahto-loopback goes to the backend; with the token both say local.
func TestLoopbackDecisionsNeedTheToken(t *testing.T) {
	const tok = "s3cret-write-token"
	var seen []bool
	auth := func(c *Caller, _ *transcode.Rpc, _ proto.Message) (string, error) {
		seen = append(seen, c.Loopback)
		return "", nil
	}
	g, err := New(t.Context(), Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: tok}, Options{Logger: zerolog.Nop(), Identity: Identity{Authorize: auth}})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	for _, tc := range []struct {
		name   string
		header map[string]string
		want   bool
	}{
		{"same-host proxy, no forwarding header, no token", nil, false},
		{"same-host caller with the token", map[string]string{WriteHeader: tok}, true},
	} {
		seen = nil
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost:8080/v1/base/ping?message=x", nil)
		req.RemoteAddr = "127.0.0.1:5000"
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		g.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || len(seen) != 1 || seen[0] != tc.want {
			t.Errorf("%s: %d, Authorize saw loopback %v, want %v", tc.name, rec.Code, seen, tc.want)
		}
		md, _ := metadata.FromOutgoingContext((&Caller{Loopback: len(seen) == 1 && seen[0]}).outgoing(t.Context(), "", SurfaceREST, "", false))
		if got := len(md.Get(MDLoopback)) == 1; got != tc.want {
			t.Errorf("%s: ahto-loopback sent %v, want %v", tc.name, got, tc.want)
		}
	}
}

// New refuses to start a gateway whose writes would be open: allow_remote, sign-in off, no
// write token and a write rpc listed. The message names the fix and the open rpcs. Denying
// every write (as the read-only demo does), a write token or sign-in lets it start.
func TestOpenWritesRefuseStart(t *testing.T) {
	auth := func(*Caller, *transcode.Rpc, proto.Message) (string, error) { return "", nil }
	locals := func() []Local { return []Local{echo(t, "echo"), find(t)} }
	for _, listen := range []string{"127.0.0.1:8080", "0.0.0.0:8080"} {
		_, err := New(t.Context(), Settings{AllowRemote: true, Listen: listen}, Options{Logger: zerolog.Nop(), Local: locals()})
		if err == nil {
			t.Fatalf("%s: an open gateway started", listen)
		}
		for _, want := range []string{"refusing to start", "protocol.write_token", "sign-in", "protocol.rpcs.deny", "echo.Say"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the refusal does not say %q: %v", listen, want, err)
			}
		}
		if strings.Contains(err.Error(), "find.Find") {
			t.Errorf("%s: a read is named as an open write: %v", listen, err)
		}
	}
	for name, tc := range map[string]struct {
		set  Settings
		opts Options
	}{
		"every write denied (the read-only demo)": {Settings{AllowRemote: true, Listen: "127.0.0.1:8080", Rpcs: Policy{Deny: []string{"echo.Say"}}}, Options{}},
		"a write token":   {Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: "t"}, Options{}},
		"sign-in on":      {Settings{AllowRemote: true, Listen: "0.0.0.0:8080"}, Options{Identity: Identity{Authorize: auth}}},
		"no allow_remote": {Settings{}, Options{}},
	} {
		tc.opts.Logger, tc.opts.Local = zerolog.Nop(), locals()
		g, err := New(t.Context(), tc.set, tc.opts)
		if err != nil {
			t.Errorf("%s: refused to start: %v", name, err)
			continue
		}
		g.Close()
	}
}

// trusted_proxies matches the socket peer only, by address or range, IPv4-mapped included;
// it is off when empty, and a bad entry fails validation.
func TestTrustedPeer(t *testing.T) {
	on := &Gateway{}
	on.trusted, _ = ParseTrustedProxies(AddressList{"192.0.2.0/24", " 2001:db8::1 ", "172.17.0.1"})
	off := &Gateway{}
	for peer, want := range map[string]bool{
		"192.0.2.9:1": true, "[2001:db8::1]:1": true, "172.17.0.1:80": true, "[::ffff:172.17.0.1]:80": true, "172.17.0.2:80": false,
		"192.0.3.1:1": false, "localhost:1": false, "": false, "not an address": false,
	} {
		if got := on.trustedPeer(peer); got != want {
			t.Errorf("trustedPeer(%q) = %v, want %v", peer, got, want)
		}
		if off.trustedPeer(peer) {
			t.Errorf("an empty trusted_proxies trusted %q", peer)
		}
	}
	for _, bad := range []AddressList{{"proxy.example"}, {"10.0.0.0/33"}, {"1.2.3"}, {"0.0.0.0/0"}, {"::/0"}, {"192.0.2.1", "0.0.0.0/0"}} {
		s := Settings{AllowRemote: true, Listen: "0.0.0.0:8080", TrustedProxies: bad}
		s.SetDefaults()
		if err := s.Validate(); err == nil {
			t.Errorf("trusted_proxies %v passed validation", bad)
		}
	}
	for _, e := range []string{"0.0.0.0/0", "::/0", "0.0.0.0/0 "} {
		if _, err := ParseTrustedProxies(AddressList{e}); err == nil || !strings.Contains(err.Error(), "matches every address") {
			t.Errorf("%q: error %v", e, err)
		}
	}
}

// Which callers the guard marks as the node's console (Caller.Console), the one the founder
// sign-in needs: this machine's socket plus the gateway's write token, with allow_remote on or
// off. A loopback peer without the token is not the console either way.
func TestGuardConsole(t *testing.T) {
	const tok = "s3cret-write-token"
	for _, tc := range []struct {
		name   string
		s      Settings
		o      Options // Authorize set: sign-in on
		header map[string]string
		want   bool
	}{
		{"allow_remote, no token sent", Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: tok}, Options{}, nil, false},
		{"no allow_remote, no token sent", Settings{WriteToken: tok}, Options{}, nil, false},
		{"allow_remote, wrong token", Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: tok}, Options{}, map[string]string{WriteHeader: "guess"}, false},
		{"no allow_remote, no token configured", Settings{}, Options{}, nil, false},
		{"allow_remote, token sent", Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: tok}, Options{}, map[string]string{WriteHeader: tok}, true},
		{"no allow_remote, token sent", Settings{WriteToken: tok}, Options{}, map[string]string{WriteHeader: tok}, true},
		// sign-in on, no allow_remote: no write token is required; the kept console token proves the console
		{"sign-in on, console token sent", Settings{}, Options{ConsoleToken: tok, Identity: Identity{Authorize: allowAll}}, map[string]string{WriteHeader: tok}, true},
		{"sign-in on, no token sent", Settings{}, Options{ConsoleToken: tok, Identity: Identity{Authorize: allowAll}}, nil, false},
		{"sign-in on, no console token kept", Settings{}, Options{Identity: Identity{Authorize: allowAll}}, map[string]string{WriteHeader: tok}, false},
		{"sign-in on with allow_remote, no token", Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: tok}, Options{Identity: Identity{Authorize: allowAll}}, nil, false},
		{"sign-in on with allow_remote, token sent", Settings{AllowRemote: true, Listen: "127.0.0.1:8080", WriteToken: tok}, Options{Identity: Identity{Authorize: allowAll}}, map[string]string{WriteHeader: tok}, true},
	} {
		tc.o.Logger = zerolog.Nop()
		g, err := New(t.Context(), tc.s, tc.o)
		if err != nil {
			t.Fatal(err)
		}
		var got, reached bool
		h := g.guard(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			reached, got = true, CallerOf(r.Context()).Console()
		}))
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://localhost:8080/healthz", nil)
		req.RemoteAddr = "127.0.0.1:5000"
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		g.Close()
		if !reached || got != tc.want {
			t.Errorf("%s: reached %v, console %v, want %v", tc.name, reached, got, tc.want)
		}
	}
}

// The console token never gates a write: with sign-in on and no allow_remote, or with no write
// token at all, a write passes with or without the Ahto-Write header, as before it existed.
func TestConsoleTokenGatesNoWrite(t *testing.T) {
	for _, o := range []Options{{ConsoleToken: "kept", Identity: Identity{Authorize: allowAll}}, {ConsoleToken: "kept"}} {
		o.Logger = zerolog.Nop()
		g, err := New(t.Context(), Settings{}, o)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []*Caller{{}, {WriteToken: "kept"}, {WriteToken: "other"}} {
			if err := g.allowWrite(t.Context(), g.identity(), "rest", c); err != nil {
				t.Errorf("authorize %v, token %q: %v", o.Identity.Authorize != nil, c.WriteToken, err)
			}
		}
		g.Close()
	}
}
