package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/testwait"
)

// What a gateway without sign-in handed to its services follows sign-in as soon as it is on, without
// being made again: who the caller is, who may change settings or write a task, and what GetInfo names.
func TestServicesFollowSignIn(t *testing.T) {
	serveIdentity(t, false, true, func(ctx context.Context, m *member, _ http.Handler) {
		who := signInOf(nil)
		has := features(Settings{}, who, nil)
		change := writeCaller(who.on, who.standing, true, false)
		sender := senderCheck(who)
		// This machine's own caller, without a session: enough while sign-in is off, and nobody after it.
		here := metadata.NewIncomingContext(ctx, metadata.Pairs(protocol.MDLoopback, "1"))

		if person, admin, err := who.standing(here); person != "" || !admin || err != nil {
			t.Errorf("off: standing %q, %v, %v; want every caller to be the owner's own machine", person, admin, err)
		}
		if _, err := change(here); err != nil {
			t.Errorf("off: a change of settings with the write token: %v", err)
		}
		if who.admin(here) || !who.mayWriteTask(here, "") || !who.mayReadBlob(here, "00") || who.snapshot() != nil || slices.Contains(has(), "identity") {
			t.Error("off: a caller is an admin, may not write a task or read a blob, or sign-in shows")
		}

		who.m.Store(m)
		if _, admin, err := who.standing(here); admin || err == nil {
			t.Errorf("on: standing %v, %v; want a refusal without a session", admin, err)
		}
		if _, err := change(here); status.Code(err) != codes.PermissionDenied {
			t.Errorf("on: a change of settings without a session: %v", err)
		}
		if who.admin(here) || who.mayWriteTask(here, "") || who.snapshot() == nil || !slices.Contains(has(), "identity") {
			t.Error("on: a caller without a session still may, or sign-in does not show")
		}
		if sender("not a token") {
			t.Error("on: the intake took a token that is none")
		}
	})
}

// Sign-in goes on while the gateway runs (atlas/rfc/0059): a network that ran without it is founded and
// its sign-in started beside the running node. From then on a call without a session is refused, the
// identity service answers, and what was open ends; a start that fails leaves the gateway as it was.
func TestSignInGoesOnWhileTheGatewayRuns(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(fmt.Sprintf("allow_remote=%v", remote), func(t *testing.T) { signInGoesOn(t, remote) })
	}
}

// served is what a gateway shows of itself: its routes, the rpcs it leaves out and its surfaces, and the
// answers to calls without a session.
func served(t *testing.T, g *protocol.Gateway, call func(method, path string) int) string {
	t.Helper()
	doc, err := json.Marshal(g.OpenAPI())
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%q\n", doc, g.Denied())
	for _, m := range g.Surfaces() {
		fmt.Fprintln(&b, m.Name(), m.At)
	}
	for _, tool := range g.Tools() {
		fmt.Fprintln(&b, tool.Name)
	}
	for _, path := range []string{"/v1/base/info", "/v1/base/ping", "/v1/source/repositories", "/v1/settings", "/v1/p2p/networks", "/v1/debug/stats", "/v1/tasks", "/v1/identity/session", "/v1/identity/people", "/signin/", "/healthz"} {
		fmt.Fprintln(&b, path, call("GET", path))
	}
	return b.String()
}

func signInGoesOn(t *testing.T, remote bool) {
	p2pEnv(t)
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir) // the saved settings hold the monitor of this run only
	if _, _, err := p2p.LoadKey(filepath.Join(dir, "p2p", "acme.key"), true); err != nil {
		t.Fatal(err)
	}
	file := func(authority string) string {
		path := filepath.Join(dir, "ahto"+authority+".yaml")
		writeConfig(t, path, fmt.Sprintf(`protocol: {allow_remote: %t}
p2p:
  enabled: true
  dir: %s
  listen: [/ip4/127.0.0.1/tcp/0]
  nat: {port_map: false, autonat: false, hole_punching: false}
  networks:
    - id: acme
      authority: {member: %s}
`, remote, filepath.Join(dir, "p2p"), authority))
		return path
	}
	off, on := file("false"), file("true")
	var switched, restarted string
	var call func(method, path string) int
	var write func(method, path, body string) int // with the write token
	run := func(cfgPath string, do func(ctx context.Context, who *signIn, net *p2p.Server, g *protocol.Gateway) error) {
		t.Helper()
		inGateway(t, cfgPath, filepath.Join(dir, "lake"), func(ctx context.Context, who *signIn, net *p2p.Server, g *protocol.Gateway, c func(method, path string) int) error {
			call = c
			write = func(method, path, body string) int {
				return asker(ctx, t, g.Router())(method, path, body, testWriteToken)
			}
			return do(ctx, who, net, g)
		})
	}
	run(off, func(ctx context.Context, who *signIn, net *p2p.Server, g *protocol.Gateway) error {
		// The lake is empty, so a read that is let in answers with an empty list.
		if code := call("GET", "/v1/source/repositories"); code != http.StatusOK {
			t.Errorf("off: a read without a session: %d", code)
		}
		if _, ok := g.Lookup("identity.GetSession"); ok || who.on() {
			t.Error("off: the identity service is served")
		}
		// The write token is enough for a change until sign-in is on, and never after it.
		const slower = `{"monitor": {"interval_secs": 600}, "update_mask": "intervalSecs"}`
		if code := write("POST", "/v1/monitors", `{"monitor": {"name": "page", "kind": "http", "target": "https://example.com/", "interval_secs": 300, "timeout_ms": 1000, "paused": true}}`); code != http.StatusOK {
			t.Errorf("off: a monitor added with the write token: %d", code)
		}
		if code := write("PATCH", "/v1/monitors/page", slower); code != http.StatusOK {
			t.Errorf("off: a monitor changed with the write token: %d", code)
		}
		with, _ := config.FromContext[Settings](ctx)
		n := with.P2P.Networks[0]
		n.Authority.Member = true

		// Nothing founded: the service has no genesis, never becomes ready, and leaves nothing behind.
		short, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
		err := who.start(short, with.P2P, n, nil)
		cancel()
		if err == nil || who.on() || g.Authorizing() || call("GET", "/v1/source/repositories") != http.StatusOK {
			t.Errorf("a start that failed: %v, sign-in on: %v", err, who.on())
		}

		init := New("test")
		init.Writer, init.ErrWriter = &bytes.Buffer{}, &bytes.Buffer{}
		if err := init.Run(t.Context(), []string{"ahto", "--config", on, "--log-level", "error", "p2p", "ca", "init"}); err != nil {
			return err
		}
		before := nodeOf(net, "acme")
		if err := who.start(ctx, with.P2P, n, nil); err != nil {
			return err
		}
		if nodeOf(net, "acme") != before {
			t.Error("the node was restarted")
		}
		if code := call("GET", "/v1/source/repositories"); code != http.StatusUnauthorized {
			t.Errorf("on: a read without a session: %d", code)
		}
		if code := write("PATCH", "/v1/monitors/page", slower); code != http.StatusUnauthorized {
			t.Errorf("on: a monitor changed with the write token and no session: %d", code)
		}
		if _, ok := g.Lookup("identity.GetSession"); !ok || !g.Authorizing() {
			t.Error("on: the identity service is not served")
		}
		if code := call("POST", "/v1/identity/signin/challenge"); code == http.StatusNotFound || code == http.StatusUnauthorized {
			t.Errorf("on: a challenge, the first step of a sign-in: %d", code)
		}
		if err := who.start(ctx, with.P2P, n, nil); err == nil {
			t.Error("sign-in went on twice")
		}
		switched = served(t, g, call)
		return nil
	})
	run(on, func(_ context.Context, who *signIn, _ *p2p.Server, g *protocol.Gateway) error {
		testwait.Eventually(t, "sign-in is not ready after the restart", func() bool { return who.on() && who.service().NotReady() == "" })
		restarted = served(t, g, call)
		return nil
	})
	if switched != restarted {
		a, b := strings.Split(switched, "\n"), strings.Split(restarted, "\n")
		for i := range min(len(a), len(b)) {
			if a[i] != b[i] {
				t.Fatalf("after the switch and after a restart the gateway differs in line %d:\n%.300s\n%.300s", i, a[i], b[i])
			}
		}
		t.Fatalf("after the switch %d lines, after a restart %d", len(a), len(b))
	}
}

// asker returns a request from this machine to h, with the token as the write token when there is one.
func asker(ctx context.Context, t *testing.T, h http.Handler) func(method, path, body, token string) int {
	return func(method, path, body, token string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, method, "http://127.0.0.1:8080"+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:50000"
		if token != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Ahto-Write", token)
			req.Header.Set("Idempotency-Key", rand.Text())
		}
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusBadRequest {
			t.Errorf("%s %s: %s", method, path, rec.Body)
		}
		return rec.Code
	}
}

// inGateway runs do inside a gateway built as `ahto serve` builds it; call is a request from this
// machine without a session.
func inGateway(t *testing.T, cfgPath, lake string, do func(ctx context.Context, who *signIn, net *p2p.Server, g *protocol.Gateway, call func(method, path string) int) error) {
	t.Helper()
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "serve", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			who, net, stop, err := serveP2P(ctx)
			if err != nil {
				return err
			}
			defer stop()
			g, _, closeAll, err := gateway(ctx, cmd, who, net)
			if err != nil {
				return err
			}
			defer closeAll()
			ask := asker(ctx, t, g.Router())
			return do(ctx, who, net, g, func(method, path string) int { return ask(method, path, "{}", "") })
		},
	}
	if err := cmd.Run(t.Context(), []string{"serve", "--config", cfgPath, "--log-level", "error", "--lake", lake}); err != nil {
		t.Fatal(err)
	}
}

// The admin listener has no sign-in of its own, so from the switch on it answers nobody, also not a
// WebSocket that is open while one slow request keeps its server from closing.
func TestAdminListenerEndsWithTheSwitch(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	writeConfig(t, filepath.Join(dir, "ahto.yaml"), fmt.Sprintf("protocol: {allow_remote: true, admin_listen: %q}\np2p: {dir: %s}\n", addr, filepath.Join(dir, "p2p")))
	ctx, cancel := context.WithCancel(ctxOf(t, filepath.Join(dir, "ahto.yaml")))
	who := signInOf(nil)
	wait := serveAdmin(ctx, &ucli.Command{}, who, p2p.NewServer(nil, nil))
	defer func() { cancel(); wait() }()

	var ws *websocket.Conn
	testwait.Eventually(t, "no admin listener", func() bool {
		ws, _, _ = websocket.Dial(ctx, "ws://"+addr+"/ws", &websocket.DialOptions{Subprotocols: []string{"ahto"}}) //nolint:bodyclose // the library closes it
		return ws != nil
	})
	defer func() { _ = ws.CloseNow() }()
	ask := func() (string, error) {
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if err := ws.Write(c, websocket.MessageText, []byte(`{"type":"call","id":"1","rpc":"p2p.ListNetworks","body":{}}`)); err != nil {
			return "", err
		}
		_, b, err := ws.Read(c)
		if err == nil && strings.Contains(string(b), `"end"`) { // of the call before
			_, b, err = ws.Read(c)
		}
		return string(b), err
	}
	if got, err := ask(); err != nil || !strings.Contains(got, `"data"`) {
		t.Fatalf("before the switch: %s, %v", got, err)
	}
	slow, err := new(net.Dialer).DialContext(ctx, "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = slow.Close() }()
	if _, err := fmt.Fprintf(slow, "POST /rpc HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nContent-Length: 5000\r\n\r\n{", addr); err != nil {
		t.Fatal(err)
	}
	for _, end := range who.left {
		end()
	}
	if got, err := ask(); err == nil && strings.Contains(got, `"data"`) {
		t.Errorf("after the switch the admin listener answered %s", got)
	}
}
