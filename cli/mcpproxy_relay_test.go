package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/identity"
)

// safeBuf is an output the test may read while the proxy still writes it.
type safeBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *safeBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func waitFor(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

// onAddr serves h on addr (a port freed by an earlier gateway), the "restart".
func onAddr(t *testing.T, addr string, h http.Handler) *httptest.Server {
	t.Helper()
	var l net.Listener
	var err error
	for range 100 {
		if l, err = (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(h)
	s.Listener = l
	s.Start()
	t.Cleanup(s.Close)
	return s
}

const (
	listReq = `{"jsonrpc":"2.0","id":3,"method":"tools/list"}` + "\n"
	initReq = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n"
)

func toolsAnswer(names ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(b), "tools/list") {
			var ts []string
			for _, n := range names {
				ts = append(ts, `{"name":"`+n+`"}`)
			}
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":3,"result":{"tools":[`+strings.Join(ts, ",")+`]}}`)
			return
		}
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`)
	}
}

// Each answer that says the session is gone (401, 403, 404, the HTTP-200 unauthenticated
// tool result) signs in again exactly once and repeats the call once.
func TestMCPProxyReSignsOncePerTrigger(t *testing.T) {
	for name, refuse := range map[string]func(w http.ResponseWriter){
		"401": func(w http.ResponseWriter) { w.WriteHeader(http.StatusUnauthorized) },
		"403": func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) },
		"404 unknown session": func(w http.ResponseWriter) {
			http.Error(w, "unknown session", http.StatusNotFound)
		},
		"200 unauthenticated": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":2,"result":{"isError":true,"content":[{"type":"text","text":"{\"status\":401,\"code\":\"unauthenticated\"}"}]}}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			var calls, makes atomic.Int32
			var sessions []string
			var mu sync.Mutex
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				mu.Lock()
				sessions = append(sessions, r.Header.Get("Mcp-Session-Id"))
				mu.Unlock()
				if r.Header.Get("Ahto-Session") != "new" {
					refuse(w)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`)
			}))
			defer srv.Close()
			p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) {
				if makes.Add(1) == 1 {
					return map[string]string{"Ahto-Session": "old"}, nil
				}
				return map[string]string{"Ahto-Session": "new"}, nil
			})
			p.session = "S-old" // the kept session is dropped with the re-sign
			var out bytes.Buffer
			if err := p.serve(t.Context(), strings.NewReader(proxyCall), &out); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), `"ok":true`) || calls.Load() != 2 || makes.Load() != 2 {
				t.Errorf("out %q, gateway calls %d, header makes %d; want the answer, 2 and 2", out.String(), calls.Load(), makes.Load())
			}
			if sessions[1] != "" {
				t.Errorf("the repeat carried the old session %q", sessions[1])
			}
		})
	}
}

// A gateway that is down when the call comes is waited for: the call is answered once it is
// back, and the status goes down and up again.
func TestMCPProxyWaitsForARestartedGateway(t *testing.T) {
	srv := httptest.NewServer(toolsAnswer("a"))
	addr := srv.Listener.Addr().String()
	srv.Close()
	p, _ := newMCPProxy("http://"+addr, func(context.Context) (map[string]string, error) { return map[string]string{}, nil })
	p.statusFile = filepath.Join(t.TempDir(), "status.json")
	go func() {
		time.Sleep(100 * time.Millisecond)
		onAddr(t, addr, toolsAnswer("a"))
	}()
	var out bytes.Buffer
	if err := p.serve(t.Context(), strings.NewReader(proxyCall), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"ok":true`) || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("out %q, want the one answer", out.String())
	}
	if p.state != stateUp {
		t.Errorf("state %s after the call", p.state)
	}
}

// A call the gateway cut off mid-way is not repeated (it may have run) and says so; the next
// call, after the restart, goes through.
func TestMCPProxyRestartMidCall(t *testing.T) {
	var cut atomic.Bool
	cut.Store(true)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cut.Load() {
			c, _, _ := w.(http.Hijacker).Hijack()
			_ = c.Close()
			return
		}
		toolsAnswer("a")(w, r)
	})
	srv := httptest.NewServer(h)
	p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) { return map[string]string{}, nil })
	p.wait = 2 * time.Second
	var out bytes.Buffer
	if err := p.serve(t.Context(), strings.NewReader(proxyCall), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "not repeated") || strings.Count(out.String(), "\n") != 1 {
		t.Errorf("out %q, want one error that says the call was not repeated", out.String())
	}
	cut.Store(false)
	out.Reset()
	if err := p.serve(t.Context(), strings.NewReader(proxyCall), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"ok":true`) {
		t.Errorf("after the restart: %q", out.String())
	}
}

// A call that waits the whole time gets one error that names the gateway, since when, and that
// the proxy retries.
func TestMCPProxyCallWaitEndsWithOneError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	addr := srv.Listener.Addr().String()
	srv.Close()
	p, _ := newMCPProxy("http://"+addr, func(context.Context) (map[string]string, error) { return map[string]string{}, nil })
	p.wait = 600 * time.Millisecond
	var out bytes.Buffer
	start := time.Now()
	if err := p.serve(t.Context(), strings.NewReader(proxyCall), &out); err != nil {
		t.Fatal(err)
	}
	if el := time.Since(start); el < p.wait {
		t.Errorf("answered after %v, before the %v wait", el, p.wait)
	}
	var m struct {
		ID    int `json:"id"`
		Error struct{ Message string }
	}
	if json.Unmarshal(out.Bytes(), &m) != nil || m.ID != 2 || strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("out %q", out.String())
	}
	for _, w := range []string{addr, "is down since", "retrying"} {
		if !strings.Contains(m.Error.Message, w) {
			t.Errorf("the error %q lacks %q", m.Error.Message, w)
		}
	}
}

// Started while the gateway is down, the proxy answers initialize and (from the list kept on
// an earlier run) tools/list itself, and sends notifications/tools/list_changed once the
// gateway is back with other tools.
func TestMCPProxyStartsWhileTheGatewayIsDown(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "mcp-proxy", "tools.json")
	srv := httptest.NewServer(toolsAnswer("a", "b"))
	addr := srv.Listener.Addr().String()
	hdr := func(context.Context) (map[string]string, error) { return map[string]string{}, nil }
	first, _ := newMCPProxy(srv.URL, hdr)
	first.cacheFile = cache
	var out bytes.Buffer
	if err := first.serve(t.Context(), strings.NewReader(listReq), &out); err != nil {
		t.Fatal(err)
	}
	srv.Close()

	p, _ := newMCPProxy("http://"+addr, hdr)
	p.cacheFile = cache
	p.wait = 100 * time.Millisecond
	in, w := io.Pipe()
	var got safeBuf
	done := make(chan error, 1)
	go func() { done <- p.serve(t.Context(), in, &got) }()
	_, _ = io.WriteString(w, initReq+`{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"+listReq)
	waitFor(t, "the local answers", func() bool { return strings.Count(got.String(), "\n") == 2 })
	lines := strings.Split(strings.TrimSpace(got.String()), "\n")
	if !strings.Contains(lines[0], `"listChanged":true`) || !strings.Contains(lines[0], `"protocolVersion":"2025-06-18"`) {
		t.Errorf("initialize answered %s", lines[0])
	}
	if !strings.Contains(lines[1], `"id":3`) || !strings.Contains(lines[1], `{"name":"a"},{"name":"b"}`) {
		t.Errorf("tools/list answered %s", lines[1])
	}
	onAddr(t, addr, toolsAnswer("a", "c"))
	waitFor(t, "the list_changed notification", func() bool { return strings.Contains(got.String(), "notifications/tools/list_changed") })
	_ = w.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(cache); !strings.Contains(string(b), `"c"`) {
		t.Errorf("the cache was not updated: %s", b)
	}
}

// The status file is written on each change and removed when the proxy ends; the client label
// reaches the gateway as the User-Agent and the status.
func TestMCPProxyStatusFileLifecycle(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var ua atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua.Store(r.UserAgent())
		toolsAnswer("a")(w, r)
	}))
	defer srv.Close()
	old := proxyHeaders
	proxyHeaders = func(context.Context, Settings, string, *identity.AgentGrants) (map[string]string, error) {
		return map[string]string{}, nil
	}
	t.Cleanup(func() { proxyHeaders = old })
	sf := filepath.Join(t.TempDir(), "run", "status.json")
	in, w := io.Pipe()
	var out safeBuf
	cmd := MCPProxyCommand()
	cmd.Reader, cmd.Writer = in, &out
	done := make(chan error, 1)
	go func() {
		done <- cmd.Run(t.Context(), []string{"mcp-proxy", "--url", srv.URL + "/mcp?tools=core+task", "--client", "pane 7", "--status-file", sf})
	}()
	var st proxyStatus
	waitFor(t, "an up status", func() bool {
		b, _ := os.ReadFile(sf)
		return json.Unmarshal(b, &st) == nil && st.State == stateUp
	})
	if st.PID != os.Getpid() || st.Client != "pane 7" || !strings.HasSuffix(st.URL, "/mcp?tools=core+task") || st.Since.IsZero() {
		t.Errorf("status %+v", st)
	}
	_, _ = io.WriteString(w, proxyCall)
	waitFor(t, "the answer", func() bool { return strings.Contains(out.String(), `"ok":true`) })
	if got, _ := ua.Load().(string); got != "ahto-mcp-proxy/pane 7" {
		t.Errorf("the gateway saw User-Agent %q", got)
	}
	_ = w.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sf); !os.IsNotExist(err) {
		t.Errorf("the status file is still there: %v", err)
	}
}

// A network founded after the proxy started is in the settings of its next sign-in: the proxy signs
// in with that network's key, where the settings of its start know none.
func TestMCPProxyReadsTheSettingsAgain(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var on atomic.Bool // the gateway asks for a sign-in, and the saved settings hold the network
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if on.Load() && r.Header.Get("key") != "founded" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		toolsAnswer("a")(w, r)
	}))
	defer srv.Close()
	old := proxyHeaders
	proxyHeaders = func(_ context.Context, cfg Settings, _ string, _ *identity.AgentGrants) (map[string]string, error) {
		return map[string]string{"key": cfg.P2P.Dir}, nil
	}
	t.Cleanup(func() { proxyHeaders = old })
	ctx := config.WithContext(t.Context(), Reload[Settings](func(context.Context) (cfg Settings, err error) {
		if on.Load() {
			cfg.P2P.Dir = "founded"
		}
		return cfg, nil
	}))
	in, w := io.Pipe()
	var out safeBuf
	cmd := MCPProxyCommand()
	cmd.Reader, cmd.Writer = in, &out
	done := make(chan error, 1)
	go func() { done <- cmd.Run(ctx, []string{"mcp-proxy", "--url", srv.URL + "/mcp"}) }()
	for want := 1; want <= 2; want++ {
		_, _ = io.WriteString(w, proxyCall)
		waitFor(t, "an answer", func() bool { return strings.Count(out.String(), "\n") >= want })
		if got := out.String(); strings.Count(got, `"ok":true`) != want {
			t.Fatalf("call %d: %s", want, got)
		}
		on.Store(true)
	}
	_ = w.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The state moves down and back up with the gateway, and the file says why.
func TestMCPProxyStatusFollowsTheGateway(t *testing.T) {
	srv := httptest.NewServer(toolsAnswer("a"))
	addr := srv.Listener.Addr().String()
	p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) { return map[string]string{}, nil })
	p.statusFile = filepath.Join(t.TempDir(), "s.json")
	p.wait = 150 * time.Millisecond
	read := func() proxyStatus {
		var st proxyStatus
		b, _ := os.ReadFile(p.statusFile)
		_ = json.Unmarshal(b, &st)
		return st
	}
	var out bytes.Buffer
	_ = p.serve(t.Context(), strings.NewReader(proxyCall), &out)
	if st := read(); st.State != stateUp || st.LastOK == nil {
		t.Fatalf("after a call: %+v", st)
	}
	srv.Close()
	_ = p.serve(t.Context(), strings.NewReader(proxyCall), &out)
	if st := read(); st.State != stateDown || st.Why == "" || st.LastOK == nil {
		t.Fatalf("with the gateway gone: %+v", st)
	}
	onAddr(t, addr, toolsAnswer("a"))
	_ = p.serve(t.Context(), strings.NewReader(proxyCall), &out)
	if st := read(); st.State != stateUp || st.Why != "" {
		t.Fatalf("back: %+v", st)
	}
}

// A header value is in memory only: not in the status file, the cache, stderr or the
// proxy's own output, with the gateway up, down or refusing, and not in the error of a
// helper that fails.
func TestMCPProxyKeepsHeadersOutOfFilesAndLogs(t *testing.T) {
	const secret = "s3cr3t-session-value"
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Ahto-Session") != secret {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		toolsAnswer("a")(w, r)
	}))
	addr := srv.Listener.Addr().String()
	old := proxyHeaders
	proxyHeaders = func(context.Context, Settings, string, *identity.AgentGrants) (map[string]string, error) {
		return map[string]string{"Ahto-Session": secret}, nil
	}
	t.Cleanup(func() { proxyHeaders = old })
	sf := filepath.Join(dir, "status.json")
	var stderr, out bytes.Buffer
	run := func(in string) {
		cmd := MCPProxyCommand()
		cmd.Reader, cmd.Writer, cmd.ErrWriter = strings.NewReader(in), &out, &stderr
		if err := cmd.Run(t.Context(), []string{"mcp-proxy", "--url", srv.URL, "--client", "x", "--status-file", sf}); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() {
		for _, s := range []string{out.String(), stderr.String()} {
			if strings.Contains(s, secret) {
				t.Errorf("the header value is in output: %s", s)
			}
		}
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if b, _ := os.ReadFile(path); bytes.Contains(b, []byte(secret)) {
					t.Errorf("the header value is in %s", path)
				}
			}
			return nil
		})
	}
	run(listReq + proxyCall)
	snapshot()
	srv.Close()
	cmd := MCPProxyCommand()
	cmd.Reader, cmd.Writer, cmd.ErrWriter = strings.NewReader(initReq+listReq), &out, &stderr
	if err := cmd.Run(t.Context(), []string{"mcp-proxy", "--url", "http://" + addr, "--status-file", sf}); err != nil {
		t.Fatal(err)
	}
	snapshot()

	// a helper that fails prints the value on stdout and stderr: neither reaches an error
	script := filepath.Join(t.TempDir(), "helper.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho '{\"Ahto-Session\":\""+secret+"\"}'\necho "+secret+" >&2\nexit 3\n"), 0o755); err != nil { //nolint:gosec // a test script
		t.Fatal(err)
	}
	_, err := helperHeaders([]string{script})(t.Context())
	if err == nil || strings.Contains(err.Error(), secret) || !strings.Contains(err.Error(), "exit 3") {
		t.Errorf("helper error %v", err)
	}
}

// --headers-helper runs the command with no shell and signs the call in with what it prints.
func TestMCPProxyHeadersHelper(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	var seen atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(r.Header.Get("Ahto-Session"))
		toolsAnswer("a")(w, r)
	}))
	defer srv.Close()
	dir := t.TempDir()
	script := filepath.Join(dir, "my helper.sh")                                                                                // a space: the quoting must hold it as one word
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"{\\\"Ahto-Session\\\":\\\"from-$1\\\"}\"\n"), 0o755); err != nil { //nolint:gosec // a test script
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := MCPProxyCommand()
	cmd.Reader, cmd.Writer = strings.NewReader(proxyCall), &out
	if err := cmd.Run(t.Context(), []string{"mcp-proxy", "--url", srv.URL, "--headers-helper", "'" + script + "' helper; echo no-shell"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := seen.Load().(string); got != "from-helper;" || !strings.Contains(out.String(), `"ok":true`) {
		t.Errorf("gateway saw %q; out %q", got, out.String())
	}
}

func TestSplitCommand(t *testing.T) {
	for in, want := range map[string][]string{
		`docker exec -u ahto c ahto mcp-headers`: {"docker", "exec", "-u", "ahto", "c", "ahto", "mcp-headers"},
		`a 'b c' "d e" f\ g ''`:                  {"a", "b c", "d e", "f g", ""},
		`x "it's" 'say "hi"'`:                    {"x", "it's", `say "hi"`},
		`a;b $HOME`:                              {"a;b", "$HOME"},
	} {
		if got, err := splitCommand(in); err != nil || !slices.Equal(got, want) {
			t.Errorf("splitCommand(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "  ", `a "b`, `a\`} {
		if _, err := splitCommand(bad); err == nil {
			t.Errorf("splitCommand(%q) was accepted", bad)
		}
	}
}

func TestAsGatewayUserArgs(t *testing.T) {
	for in, want := range map[string]string{
		"docker exec c ahto mcp-headers":         "docker exec -u ahto c ahto mcp-headers",
		"docker exec -u root c ahto mcp-headers": "docker exec -u root c ahto mcp-headers",
		"/bin/ahto mcp-headers":                  "/bin/ahto mcp-headers",
	} {
		if got := strings.Join(asGatewayUserArgs(strings.Fields(in)), " "); got != want {
			t.Errorf("asGatewayUserArgs(%q) = %q, want %q", in, got, want)
		}
	}
}

// BenchmarkMCPProxyCall is the steady-state call: one message to a gateway that answers,
// signed in, the answer written out.
func BenchmarkMCPProxyCall(b *testing.B) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`)
	}))
	defer srv.Close()
	p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) {
		return map[string]string{"Ahto-Session": "x"}, nil
	})
	msg := []byte(strings.TrimSpace(proxyCall))
	var out safeBuf
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		out.b.Reset()
		if err := p.forward(ctx, msg, &out); err != nil {
			b.Fatal(err)
		}
	}
}

// A call answered 502 may have run behind a proxy that lost the answer, so it is not repeated;
// a 503 was not delivered and is waited out; a symlink in place of the cache is not read.
func TestMCPProxyBadGatewayIsNotRepeated(t *testing.T) {
	for code, repeated := range map[int]bool{http.StatusBadGateway: false, http.StatusServiceUnavailable: true} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.WriteHeader(code)
		}))
		p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) { return map[string]string{}, nil })
		p.wait = 600 * time.Millisecond
		var out bytes.Buffer
		if err := p.serve(t.Context(), strings.NewReader(proxyCall), &out); err != nil {
			t.Fatal(err)
		}
		srv.Close()
		if got := calls.Load() > 1; got != repeated {
			t.Errorf("status %d: %d gateway calls, repeated %v, want %v", code, calls.Load(), got, repeated)
		}
		if strings.Count(out.String(), "\n") != 1 || !strings.Contains(out.String(), `"error"`) {
			t.Errorf("status %d: out %q", code, out.String())
		}
	}
}

func TestMCPProxyCacheRefusesASymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "other.json")
	if err := os.WriteFile(target, []byte(`{"tools":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "tools.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skip(err)
	}
	p, _ := newMCPProxy("http://127.0.0.1:1", nil)
	p.cacheFile = link
	if p.cachedList() != nil {
		t.Error("a symlink was read as the cache")
	}
	sub := filepath.Join(dir, "d")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	p.cacheFile = filepath.Join(sub, "c.json")
	p.saveList([]byte(`{}`))
	if fi, _ := os.Stat(sub); fi.Mode().Perm() != 0o700 {
		t.Errorf("the cache folder is %v, want 0700", fi.Mode().Perm())
	}
}
