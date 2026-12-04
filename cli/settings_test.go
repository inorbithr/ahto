package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/p2p"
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
