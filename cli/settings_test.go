package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/advisory"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/source"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	settingsv1 "github.com/inorbithr/ahto/sdk/go/ahto/settings/v1"
	"github.com/inorbithr/ahto/src/debug"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/testwait"
)

// testWriteToken is the write token the package's HTTP helpers send. TestMain pins it
// through AHTO_WRITE_TOKEN so the loopback gateway (identity off) requires exactly this on
// writes, and never mints or persists one under a person's data dir.
const testWriteToken = "test-write-token"

// TestMain keeps every test of the package away from a person's saved settings and data.
func TestMain(m *testing.M) {
	if os.Getenv(tapChildEnv) != "" {
		tapChild()
	}
	if source.RunQueryWorker(os.Args) { // query workers of the query service tests
		return
	}
	dir, err := os.MkdirTemp("", "ahto-cli-test-")
	if err != nil {
		panic(err)
	}
	_ = os.Setenv("XDG_CONFIG_HOME", dir)
	_ = os.Setenv("XDG_DATA_HOME", dir)
	_ = os.Setenv("AHTO_WRITE_TOKEN", testWriteToken)
	_ = os.Unsetenv(EnvPrefix + "SETTINGS_FILE")
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// The gateway answers with the proto field names.
type settingRow struct {
	Key          string `json:"key"`
	Value        string `json:"value"`
	NextValue    string `json:"next_value"`
	Source       string `json:"source"`
	LockedReason string `json:"locked_reason"`
	Editable     bool   `json:"editable"`
	Pending      bool   `json:"pending"`
}

type settingsList struct {
	Settings       []settingRow `json:"settings"`
	Writable       bool         `json:"writable"`
	ReadOnlyReason string       `json:"read_only_reason"`
	RestartNeeded  bool         `json:"restart_needed"`
}

func (l settingsList) get(key string) settingRow {
	for _, r := range l.Settings {
		if r.Key == key {
			return r
		}
	}
	return settingRow{}
}

// serveSettings runs the command line with the gateway built as `ahto serve` builds it
// and hands its router to check.
func serveSettings(t *testing.T, args []string, check func(h http.Handler)) {
	t.Helper()
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			g, _, closeAll, err := gateway(ctx, cmd, nil, nil)
			if err != nil {
				return err
			}
			defer closeAll()
			check(g.Router())
			return nil
		},
	}
	if err := cmd.Run(t.Context(), append([]string{"ahto", "--lake", t.TempDir()}, args...)); err != nil {
		t.Fatal(err)
	}
}

func call(t *testing.T, h http.Handler, method, body string, out any) int {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "http://127.0.0.1/v1/settings", strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:1234" // httptest's default 192.0.2.1 is not loopback
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Ahto-Write", testWriteToken) // a write needs the token; harmless on reads
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if out != nil && rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("%s: %v: %s", method, err, rec.Body)
		}
	}
	return rec.Code
}

func TestSettingsSavedFromTheGateway(t *testing.T) {
	saved := filepath.Join(t.TempDir(), "ahto", "settings.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"PUBLIC", "")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)

	serveSettings(t, []string{"--listen", "127.0.0.1:0"}, func(h http.Handler) {
		var list settingsList
		if code := call(t, h, http.MethodGet, "", &list); code != http.StatusOK || !list.Writable {
			t.Fatalf("list: %d writable %v (%s)", code, list.Writable, list.ReadOnlyReason)
		}
		if l := list.get("protocol.listen"); l.Source != "flag" || l.Editable {
			t.Errorf("--listen shown as %+v", l)
		}
		if l := list.get("lake.dir"); l.Source != "flag" {
			t.Errorf("--lake shown as %+v", l)
		}
		for _, key := range []string{"public", "env", "protocol.allow_remote"} {
			if l := list.get(key); l.Editable || l.LockedReason == "" {
				t.Errorf("%s not locked: %+v", key, l)
			}
		}

		var resp struct {
			Settings settingsList `json:"settings"`
			Applied  []string     `json:"applied"`
			Restart  []string     `json:"restart"`
		}
		body := `{"values": {"log.level": "error", "protocol.streams.max_items": "2048"}}`
		if code := call(t, h, http.MethodPost, body, &resp); code != http.StatusOK {
			t.Fatalf("save: %d", code)
		}
		if fmt.Sprint(resp.Applied, resp.Restart) != "[log.level] [protocol.streams.max_items]" || !resp.Settings.RestartNeeded {
			t.Errorf("applied %v restart %v restart_needed %v", resp.Applied, resp.Restart, resp.Settings.RestartNeeded)
		}
		if got := log.Logger.GetLevel(); got != zerolog.ErrorLevel {
			t.Errorf("log level now %v, want error", got)
		}
		if code := call(t, h, http.MethodPost, `{"values": {"log.level": "loud"}}`, nil); code != http.StatusBadRequest {
			t.Errorf("bad level answered %d", code)
		}

		// A custom agent and an MCP server with a header, saved one field at a time.
		body = `{"values": {"agents.custom.acme.enabled": "true", "agents.custom.acme.protocol": "anthropic",
			"agents.custom.acme.base_url": "https://llm.example/anthropic", "agents.custom.acme.model": "m1",
			"agents.custom.acme.api_key": "sk-acme-secret",
			"agents.mcp.servers.docs.url": "https://mcp.example/mcp", "agents.mcp.servers.docs.headers.Authorization": "Bearer mcp-secret"}}`
		if code := call(t, h, http.MethodPost, body, &resp); code != http.StatusOK || len(resp.Restart) != 7 {
			t.Fatalf("save entries: %d restart %v", code, resp.Restart)
		}
		if code := call(t, h, http.MethodPost, `{"values": {"agents.custom.claude.model": "x"}}`, nil); code != http.StatusBadRequest {
			t.Errorf("a custom agent named claude answered %d", code)
		}
	})
	data, err := os.ReadFile(saved)
	if err != nil || !strings.Contains(string(data), "level: error") {
		t.Fatalf("saved file: %q, %v", data, err)
	}

	// The next start reads the saved file: nothing pending, source saved.
	serveSettings(t, nil, func(h http.Handler) {
		var list settingsList
		call(t, h, http.MethodGet, "", &list)
		if l := list.get("protocol.streams.max_items"); l.Source != "saved" || l.Value != "2048" || l.Pending {
			t.Errorf("after restart: %+v", l)
		}
		if list.RestartNeeded {
			t.Error("restart still needed after a restart")
		}
		if l := list.get("agents.custom.acme.model"); l.Source != "saved" || l.Value != "m1" || l.Pending || !l.Editable {
			t.Errorf("a custom agent after restart: %+v", l)
		}
		if text := fmt.Sprint(list); strings.Contains(text, "sk-acme-secret") || strings.Contains(text, "mcp-secret") ||
			!strings.HasPrefix(list.get("agents.mcp.servers.docs.headers.Authorization").Value, "sha256:") {
			t.Errorf("a secret shows: %s", text)
		}
	})
}

func TestSettingsReadOnlyWhenPublic(t *testing.T) {
	saved := filepath.Join(t.TempDir(), "settings.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"PUBLIC", "true")
	serveSettings(t, nil, func(h http.Handler) {
		var list settingsList
		if code := call(t, h, http.MethodGet, "", &list); code != http.StatusOK || list.Writable || list.ReadOnlyReason == "" {
			t.Fatalf("public list: %d %+v", code, list.ReadOnlyReason)
		}
		if code := call(t, h, http.MethodPost, `{"values": {"log.level": "debug"}}`, nil); code == http.StatusOK {
			t.Error("a public gateway saved a setting")
		}
		// Without identity, the p2p service would give anyone the node's peer IDs and
		// addresses (RFC 0034): a public gateway leaves it out, even for a loopback caller.
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1/v1/p2p/networks", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code == http.StatusOK {
			t.Errorf("a public gateway served /v1/p2p/networks: %s", rec.Body)
		}
	})
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Errorf("public gateway wrote %s: %v", saved, err)
	}
}

// A public gateway serves neither pprof, the OTLP receiver nor the agent tap: none has a sign-in
// (atlas/rfc/0021).
func TestPublicRefusesUnsignedListeners(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}
	path := filepath.Join(t.TempDir(), "ahto.yaml")
	dir := t.TempDir()
	body := "public: true\nlake:\n  dir: " + filepath.Join(dir, "lake") + "\ntasks:\n  path: " + filepath.Join(dir, "tasks.duckdb") + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "--config", path, "--pprof-listen", "127.0.0.1:0", "config"); err == nil || !strings.Contains(err.Error(), "pprof") {
		t.Errorf("public --pprof-listen: %v", err)
	}
	if _, _, err := run(t, "--config", path, "--log-level", "error", "serve", "--stdio", "--otlp-listen", "127.0.0.1:0"); err == nil || !strings.Contains(err.Error(), "otlp-listen") {
		t.Errorf("public --otlp-listen: %v", err)
	}
	if _, _, err := run(t, "--config", path, "--log-level", "error", "serve", "--stdio", "--tap-listen", "127.0.0.1:0"); err == nil || !strings.Contains(err.Error(), "tap-listen") {
		t.Errorf("public --tap-listen: %v", err)
	}
}

// The remote ingest is off in public mode (a start error), refuses a short token at start
// on a loopback gateway, and under allow_remote it takes writes while debug.* stays denied.
func TestDebugIngestSettings(t *testing.T) {
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}
	dir := t.TempDir()
	tokFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokFile, []byte("ingest-token-0123456789\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	short := filepath.Join(dir, "short")
	if err := os.WriteFile(short, []byte("tiny\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	conf := func(extra, tok string) string {
		path := filepath.Join(t.TempDir(), "ahto.yaml")
		body := "lake:\n  dir: " + filepath.Join(dir, "lake") + "\ntasks:\n  path: " + filepath.Join(dir, "tasks.duckdb") + "\n" + extra +
			"debug:\n  path: " + filepath.Join(dir, "debug.duckdb") + "\n  ingest:\n    listen: 127.0.0.1:0\n    token_file: " + tok + "\n"
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if _, _, err := run(t, "--config", conf("public: true\n", tokFile), "--log-level", "error", "serve", "--stdio"); err == nil || !strings.Contains(err.Error(), "debug.ingest") {
		t.Errorf("public with ingest: %v", err)
	}
	if _, _, err := run(t, "--config", conf("", short), "--log-level", "error", "serve", "--stdio"); err == nil || !strings.Contains(err.Error(), "shorter than") || strings.Contains(err.Error(), "tiny\n") {
		t.Errorf("short token on a loopback gateway: %v", err)
	}

	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	cfg := Settings{}
	cfg.Protocol.AllowRemote = true
	cfg.Debug = debug.Settings{Path: filepath.Join(dir, "remote.duckdb"), RetentionDays: 7,
		Ingest: debug.Ingest{Listen: addr, TokenFile: tokFile}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv, stop, err := debugService(ctx, &ucli.Command{Name: "serve"}, cfg, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	post := func(auth string) int {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/v1/traces", strings.NewReader(`{"resourceSpans":[]}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Host = "ahto.example"
		req.Header.Set("Content-Type", "application/json")
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	if code := post("Bearer ingest-token-0123456789"); code != http.StatusOK {
		t.Errorf("allow_remote ingest with the token: %d", code)
	}
	if code := post(""); code != http.StatusUnauthorized {
		t.Errorf("allow_remote ingest without a token: %d", code)
	}
	if _, err := srv.FindTraces(ctx, &debugv1.FindTracesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("debug read under allow_remote with ingest on: %v", err)
	}
}

// Without a sign-in the node's stats are served to loopback only, and never when the
// gateway is public or allows remote callers: it follows the p2p service's rules
// (RFC 0037). GetInfo names the refusal in denied_rpcs.
func TestNodeStatsAccessWithoutSignIn(t *testing.T) {
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
	t.Setenv(EnvPrefix+"ENV", "development")
	stats := func(h http.Handler, addr, path string) (int, string) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1"+path, nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	const path = "/v1/debug/node/stats?window_seconds=1"
	for _, tc := range []struct {
		name, public, remote string
		loopback             bool // a loopback caller reaches the handler
		denied               bool // GetInfo lists it in denied_rpcs
	}{
		{name: "loopback", loopback: true},
		{name: "public", public: "true", denied: true},
		{name: "remote", remote: "true", denied: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvPrefix+"PUBLIC", tc.public)
			t.Setenv(EnvPrefix+"PROTOCOL_ALLOW_REMOTE", tc.remote)
			serveSettings(t, nil, func(h http.Handler) {
				code, body := stats(h, "127.0.0.1:1234", path)
				// This node has no p2p network, so a call that reaches the handler is
				// answered 503 (no key to sign with); a refused one never gets that far.
				if (code == http.StatusServiceUnavailable) != tc.loopback {
					t.Errorf("loopback caller: %d %s", code, body)
				}
				if code, body := stats(h, "192.0.2.1:1234", path); code == http.StatusOK || code == http.StatusServiceUnavailable {
					t.Errorf("a remote caller reached the handler: %d %s", code, body)
				}
				_, info := stats(h, "127.0.0.1:1234", "/v1/base/info")
				if got := strings.Contains(info, "GetNodeStats"); got != tc.denied {
					t.Errorf("denied_rpcs names GetNodeStats = %v, want %v: %s", got, tc.denied, info)
				}
			})
		})
	}
}

// TestNodeStatsWithoutP2PServer: a node with a network key whose gateway runs without a p2p
// server (serve --stdio, mcp-tools) gets no collector, so GetNodeStats answers UNAVAILABLE
// instead of dereferencing a nil server for the fingerprint.
func TestNodeStatsWithoutP2PServer(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := p2p.LoadKey(filepath.Join(dir, "acme.key"), true); err != nil {
		t.Fatal(err)
	}
	cfg := Settings{P2P: p2p.Settings{Dir: dir, Networks: []p2p.Network{{ID: "acme"}}}}
	if c := nodeStats(&ucli.Command{}, cfg, nil, nil); c != nil {
		t.Fatalf("collector without a p2p server: %+v", c)
	}
}

// TestDebugDenyListCoversStreams: with sign-in on, a public or remote gateway denies
// DebugService by name; every unary and streaming rpc but GetNodeStats is named, so a
// new stream (WatchAgentTraffic) cannot escape the list. Without sign-in it is all.
func TestDebugDenyListCoversStreams(t *testing.T) {
	if got := debugDeny(false); !slices.Equal(got, []string{"debug.*"}) {
		t.Fatalf("without sign-in: %v", got)
	}
	got := debugDeny(true)
	d := debugv1.DebugService_ServiceDesc
	if len(d.Streams) == 0 {
		t.Fatal("DebugService has no stream: the stream case is untested")
	}
	for _, m := range d.Methods {
		if want := m.MethodName != "GetNodeStats"; slices.Contains(got, "debug."+m.MethodName) != want {
			t.Errorf("%s: denied %v, want %v", m.MethodName, !want, want)
		}
	}
	for _, st := range d.Streams {
		if !slices.Contains(got, "debug."+st.StreamName) {
			t.Errorf("stream %s is not denied", st.StreamName)
		}
	}
}

// TestAwaitWarm: `ahto serve` opens its port when the heads are loaded, when --warm-wait
// runs out, at once with --warm-wait 0, and never when it is stopped while it waits.
func TestAwaitWarm(t *testing.T) {
	done := make(chan struct{})
	close(done)
	open := make(chan struct{})
	ctx := t.Context()
	if !awaitWarm(ctx, done, time.Minute) {
		t.Fatal("warm-up done: should listen")
	}
	if !awaitWarm(ctx, open, 0) {
		t.Fatal("--warm-wait 0: should listen at once")
	}
	began := time.Now()
	if !awaitWarm(ctx, open, 50*time.Millisecond) || time.Since(began) < 50*time.Millisecond {
		t.Fatal("cap reached: should listen after the cap")
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if awaitWarm(stopped, open, time.Minute) {
		t.Fatal("stopped while waiting: should not listen")
	}
}

// TestServeLogsFeedNotice: `ahto serve` on a lake that never synced a feed logs one line
// that names `ahto security sync`, and does not sync by itself.
func TestServeLogsFeedNotice(t *testing.T) {
	var buf bytes.Buffer
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			_, start, closeAll, err := gateway(ctx, cmd, nil, nil)
			if err != nil {
				return err
			}
			defer closeAll()
			log.Logger = zerolog.New(&buf) // after the gateway set its own logger up
			start()
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--lake", t.TempDir(), "--listen", "127.0.0.1:0"}); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); strings.Count(got, "ahto security sync") != 1 || !strings.Contains(got, "no advisory feed has ever synced") {
		t.Fatalf("startup log = %q", got)
	}
}

type fakeFeeds struct {
	ran  bool
	err  error
	done chan struct{}
}

func (f *fakeFeeds) FeedNotice(context.Context) string { return "NOTICE ahto security sync" }
func (f *fakeFeeds) FirstSync(context.Context) (bool, advisory.Report, error) {
	defer close(f.done)
	return f.ran, advisory.Report{Advisories: 3}, f.err
}

// TestStartFeeds: serve starts the first sync in the background and logs its end; when it
// has nothing to do (switched off, already synced) the notice line is logged instead; any
// other gateway (bench) only logs the notice and never syncs.
func TestStartFeeds(t *testing.T) {
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)
	for _, tc := range []struct {
		name         string
		sync, ran    bool
		err          error
		want, absent string
	}{
		{"synced", true, true, nil, "the first advisory sync is done", "NOTICE"},
		{"failed", true, true, errors.New("down"), "the first advisory sync failed", "NOTICE"},
		{"nothing to do", true, false, nil, "NOTICE", "first advisory sync"},
		{"not serve", false, false, nil, "NOTICE", "first advisory sync"},
	} {
		var buf testwait.Buffer
		log.Logger = zerolog.New(&buf)
		f := &fakeFeeds{ran: tc.ran, err: tc.err, done: make(chan struct{})}
		startFeeds(t.Context(), f, tc.sync)
		if tc.sync {
			<-f.done
		}
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(buf.String(), tc.want) && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if got := buf.String(); !strings.Contains(got, tc.want) || strings.Contains(got, tc.absent) {
			t.Errorf("%s: log = %q", tc.name, got)
		}
	}
}

// With sign-in on, allow_remote does not close the debugger: the store opens and reads are
// left to the gateway's authorizer; public mode stays closed (atlas/rfc/0021, issue #780).
// The agent session log and the tap's traffic stay refused in every case: debugService
// itself marks the server remote, so nothing here sets it (atlas/prd/0005, atlas/rfc/0045).
func TestDebugReadsUnderAllowRemoteNeedSignIn(t *testing.T) {
	for _, tc := range []struct {
		name           string
		public, signIn bool
		denied         bool
	}{
		{"remote without sign-in", false, false, true},
		{"remote with sign-in", false, true, false},
		{"public with sign-in", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Settings{Public: tc.public}
			cfg.Protocol.AllowRemote = true
			cfg.Debug = debug.Settings{Path: filepath.Join(t.TempDir(), "d.duckdb"), RetentionDays: 7}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			srv, stop, err := debugService(ctx, &ucli.Command{Name: "serve", Flags: []ucli.Flag{&ucli.StringFlag{Name: "otlp-listen", Value: "off"}}}, cfg, nil, func() func() *p2p.Snapshot {
				if !tc.signIn {
					return nil
				}
				return func() *p2p.Snapshot { return nil }
			}())
			if err != nil {
				t.Fatal(err)
			}
			defer stop()
			srv.SetPublic(tc.public)
			srv.RequireSignIn(tc.signIn)
			_, err = srv.FindTraces(ctx, &debugv1.FindTracesRequest{})
			if got := status.Code(err) == codes.PermissionDenied; got != tc.denied {
				t.Errorf("FindTraces: %v, denied want %v", err, tc.denied)
			}
			if _, err := srv.ListAgentSessions(ctx, &debugv1.ListAgentSessionsRequest{}); status.Code(err) != codes.PermissionDenied {
				t.Errorf("ListAgentSessions: %v, want denied", err)
			}
			if _, err := srv.ListAgentTraffic(ctx, &debugv1.ListAgentTrafficRequest{}); status.Code(err) != codes.PermissionDenied {
				t.Errorf("ListAgentTraffic: %v, want denied", err)
			}
			if _, err := srv.GetAgentTurn(ctx, &debugv1.GetAgentTurnRequest{Turn: 1}); status.Code(err) != codes.PermissionDenied {
				t.Errorf("GetAgentTurn: %v, want denied", err)
			}
		})
	}
}

// With no GOMEMLIMIT the gateway sets the Go heap's limit from the host's memory, leaving
// room for query_memory; with GOMEMLIMIT set it leaves the owner's value alone.
func TestSetGoMemoryLimit(t *testing.T) {
	const gib = 1 << 30
	l := lake.Limits{QueryMemory: "4GB"}
	var got int64
	set := func(n int64) int64 { got = n; return 0 }
	setGoMemoryLimit(l, 10*gib, true, set)
	if got != 0 {
		t.Fatalf("GOMEMLIMIT set: the limit was changed to %d", got)
	}
	setGoMemoryLimit(l, 0, false, set)
	if got != 0 {
		t.Fatalf("unknown host memory: the limit was changed to %d", got)
	}
	setGoMemoryLimit(l, 10*gib, false, set)
	if want := l.GoMemoryLimit(10 * gib); got != want || got <= 0 || got >= 10*gib {
		t.Fatalf("limit = %d, want %d under the host's 10 GiB", got, want)
	}
}

// The settings admin check counts a signed-in person who is admin network-wide, and nobody
// else: not a repository-scoped admin (Standing says admin=false for it), not a caller
// with no session, and not identity off, where Standing says no person and admin (#1294).
func TestSettingsAdminIsNetworkWideOnly(t *testing.T) {
	for _, c := range []struct {
		name   string
		person string
		admin  bool
		err    error
		want   bool
	}{
		{"network admin", "ana", true, nil, true},
		{"repository-scoped admin", "bo", false, nil, false},
		{"identity off", "", true, nil, false},
		{"no session", "", false, errors.New("no session"), false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := adminFrom(func(context.Context) (string, bool, error) { return c.person, c.admin, c.err })(t.Context())
			if got != c.want {
				t.Errorf("admin = %v, want %v", got, c.want)
			}
		})
	}
	if adminOf(nil) != nil {
		t.Error("without sign-in the check must be nil")
	}
}

// A custom agent and an MCP server with a header, added, restarted, asked, and removed through the
// settings API of a gateway built as `ahto serve` builds it (issue 1311). The stubs are httptest
// servers: an OpenAI-compatible chat API that wants the saved key, and an MCP server that wants the
// saved header. Nothing waits for a restart that the caller did not save, no answer carries a secret,
// and an unset entry leaves the saved file whole.
func TestSettingsCustomAgentAndMCPRoundTrip(t *testing.T) {
	const apiKey, token = "sk-roundtrip-aaaa1111", "Bearer mcp-roundtrip-bbbb2222"
	var mu sync.Mutex
	var keys, headers []string
	var withTools int
	chat := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		keys = append(keys, r.Header.Get("Authorization"))
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/models":
			_, _ = io.WriteString(w, `{"data":[{"id":"m1"}]}`)
		case "/v1/chat/completions":
			var req struct {
				Tools []json.RawMessage `json:"tools"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			mu.Lock()
			withTools = len(req.Tools)
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok from the stub\"}}]}\n\n")
			_, _ = io.WriteString(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":3}}\n\n")
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(chat.Close)
	srv := mcp.NewServer(&mcp.Implementation{Name: "docs", Version: "1"}, nil)
	type in struct{}
	mcp.AddTool(srv, &mcp.Tool{Name: "ping", Description: "Answers pong."},
		func(context.Context, *mcp.CallToolRequest, in) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "pong"}}}, nil, nil
		})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	docs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		headers = append(headers, r.Header.Get("Authorization"))
		mu.Unlock()
		if r.Header.Get("Authorization") != token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(docs.Close)

	saved := filepath.Join(t.TempDir(), "ahto", "settings.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"PUBLIC", "")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
	t.Setenv(EnvPrefix+"AGENTS_ENABLED", "true")
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)

	// shows lists the settings and fails when a secret is in the answer.
	shows := func(h http.Handler) *settingsv1.ListSettingsResponse {
		t.Helper()
		var list settingsv1.ListSettingsResponse
		r := loopback(t, h, http.MethodGet, "/v1/settings", "")
		decode(t, r, &list)
		if s := string(r.body); strings.Contains(s, apiKey) || strings.Contains(s, "mcp-roundtrip") {
			t.Errorf("a secret is in the settings answer: %s", s)
		}
		return &list
	}
	rowOf := func(l *settingsv1.ListSettingsResponse, key string) *settingsv1.Setting {
		for _, s := range l.GetSettings() {
			if s.GetKey() == key {
				return s
			}
		}
		return &settingsv1.Setting{}
	}
	pending := func(l *settingsv1.ListSettingsResponse, prefix string) (n int) {
		for _, s := range l.GetSettings() {
			if strings.HasPrefix(s.GetKey(), prefix) && s.GetPending() {
				n++
			}
		}
		return n
	}

	// Add both, one field a row.
	serveSettings(t, []string{"--listen", "127.0.0.1:0"}, func(h http.Handler) {
		body, _ := json.Marshal(map[string]any{"values": map[string]string{
			"agents.custom.stubai.enabled": "true", "agents.custom.stubai.protocol": "openai", "agents.custom.stubai.base_url": chat.URL + "/v1",
			"agents.custom.stubai.model": "m1", "agents.custom.stubai.api_key": apiKey,
			"agents.mcp.servers.stubdocs.url": docs.URL, "agents.mcp.servers.stubdocs.headers.Authorization": token,
		}})
		var up settingsv1.UpdateSettingsResponse
		r := loopback(t, h, http.MethodPost, "/v1/settings", string(body))
		decode(t, r, &up)
		if strings.Contains(string(r.body), apiKey) || strings.Contains(string(r.body), "mcp-roundtrip") {
			t.Errorf("a secret is in the save answer: %s", r.body)
		}
		if len(up.GetRestart()) != 7 || len(up.GetApplied()) != 0 {
			t.Errorf("restart %v applied %v", up.GetRestart(), up.GetApplied())
		}
		// Only what was saved waits: not the defaults the new agent gets (ask_model, timeout, ...).
		if n := pending(up.GetSettings(), "agents.custom.stubai."); n != 5 {
			t.Errorf("%d rows of the new agent wait for a restart, want the 5 saved", n)
		}
		if key := rowOf(up.GetSettings(), "agents.custom.stubai.api_key"); !key.GetSecret() || !strings.HasPrefix(key.GetNextValue(), "sha256:") || !key.GetPending() {
			t.Errorf("key row: %+v", key)
		}
		if hdr := rowOf(up.GetSettings(), "agents.mcp.servers.stubdocs.headers.Authorization"); !hdr.GetSecret() || !strings.HasPrefix(hdr.GetNextValue(), "sha256:") {
			t.Errorf("header row: %+v", hdr)
		}
		// Not running yet: the agent list does not have it.
		var agents agentv1.ListAgentsResponse
		decode(t, loopback(t, h, http.MethodGet, "/v1/agents", ""), &agents)
		if slices.ContainsFunc(agents.GetAgents(), func(a *agentv1.Agent) bool { return a.GetName() == "stubai" }) {
			t.Error("the agent runs before a restart")
		}
	})
	if data := readFile(t, saved); !strings.Contains(data, "stubai:") || !strings.Contains(data, apiKey) || !strings.Contains(data, "mcp-roundtrip") {
		t.Fatalf("saved file: %s", data)
	}

	// After a restart: listed and ready, nothing waits, Test (an ask) reaches the stubs with the saved key and
	// header, and the chat request carries the MCP server's tool.
	serveSettings(t, []string{"--listen", "127.0.0.1:0"}, func(h http.Handler) {
		l := shows(h)
		if l.GetRestartNeeded() || pending(l, "agents.") != 0 {
			t.Errorf("after a restart: restart_needed %v, %d rows wait", l.GetRestartNeeded(), pending(l, "agents."))
		}
		if m := rowOf(l, "agents.custom.stubai.model"); m.GetValue() != "m1" || m.GetSource() != "saved" || !m.GetEditable() {
			t.Errorf("model row: %+v", m)
		}
		var agents agentv1.ListAgentsResponse
		decode(t, loopback(t, h, http.MethodGet, "/v1/agents", ""), &agents)
		var ready bool
		for _, a := range agents.GetAgents() {
			if a.GetName() == "stubai" {
				ready = a.GetReady()
				if a.GetKind() != "custom" || a.GetReason() != "" {
					t.Errorf("agent: %v", a)
				}
			}
		}
		if !ready {
			t.Fatalf("stubai is not ready: %v", agents.GetAgents())
		}
		var ask agentv1.AskResponse
		decode(t, loopback(t, h, http.MethodPost, "/v1/agents/stubai/ask", `{"prompt":"Reply with the single word ok.","max_turns":1}`), &ask)
		if ask.GetText() != "ok from the stub" {
			t.Errorf("ask: %q", ask.GetText())
		}
	})
	mu.Lock()
	if len(keys) == 0 || slices.ContainsFunc(keys, func(k string) bool { return k != "Bearer "+apiKey }) {
		t.Errorf("the chat stub saw keys %q, want only the saved one", keys)
	}
	if len(headers) == 0 || slices.ContainsFunc(headers, func(h string) bool { return h != token }) || withTools != 1 {
		t.Errorf("the MCP stub saw headers %q, chat request had %d tools", headers, withTools)
	}
	mu.Unlock()

	// Take both out: the file is gone with them, and so is every secret in it and in the answers.
	serveSettings(t, []string{"--listen", "127.0.0.1:0"}, func(h http.Handler) {
		var up settingsv1.UpdateSettingsResponse
		r := loopback(t, h, http.MethodPost, "/v1/settings", `{"unset":["agents.custom.stubai","agents.mcp.servers.stubdocs"]}`)
		decode(t, r, &up)
		for _, s := range up.GetSettings().GetSettings() {
			if strings.HasPrefix(s.GetKey(), "agents.custom.stubai") || strings.HasPrefix(s.GetKey(), "agents.mcp.servers.stubdocs") {
				t.Errorf("%s is listed after the unset", s.GetKey())
			}
		}
		if code := loopback(t, h, http.MethodPost, "/v1/settings", `{"unset":["agents.custom.stubai"]}`).code; code != http.StatusBadRequest {
			t.Errorf("unsetting an entry twice answered %d", code)
		}
	})
	if data := readFile(t, saved); data != "" {
		t.Errorf("saved file after the last entry went: %s", data)
	}
	serveSettings(t, nil, func(h http.Handler) {
		var agents agentv1.ListAgentsResponse
		decode(t, loopback(t, h, http.MethodGet, "/v1/agents", ""), &agents)
		if slices.ContainsFunc(agents.GetAgents(), func(a *agentv1.Agent) bool { return a.GetName() == "stubai" }) {
			t.Error("the removed agent runs after a restart")
		}
		if n := len(rowsWith(shows(h), "agents.custom.stubai")) + len(rowsWith(shows(h), "agents.mcp.servers.stubdocs")); n != 0 {
			t.Errorf("%d rows of the removed entries after a restart", n)
		}
	})
}

// rowsWith lists the rows whose key starts with prefix.
func rowsWith(l *settingsv1.ListSettingsResponse, prefix string) (out []string) {
	for _, s := range l.GetSettings() {
		if strings.HasPrefix(s.GetKey(), prefix) {
			out = append(out, s.GetKey())
		}
	}
	return out
}
