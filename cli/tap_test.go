package cli

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"

	debugv1 "github.com/inorbithr/ahto/sdk/go/ahto/debug/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/agenttap"
	"github.com/inorbithr/ahto/src/debug"
	"github.com/inorbithr/ahto/src/testwait"
)

// TestTapRoutes: the provider routes follow each agent's base URL, and every agent whose
// model is on this machine, built-in or custom, gets local/<name>; a remote custom agent
// does not.
func TestTapRoutes(t *testing.T) {
	var s agent.Settings
	s.SetDefaults()
	s.Claude.BaseURL = "https://x"
	s.Custom = map[string]agent.Config{
		"lab":    {BaseURL: "http://localhost:8000/v1"},
		"remote": {BaseURL: "https://x/v1"},
	}
	got := map[string]string{}
	var names []string
	for _, r := range tapRoutes(&s) {
		got[r.Name] = r.Upstream
		names = append(names, r.Name)
	}
	want := map[string]string{
		"anthropic":    "https://x",
		"openai":       agent.OpenAIAPI,
		"codex":        agent.ChatGPTAPI,
		"xai":          agent.XAIAPI + "/v1",
		"local/ollama": s.Ollama.BaseURL,
		"local/lab":    "http://localhost:8000/v1",
	}
	if len(got) != len(want) || len(names) != len(want) {
		t.Fatalf("routes %v, want %v", names, want)
	}
	for n, u := range want {
		if got[n] != u {
			t.Errorf("%s = %q, want %q", n, got[n], u)
		}
	}
	if i, j := slices.Index(names, "local/ollama"), slices.Index(names, "local/lab"); i > j {
		t.Errorf("order %v: built-in agents come before custom ones", names)
	}
	if _, err := agenttap.NewTap(t.Context(), agenttap.NewRing(8), tapRoutes(&s), agenttap.Options{}); err != nil {
		t.Errorf("the tap refuses its own routes: %v", err)
	}
}

// TestTapListen: off answers no tap; on a free loopback port the tap answers its address
// and passes a call through to the agent's local model, recording it; a public address asked for by name
// is an error.
func TestTapListen(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	defer up.Close()
	var s agent.Settings
	s.SetDefaults()
	s.Ollama.BaseURL = up.URL

	start := func(args ...string) (*agenttap.Tap, func(), error) {
		var (
			tap  *agenttap.Tap
			stop func()
			err  error
		)
		cmd := &ucli.Command{
			Name: "serve",
			Flags: []ucli.Flag{
				&ucli.StringFlag{Name: "tap-listen", Value: agenttap.DefaultListen},
				&ucli.BoolFlag{Name: "tap-bodies"},
				&ucli.BoolFlag{Name: "stdio"},
			},
			Action: func(ctx context.Context, cmd *ucli.Command) error {
				tap, stop, err = tapListen(ctx, cmd, &s)
				return nil
			},
		}
		if rerr := cmd.Run(t.Context(), append([]string{"serve"}, args...)); rerr != nil {
			t.Fatal(rerr)
		}
		return tap, stop, err
	}
	for _, off := range [][]string{{"--tap-listen", "off"}, {"--tap-listen", ""}, {"--stdio"}} {
		if tap, _, err := start(off...); tap != nil || err != nil {
			t.Errorf("%v: tap %v, err %v", off, tap != nil, err)
		}
	}
	if _, _, err := start("--tap-listen", "0.0.0.0:0"); err == nil {
		t.Error("a public address was accepted")
	}

	tap, stop, err := start("--tap-listen", "127.0.0.1:0")
	if err != nil || tap == nil {
		t.Fatalf("tap %v, err %v", tap != nil, err)
	}
	defer stop()
	if tap.Addr() == "" {
		t.Fatal("no address")
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+tap.Addr()+"/tap/local/ollama/v1/chat/completions", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	for deadline := time.Now().Add(5 * time.Second); tap.Ring().Last() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the call was not recorded")
		}
	}
}

// TestTapCommand: claude's calls go through the tap by its base URL; codex's by its
// openai_base_url, at the ChatGPT backend's route when it signs in with a subscription
// and at the API's with a key; the command keeps its own arguments.
func TestTapCommand(t *testing.T) {
	for _, c := range []struct {
		args []string
		auth string
		want string
	}{
		{[]string{"claude", "-p", "hi"}, agent.AuthSubscription, "claude -p hi"},
		{[]string{"/bin/codex", "exec", "hi"}, agent.AuthSubscription, `/bin/codex -c openai_base_url="http://127.0.0.1:9/tap/codex/codex" exec hi`},
		{[]string{"codex", "exec"}, agent.AuthAPIKey, `codex -c openai_base_url="http://127.0.0.1:9/tap/openai/v1" exec`},
		{[]string{"grok", "-p", "hi"}, agent.AuthSubscription, "grok -p hi"},
	} {
		args, env := tapCommand("127.0.0.1:9", c.args, c.auth)
		if got := strings.Join(args, " "); got != c.want {
			t.Errorf("%v: %s, want %s", c.args, got, c.want)
		}
		if !slices.Equal(env, []string{"ANTHROPIC_BASE_URL=http://127.0.0.1:9/tap/anthropic", "GROK_XAI_API_BASE_URL=http://127.0.0.1:9/tap/xai"}) {
			t.Errorf("env %v", env)
		}
	}
}

// TestClaudeOTel: wrap mode sends Claude Code's own log events to the loopback receiver,
// only for claude, only with the receiver on, never over an exporter or endpoint the
// person chose, and never with a content opt-in.
func TestClaudeOTel(t *testing.T) {
	none := func(string) string { return "" }
	env := claudeOTel("127.0.0.1:7", []string{"/usr/local/bin/claude", "-p", "hi"}, none)
	for _, want := range []string{
		"CLAUDE_CODE_ENABLE_TELEMETRY=1",
		"OTEL_LOGS_EXPORTER=otlp",
		"OTEL_EXPORTER_OTLP_LOGS_PROTOCOL=http/protobuf",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT=http://127.0.0.1:7/v1/logs",
		"OTEL_LOGS_EXPORT_INTERVAL=1000",
		"OTEL_METRICS_EXPORTER=none",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("no %s in %v", want, env)
		}
	}
	for _, e := range env {
		if strings.Contains(e, "LOG_USER_PROMPTS") || strings.Contains(e, "TOOL_DETAILS") || strings.Contains(e, "RAW_API_BODIES") ||
			strings.Contains(e, "ASSISTANT_RESPONSES") || strings.Contains(e, "TOOL_CONTENT") {
			t.Errorf("content opt-in %s", e)
		}
	}
	metrics := func(k string) string {
		if k == "OTEL_METRICS_EXPORTER" {
			return "prometheus"
		}
		return ""
	}
	if env := claudeOTel("127.0.0.1:7", []string{"claude"}, metrics); slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "OTEL_METRICS_EXPORTER=") }) {
		t.Errorf("the person's metrics exporter overridden: %v", env)
	}
	for _, c := range []struct {
		name string
		otlp string
		args []string
		set  string
	}{
		{"codex", "127.0.0.1:7", []string{"codex"}, ""},
		{"grok", "127.0.0.1:7", []string{"grok"}, ""},
		{"receiver off", "", []string{"claude"}, ""},
		{"own exporter", "127.0.0.1:7", []string{"claude"}, "OTEL_LOGS_EXPORTER"},
		{"own endpoint", "127.0.0.1:7", []string{"claude"}, "OTEL_EXPORTER_OTLP_ENDPOINT"},
		{"own logs endpoint", "127.0.0.1:7", []string{"claude"}, "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT"},
	} {
		getenv := func(k string) string {
			if k == c.set {
				return "x"
			}
			return ""
		}
		if env := claudeOTel(c.otlp, c.args, getenv); env != nil {
			t.Errorf("%s: %v", c.name, env)
		}
	}
}

// TestTapCommandGrok: the base URL wrap mode gives grok reaches xAI's /v1 through the
// tap's xai route, the way grok appends its paths to it.
func TestTapCommandGrok(t *testing.T) {
	paths := make(chan string, 1)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths <- r.URL.Path
		w.WriteHeader(http.StatusOK)
	}))
	defer up.Close()
	var s agent.Settings
	s.SetDefaults()
	s.Grok.BaseURL = up.URL + "/v1"
	tap, err := agenttap.NewTap(t.Context(), agenttap.NewRing(8), tapRoutes(&s), agenttap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer tap.Close()
	srv := httptest.NewServer(tap)
	defer srv.Close()
	_, env := tapCommand(strings.TrimPrefix(srv.URL, "http://"), []string{"grok"}, agent.AuthAPIKey)
	var base string
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, "GROK_XAI_API_BASE_URL="); ok {
			base = v
		}
	}
	if base == "" {
		t.Fatalf("no GROK_XAI_API_BASE_URL in %v", env)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/chat/completions", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := <-paths; got != "/v1/chat/completions" {
		t.Errorf("upstream got %s, want /v1/chat/completions", got)
	}
}

func TestMicros(t *testing.T) {
	for us, want := range map[int64]string{0: "-", 999: "999µs", 1500: "1.5ms", 2_340_000: "2.34s"} {
		if got := micros(us); got != want {
			t.Errorf("micros(%d) = %q, want %q", us, got, want)
		}
	}
}

// tapChildEnv makes the test binary tapChild: the command a wrapped tap runs.
const tapChildEnv = "AHTO_TEST_TAP_CHILD"

// tapChild sends one model call to ANTHROPIC_BASE_URL, says so on stdout and exits 3.
func tapChild() {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		os.Getenv("ANTHROPIC_BASE_URL")+"/v1/messages", strings.NewReader(`{"model":"m","messages":[]}`))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		var resp *http.Response
		if resp, err = http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}
	if err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(2)
	}
	_, _ = os.Stdout.WriteString("child done\n")
	os.Exit(3)
}

// tapGateway serves a debug service with a listening tap whose anthropic route goes to
// a fake model, and answers the gateway's and the tap's addresses.
func tapGateway(t *testing.T) (gw string, tap *agenttap.Tap) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"type":"message","model":"m","content":[],"usage":{"input_tokens":5,"output_tokens":7}}`))
	}))
	t.Cleanup(up.Close)
	tap, err := agenttap.NewTap(t.Context(), agenttap.NewRing(64), []agenttap.Route{{Name: "anthropic", Upstream: up.URL}}, agenttap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tap.Close)
	if _, err := tap.Listen(t.Context(), "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	srv := debug.NewServer(nil, nil, nil)
	srv.SetTap(tap)
	lis, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := grpc.NewServer()
	debugv1.RegisterDebugServiceServer(g, srv)
	go func() { _ = g.Serve(lis) }()
	t.Cleanup(g.Stop)
	return lis.Addr().String(), tap
}

// tapCall sends one model call of session s1 through the tap and waits until both its packets are kept.
func tapCall(t *testing.T, tap *agenttap.Tap) {
	t.Helper()
	n := tap.Ring().Last()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+tap.Addr()+"/tap/anthropic/v1/messages",
		strings.NewReader(`{"model":"m","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-Id", "s1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	for deadline := time.Now().Add(5 * time.Second); tap.Ring().Last() < n+2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the tap kept no packets")
		}
	}
}

// TestAgentTap: the list prints the call's request and reply oldest first with the
// reply's tokens and a summary line, and one JSON object per packet with -o jsonl; a
// gateway with the tap off says how to turn it on; a followed tap refuses -o json.
func TestAgentTap(t *testing.T) {
	gw, tap := tapGateway(t)
	tapCall(t, tap)

	out, err := runCLI(t, "", "agent", "tap", "--gateway", gw)
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(out), "\n")
	if len(rows) != 4 || !strings.Contains(rows[1], "model_request") || !strings.Contains(rows[2], "model_response") {
		t.Fatalf("list:\n%s", out)
	}
	if f := strings.Fields(rows[2]); !slices.Contains(f, "5") || !slices.Contains(f, "7") {
		t.Errorf("reply row lacks its tokens: %s", rows[2])
	}
	if !strings.HasPrefix(rows[3], "1 replies, 0 errors · latency p50 ") || !strings.Contains(rows[3], "tokens in 5 out 7") {
		t.Errorf("summary: %s", rows[3])
	}

	out, err = runCLI(t, "", "agent", "tap", "--gateway", gw, "--kind", "model_response", "-o", "jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var p struct {
		Kind        string `json:"kind"`
		OutputToken string `json:"output_tokens"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &p); err != nil || p.Kind != "model_response" || p.OutputToken != "7" {
		t.Errorf("jsonl %q: %+v %v", out, p, err)
	}

	if _, err := runCLI(t, "", "agent", "tap", "--gateway", gw, "-f", "-o", "json"); err == nil || !strings.Contains(err.Error(), "jsonl") {
		t.Errorf("follow -o json: %v", err)
	}

	off := debug.NewServer(nil, nil, nil)
	lis, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	g := grpc.NewServer()
	debugv1.RegisterDebugServiceServer(g, off)
	go func() { _ = g.Serve(lis) }()
	defer g.Stop()
	if _, err := runCLI(t, "", "agent", "tap", "--gateway", lis.Addr().String()); err == nil || !strings.Contains(err.Error(), "--tap-listen") {
		t.Errorf("tap off: %v", err)
	}
}

// TestAgentTapTurn: --turn lists one exchange, its request and reply, then its span; it
// refuses -f, and a turn the tap does not keep is an error.
func TestAgentTapTurn(t *testing.T) {
	gw, tap := tapGateway(t)
	tapCall(t, tap)

	out, err := runCLI(t, "", "agent", "tap", "--gateway", gw, "--session", "s1", "--turn", "1")
	if err != nil {
		t.Fatal(err)
	}
	rows := strings.Split(strings.TrimSpace(out), "\n")
	if len(rows) != 4 || !strings.Contains(rows[1], "model_request") || !strings.Contains(rows[2], "model_response") {
		t.Fatalf("turn:\n%s", out)
	}
	if !strings.HasPrefix(rows[3], "span ") || !strings.Contains(rows[3], " · chat m · ") || !strings.Contains(rows[3], "gen_ai.usage.output_tokens=7") {
		t.Errorf("span line: %s", rows[3])
	}

	if _, err := runCLI(t, "", "agent", "tap", "--gateway", gw, "--session", "s1", "--turn", "1", "-f"); err == nil || !strings.Contains(err.Error(), "--follow") {
		t.Errorf("turn -f: %v", err)
	}
	if _, err := runCLI(t, "", "agent", "tap", "--gateway", gw, "--session", "s1", "--turn", "9"); err == nil || !strings.Contains(err.Error(), "no turn 9") {
		t.Errorf("turn 9: %v", err)
	}
}

// TestAgentTapEfficiency: --efficiency prints a line per model and the summary of all
// in text, the report in JSON, and refuses what it cannot filter by.
func TestAgentTapEfficiency(t *testing.T) {
	gw, tap := tapGateway(t)
	tapCall(t, tap)
	// A pushed result whose call_id matches no call in the window.
	orphan := &agenttap.Packet{Time: time.Now(), Kind: agenttap.KindToolResult, Dir: agenttap.DirIn}
	agenttap.SetField(&orphan.Agent, "codex")
	agenttap.SetField(&orphan.Session, "s1")
	agenttap.SetField(&orphan.CallID, "call_x")
	tap.Ring().Push(orphan)
	// A skill load the agent reported over OTLP: loaded on the Skill row, never called.
	load := &agenttap.Packet{Time: time.Now(), Kind: agenttap.KindSkillLoad, Dir: agenttap.DirOut}
	agenttap.SetField(&load.Agent, "claude")
	agenttap.SetField(&load.Provider, agenttap.OTLPProvider)
	agenttap.SetField(&load.Name, "pdf")
	tap.Ring().Push(load)

	out, err := runCLI(t, "", "agent", "tap", "--gateway", gw, "--efficiency")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "\nm: 1 replies, 0 errors") || !strings.Contains(out, "\nroute anthropic: 1 replies, 0 errors") ||
		strings.Contains(out, "route otlp") || !strings.Contains(out, "\nall, seq 1 to 4: 1 replies") ||
		!strings.Contains(out, "RESULTS") || !strings.Contains(out, "RETRIES") || !strings.Contains(out, "LOADED") ||
		!strings.Contains(out, "\n1 tool results matched no call in the window\n") {
		t.Errorf("text:\n%s", out)
	}

	out, err = runCLI(t, "", "agent", "tap", "--gateway", gw, "--efficiency", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Models []struct {
			Model string `json:"model"`
		} `json:"models"`
		Routes []struct {
			Route string `json:"route"`
		} `json:"routes"`
		Tools []struct {
			Name   string `json:"name"`
			Called string `json:"called"`
			Loaded string `json:"loaded"`
		} `json:"tools"`
		ToSeq            string `json:"to_seq"`
		UnmatchedResults string `json:"unmatched_results"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || len(doc.Models) != 1 || doc.Models[0].Model != "m" ||
		doc.ToSeq != "4" || doc.UnmatchedResults != "1" || len(doc.Routes) != 1 || doc.Routes[0].Route != "anthropic" {
		t.Errorf("json %q: %+v %v", out, doc, err)
	}
	loaded := 0
	for _, r := range doc.Tools {
		if r.Loaded != "0" { // the JSON carries every count, zeros too
			loaded++
			if r.Name != agenttap.SkillTool || r.Loaded != "1" || r.Called != "0" {
				t.Errorf("row %+v: want only the Skill row loaded once and never called", r)
			}
		}
	}
	if loaded != 1 {
		t.Errorf("json %q: %d rows loaded, want the Skill row", out, loaded)
	}

	out, err = runCLI(t, "", "agent", "tap", "--gateway", gw, "--efficiency", "--route", "codex")
	if err != nil || strings.Contains(out, "route anthropic") || !strings.Contains(out, "all, seq 0 to 0: 0 replies") {
		t.Errorf("--route codex: %q %v", out, err)
	}
	if _, err := runCLI(t, "", "agent", "tap", "--gateway", gw, "--route", "codex"); err == nil || !strings.Contains(err.Error(), "--route") {
		t.Errorf("--route without --efficiency: %v", err)
	}

	for _, args := range [][]string{{"-f"}, {"--name", "Read"}, {"--kind", "tool_call"}, {"--session", "s1", "--turn", "1"}, {"--", "true"}} {
		a := append([]string{"agent", "tap", "--gateway", gw, "--efficiency"}, args...)
		if _, err := runCLI(t, "", a...); err == nil || !strings.Contains(err.Error(), "--efficiency") {
			t.Errorf("%v: %v", args, err)
		}
	}
}

// TestAgentTapFollow: a followed tap prints the backlog, then a call made after it.
func TestAgentTapFollow(t *testing.T) {
	gw, tap := tapGateway(t)
	tapCall(t, tap)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var out testwait.Buffer
	done := make(chan error, 1)
	go func() {
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = &out, &out
		done <- cmd.Run(ctx, []string{"ahto", "--log-level", "error", "agent", "tap", "-f", "--gateway", gw, "-o", "jsonl"})
	}()
	for deadline := time.Now().Add(5 * time.Second); strings.Count(out.String(), "\n") < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no backlog: %q", out.String())
		}
	}
	tapCall(t, tap)
	for deadline := time.Now().Add(5 * time.Second); strings.Count(out.String(), "\n") < 4; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the new call was not followed: %q", out.String())
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Errorf("follow ended with %v", err)
	}
}

// TestAgentTapRun: a wrapped command's model calls go through the tap; its packets and
// the summary of its run go to stderr, its own output to stdout, and its exit code is
// the tap's.
func TestAgentTapRun(t *testing.T) {
	gw, tap := tapGateway(t)
	tapCall(t, tap) // before the run: not in its summary
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(tapChildEnv, "1")
	exited := -1
	defer func(f func(int)) { ucli.OsExiter = f }(ucli.OsExiter)
	ucli.OsExiter = func(code int) { exited = code }

	out, errOut, err := runCLI2(t, "", "agent", "tap", "--gateway", gw, "--", exe)
	if exited != 3 && !strings.Contains(errString(err), "exit") {
		t.Errorf("exit %d, err %v", exited, err)
	}
	if out != "child done\n" {
		t.Errorf("stdout %q", out)
	}
	if strings.Count(errOut, "model_request") != 1 || strings.Count(errOut, "model_response") != 1 ||
		!strings.Contains(errOut, "1 replies, 0 errors") {
		t.Errorf("stderr:\n%s", errOut)
	}
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// TestCodexOTel: a codex run through the tap exports its traces to the tap's receiver, by a
// -c override that sets only the trace exporter. A person's own OTel settings, on the
// command line or in config.toml, and a config.toml ahto cannot read are left alone, and
// no content opt-in is ever set.
func TestCodexOTel(t *testing.T) {
	none := func() []byte { return nil }
	got := codexOTel("127.0.0.1:7", []string{"/usr/local/bin/codex", "exec", "hi"}, none)
	want := []string{"/usr/local/bin/codex",
		"-c", `otel.trace_exporter={otlp-http={endpoint="http://127.0.0.1:7/v1/traces",protocol="binary"}}`,
		"-c", `otel.exporter={otlp-http={endpoint="http://127.0.0.1:7/v1/logs",protocol="binary"}}`, "exec", "hi"}
	if !slices.Equal(got, want) {
		t.Errorf("args %q, want %q", got, want)
	}
	for _, a := range got {
		if strings.Contains(a, "log_user_prompt") || strings.Contains(a, "log_agent_responses") || strings.Contains(a, "log_guardian") {
			t.Errorf("content opt-in %s", a)
		}
	}
	cfg := func(s string) func() []byte { return func() []byte { return []byte(s) } }
	if got := codexOTel("127.0.0.1:7", []string{"codex"}, cfg("model = \"gpt-5-codex\"\n[otel]\nenvironment = \"dev\"\n")); len(got) != 5 {
		t.Errorf("an [otel] table without a trace exporter: %q", got)
	}
	for _, c := range []struct {
		name   string
		otlp   string
		args   []string
		config func() []byte
	}{
		{"claude", "127.0.0.1:7", []string{"claude"}, none},
		{"receiver off", "", []string{"codex"}, none},
		{"own -c", "127.0.0.1:7", []string{"codex", "-c", "otel.exporter=none"}, none},
		{"own -c=", "127.0.0.1:7", []string{"codex", "-c=otel.trace_exporter=none"}, none},
		{"own --config", "127.0.0.1:7", []string{"codex", "exec", "--config", " otel.environment=\"x\""}, none},
		{"own --config=", "127.0.0.1:7", []string{"codex", "--config=otel.trace_exporter=none"}, none},
		{"own trace exporter", "127.0.0.1:7", []string{"codex"}, cfg("[otel]\ntrace_exporter = \"none\"\n")},
		{"own trace exporter table", "127.0.0.1:7", []string{"codex"}, cfg("[otel.trace_exporter.otlp-http]\nendpoint = \"x\"\n")},
		{"own log exporter", "127.0.0.1:7", []string{"codex"}, cfg("[otel]\nexporter = \"none\"\n")},
		{"own log exporter table", "127.0.0.1:7", []string{"codex"}, cfg("[otel.exporter.otlp-http]\nendpoint = \"x\"\n")},
		{"own -c exporter", "127.0.0.1:7", []string{"codex", "-c", "otel.exporter=none"}, none},
		{"config unreadable", "127.0.0.1:7", []string{"codex"}, cfg("[otel\n")},
	} {
		if got := codexOTel(c.otlp, c.args, c.config); !slices.Equal(got, c.args) {
			t.Errorf("%s: args %q, want them unchanged", c.name, got)
		}
	}
	if got := codexOTel("127.0.0.1:7", []string{"codex", "-c"}, none); len(got) != 6 {
		t.Errorf("a trailing -c: %q", got)
	}
	if got := codexOTel("127.0.0.1:7", []string{"codex", "-c", "model=x"}, none); len(got) != 7 {
		t.Errorf("another -c override: %q", got)
	}
}
