package history

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/src/bench/history/historytest"
)

// cleanEnv unsets, for the test, every variable the billing guard would refuse, so a
// developer's own shell does not decide the result.
func cleanEnv(t *testing.T) {
	t.Helper()
	// A claude on PATH that fails the test: no test may reach the real CLI.
	shim := t.TempDir()
	script := "#!/bin/sh\necho called > '" + filepath.Join(shim, "called") + "'\nexit 1\n"
	if err := os.WriteFile(filepath.Join(shim, "claude"), []byte(script), 0o755); err != nil { //nolint:gosec // a test script
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Cleanup(func() {
		if _, err := os.Stat(filepath.Join(shim, "called")); err == nil {
			t.Error("the test reached the real claude on PATH")
		}
	})
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if CheckEnv([]string{kv}) != nil {
			t.Setenv(name, "")
		}
	}
}

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// fakeClaude is a shell script standing in for the claude CLI: `auth status` prints
// login.json; any other call is logged to calls.log (its arguments, the working folder's
// skills and the credential-looking variables it saw) and answers reply-N.jsonl for its
// Nth call. No model, no network.
type fakeClaude struct {
	dir, bin string
}

func newFake(t *testing.T, login string) *fakeClaude {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake claude is a shell script")
	}
	dir := t.TempDir()
	script := `#!/bin/bash
d=$(dirname "$0")
if [ "$1" = auth ]; then cat "$d/login.json"; exit 0; fi
cat >/dev/null
echo "args: $*" >> "$d/calls.log"
echo "skills: $(ls .claude/skills 2>&1 | tr '\n' ' ')" >> "$d/calls.log"
echo "env: $(env | cut -d= -f1 | grep -E 'TOKEN|KEY|ANTHROPIC|AWS' | tr '\n' ' ')" >> "$d/calls.log"
n=$(grep -c '^args:' "$d/calls.log")
cat "$d/reply-$n.jsonl" 2>/dev/null || { echo '{"type":"result","is_error":true,"result":"no reply file"}'; exit 1; }
`
	f := &fakeClaude{dir: dir, bin: filepath.Join(dir, "claude")}
	if err := os.WriteFile(f.bin, []byte(script), 0o755); err != nil { //nolint:gosec // a test script
		t.Fatal(err)
	}
	f.write(t, "login.json", login)
	return f
}

func (f *fakeClaude) write(t *testing.T, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(body), 0o644); err != nil { //nolint:gosec // a test file
		t.Fatal(err)
	}
}

// calls are the `claude -p` calls made so far.
func (f *fakeClaude) calls(t *testing.T) []string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "args: ") {
			out = append(out, l)
		}
	}
	return out
}

func (f *fakeClaude) log(t *testing.T) string {
	b, _ := os.ReadFile(filepath.Join(f.dir, "calls.log"))
	return string(b)
}

func TestCheckEnvRefusesCredentials(t *testing.T) {
	if err := CheckEnv([]string{"PATH=/bin", "HOME=/h", "ANTHROPIC_API_KEY="}); err != nil {
		t.Errorf("an empty variable counts as unset: %v", err)
	}
	for _, name := range []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX",
		"CLAUDE_CODE_OAUTH_TOKEN", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_BEARER_TOKEN_BEDROCK", "GOOGLE_APPLICATION_CREDENTIALS",
	} {
		err := CheckEnv([]string{"PATH=/bin", name + "=sk-secret-value"})
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s is set: %v", name, err)
			continue
		}
		if strings.Contains(err.Error(), "sk-secret-value") {
			t.Errorf("the refusal for %s shows the value: %v", name, err)
		}
	}
	err := CheckEnv([]string{"ANTHROPIC_API_KEY=a", "AWS_PROFILE=p"})
	if err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY, AWS_PROFILE") {
		t.Errorf("the refusal names every variable, sorted: %v", err)
	}
}

func TestLoginMustBeASubscription(t *testing.T) {
	cleanEnv(t)
	ctx := context.Background()
	ok := newFake(t, fixture(t, "auth_subscription.json"))
	l, err := CheckLogin(ctx, ok.bin)
	if err != nil || l.Plan != "max" || l.Method != "claude.ai" {
		t.Fatalf("a subscription login: %+v, %v", l, err)
	}
	for name, body := range map[string]string{
		"an API key login":  fixture(t, "auth_api.json"),
		"logged out":        `{"loggedIn":false}`,
		"no plan named":     `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"firstParty"}`,
		"a cloud provider":  `{"loggedIn":true,"authMethod":"claude.ai","apiProvider":"bedrock","subscriptionType":"pro"}`,
		"output not JSON":   `Not logged in`,
		"an empty answer":   ``,
		"a different shape": `[]`,
	} {
		bad := newFake(t, body)
		if _, err := CheckLogin(ctx, bad.bin); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := CheckLogin(ctx, "claude-that-is-not-installed"); err == nil {
		t.Error("a missing claude was accepted")
	}
}

// task setup shared by the run tests: two questions on a sample repository, a lake, a
// gateway that lists the repository, and the answers a model would give.
type runFixture struct {
	ts      []Task
	lake    string
	mcp     string
	replies []string // the correct reply of each task
}

func newRunFixture(t *testing.T) runFixture {
	t.Helper()
	ctx := context.Background()
	r, pin := historytest.Sample(t)
	lake := t.TempDir()
	id := "0a0b0c0d-0000-7000-8000-000000000001"
	r.Mirror(lake, id)
	ts, err := MakeTasks(ctx, lake, Pin{Repo: "local/sample", ID: id, Commit: pin, Share: 3, Security: 3, Lenient: true}, DefaultSeed)
	if err != nil || len(ts) < 2 {
		t.Fatalf("tasks: %v %d", err, len(ts))
	}
	ts = ts[:2]
	by := answers(ctx, t, lake, ts, nil)
	s := mcp.NewServer(&mcp.Implementation{Name: "ahto", Version: "test"}, nil)
	for _, n := range profile {
		s.AddTool(&mcp.Tool{Name: n, InputSchema: map[string]any{"type": "object"}, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "local/sample"}}}, nil
			})
	}
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	t.Cleanup(srv.Close)
	f := runFixture{ts: ts, lake: lake, mcp: srv.URL}
	for _, task := range ts {
		f.replies = append(f.replies, strings.ReplaceAll(by(task.Prompt()), `"`, `\"`))
	}
	return f
}

func (f runFixture) options(t *testing.T, c *fakeClaude, arms ...string) ClaudeOptions {
	t.Helper()
	o := ClaudeOptions{Binary: c.bin, Marker: filepath.Join(t.TempDir(), "confirmed"), Go: true, LocalGateway: true}
	o.Lake, o.MCPURL, o.Arms, o.Seeds, o.Model, o.MaxTurns, o.Quiet = f.lake, f.mcp, arms, 1, "sonnet", 5, true
	o.Out = filepath.Join(t.TempDir(), "runs.jsonl")
	return o
}

// reply writes the fake's answer for its nth call: the sample stream with the reply filled in.
func (f runFixture) reply(t *testing.T, c *fakeClaude, n, task int) {
	t.Helper()
	c.write(t, fmt.Sprintf("reply-%d.jsonl", n), strings.ReplaceAll(fixture(t, "claude_stream_sample.jsonl"), "__REPLY__", f.replies[task]))
}

func confirm(t *testing.T, o ClaudeOptions) {
	t.Helper()
	_, called := markerPaths(o.Marker)
	if err := os.WriteFile(called, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Confirm(o, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
}

func TestRefusesWithCredentialInEnvironment(t *testing.T) {
	cleanEnv(t)
	f := newRunFixture(t)
	c := newFake(t, fixture(t, "auth_subscription.json"))
	o := f.options(t, c, ClaudeCode)
	confirm(t, o)
	t.Setenv("ANTHROPIC_API_KEY", "sk-test-secret")
	var out bytes.Buffer
	err := RunClaudeCode(context.Background(), o, f.ts, &out, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "ANTHROPIC_API_KEY") || strings.Contains(err.Error(), "sk-test-secret") {
		t.Fatalf("a run with an API key in the environment: %v", err)
	}
	if err := FirstCall(context.Background(), o, &out); err == nil {
		t.Error("the first call ran with an API key in the environment")
	}
	if n := len(c.calls(t)); n != 0 {
		t.Errorf("claude was called %d times", n)
	}
}

func TestMarkerGateAndFirstCall(t *testing.T) {
	cleanEnv(t)
	ctx := context.Background()
	f := newRunFixture(t)
	c := newFake(t, fixture(t, "auth_subscription.json"))
	o := f.options(t, c, ClaudeCode)
	var out bytes.Buffer

	// No marker: the full run stops before any call, and says what to do.
	if err := RunClaudeCode(ctx, o, f.ts, &out, &out); !errors.Is(err, ErrNotConfirmed) {
		t.Fatalf("full run without the marker: %v", err)
	}
	// Confirming before a first call is refused.
	if err := Confirm(o, &out); err == nil {
		t.Fatal("confirmed before any first call")
	}
	// The first call: exactly one call, with no tools and one turn.
	c.write(t, "reply-1.jsonl", strings.ReplaceAll(fixture(t, "claude_stream_sample.jsonl"), "__REPLY__", "ok"))
	if err := FirstCall(ctx, o, &out); err != nil {
		t.Fatalf("first call: %v\n%s", err, out.String())
	}
	calls := c.calls(t)
	if len(calls) != 1 || !strings.Contains(calls[0], "--max-turns 1") || !strings.Contains(calls[0], "--tools ") || !strings.Contains(calls[0], "--setting-sources ") {
		t.Fatalf("the first call: %q", calls)
	}
	if !strings.Contains(out.String(), "-confirm") || !strings.Contains(out.String(), "Console") {
		t.Errorf("the first call does not say what to check:\n%s", out.String())
	}
	// A second first call is refused; the marker is still missing.
	if err := FirstCall(ctx, o, &out); err == nil || len(c.calls(t)) != 1 {
		t.Errorf("a second first call: %v, %d calls", err, len(c.calls(t)))
	}
	if err := RunClaudeCode(ctx, o, f.ts, &out, &out); !errors.Is(err, ErrNotConfirmed) {
		t.Fatalf("full run after the call but before the confirmation: %v", err)
	}
	// The explicit command writes the marker; only then does the run go.
	if err := Confirm(o, &out); err != nil {
		t.Fatal(err)
	}
	f.reply(t, c, 2, 0)
	f.reply(t, c, 3, 1)
	if err := RunClaudeCode(ctx, o, f.ts, &out, &out); err != nil {
		t.Fatalf("run after the confirmation: %v\n%s", err, out.String())
	}
	if n := len(c.calls(t)); n != 3 {
		t.Errorf("calls: %d, want the first call and two tries", n)
	}
}

func TestEstimateAndNeedGo(t *testing.T) {
	cleanEnv(t)
	f := newRunFixture(t)
	c := newFake(t, fixture(t, "auth_subscription.json"))
	o := f.options(t, c, ClaudeCode, ClaudeCodeAhto)
	o.Seeds = 3
	p, err := PlanRuns(o, f.ts)
	if err != nil || p.Runs != 2*3*2 || p.Done != 0 {
		t.Fatalf("plan: %+v, %v", p, err)
	}
	if want := "12 claude -p runs to do (2 tasks x 3 tries x 2 arms"; !strings.Contains(p.String(), want) {
		t.Errorf("the plan reads %q, want %q", p, want)
	}
	// Without -go nothing runs, not even the login check, and the estimate prints.
	o.Go = false
	var out bytes.Buffer
	if err := RunClaudeCode(context.Background(), o, f.ts, &out, &out); !errors.Is(err, ErrNeedGo) || !strings.Contains(out.String(), "12 claude -p runs") {
		t.Fatalf("without -go: %v\n%s", err, out.String())
	}
	if c.log(t) != "" {
		t.Errorf("claude was called without -go:\n%s", c.log(t))
	}
	if err := checkClaudeArms([]string{FilesGit}); err == nil {
		t.Error("a plain arm was accepted by the claude-code run")
	}
	if err := CheckArms([]string{ClaudeCode}); err == nil || !strings.Contains(err.Error(), "claude-code") {
		t.Errorf("bench run accepted a claude-code arm: %v", err)
	}
}

func TestGatewayMustNotBeLocal(t *testing.T) {
	cleanEnv(t)
	f := newRunFixture(t)
	c := newFake(t, fixture(t, "auth_subscription.json"))
	o := f.options(t, c, ClaudeCodeAhto)
	confirm(t, o)
	o.LocalGateway = false
	err := RunClaudeCode(context.Background(), o, f.ts, &bytes.Buffer{}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "on this machine") || len(c.calls(t)) != 0 {
		t.Fatalf("a loopback gateway: %v", err)
	}
	for u, want := range map[string]bool{
		"https://demo.ahto.dev/api/mcp": false, "http://127.0.0.1:9090/mcp": true,
		"http://localhost:8080/mcp": true, "http://[::1]:9090/mcp": true,
	} {
		if hostIsLocal(u) != want {
			t.Errorf("hostIsLocal(%s) = %t", u, !want)
		}
	}
}

// TestTriesParseResumeAndLimit runs both arms on two questions: the sample stream is parsed
// into turns, tool calls by tool and tokens; a limit stops the run, keeps what finished and
// says where it stopped; a rerun skips the finished tries.
func TestTriesParseResumeAndLimit(t *testing.T) {
	cleanEnv(t)
	t.Setenv("MY_TEST_API_KEY", "must-not-leak") // not on the refusal list, and the child must not see it either
	ctx := context.Background()
	f := newRunFixture(t)
	c := newFake(t, fixture(t, "auth_subscription.json"))
	o := f.options(t, c, ClaudeCode, ClaudeCodeAhto)
	confirm(t, o)
	// Order: task 1 plain, task 1 ahto, then task 2 plain hits the limit.
	f.reply(t, c, 1, 0)
	f.reply(t, c, 2, 0)
	c.write(t, "reply-3.jsonl", fixture(t, "claude_stream_limit.jsonl"))
	var out, errw bytes.Buffer
	err := RunClaudeCode(ctx, o, f.ts, &out, &errw)
	if !errors.Is(err, ErrLimit) {
		t.Fatalf("a limit: %v\n%s", err, errw.String())
	}
	if !strings.Contains(errw.String(), "2 of 4 tries done") || !strings.Contains(errw.String(), f.ts[1].ID) {
		t.Errorf("the stop does not say where it stopped:\n%s", errw.String())
	}
	if b, _ := os.ReadFile(limitFile(o.Out)); !strings.Contains(string(b), f.ts[1].ID) {
		t.Errorf("no progress note: %q", b)
	}
	recs, err := ReadRecords(o.Out)
	if err != nil || len(recs) != 2 {
		t.Fatalf("records after the limit: %d, %v", len(recs), err)
	}
	// The sample stream, parsed: turns, tools by name, tokens, a refused call, a pass.
	r := recs[0]
	if r.Arm != ClaudeCode || !r.Pass || r.Usage.Turns != 4 || r.Calls != 3 || r.Refused != 1 ||
		r.Tools["Bash"] != 2 || r.Tools["mcp__ahto__source_list_history"] != 1 ||
		r.Usage.InputTokens != 4200 || r.Usage.OutputTokens != 350 || r.Usage.CachedTokens != 9000 || r.Usage.CostUSD != 0.0841 {
		t.Errorf("parsed try: %+v", r)
	}
	line := TryLine(r)
	for _, w := range []string{"4 turns", "3 calls", "Bash:2", "mcp__ahto__source_list_history:1", "in 4200", "out 350", Notional} {
		if !strings.Contains(line, w) {
			t.Errorf("the try line lacks %q: %s", w, line)
		}
	}
	// What each arm was given.
	calls := f.calls(t, c)
	plain, ahto := calls[0], calls[1]
	if strings.Contains(plain, "--mcp-config") || strings.Contains(plain, "skills: ahto-mcp") {
		t.Errorf("the plain arm has ahto:\n%s", plain)
	}
	if !strings.Contains(ahto, "--mcp-config") || !strings.Contains(ahto, "repo=local%2Fsample") || !strings.Contains(ahto, "skills: ahto-mcp") {
		t.Errorf("the ahto arm lacks its MCP or skill:\n%s", ahto)
	}
	for _, a := range []string{plain, ahto} {
		for _, w := range []string{"--setting-sources project", "WebFetch", "--strict-mcp-config", "-p "} {
			if !strings.Contains(a, w) {
				t.Errorf("claude was called without %q:\n%s", w, a)
			}
		}
		if strings.Contains(a, "MY_TEST_API_KEY") {
			t.Errorf("a credential-looking variable reached claude:\n%s", a)
		}
	}
	if !strings.Contains(c.log(t), "env: \n") {
		t.Errorf("claude saw credential-looking variables:\n%s", c.log(t))
	}

	// Resume: the finished tries are not run again. Only the two left are.
	f.reply(t, c, 4, 1)
	f.reply(t, c, 5, 1)
	if err := RunClaudeCode(ctx, o, f.ts, &out, &errw); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if n := len(c.calls(t)); n != 5 {
		t.Errorf("calls after the resume: %d, want 5 (3 before the stop, the limit among them, then the 2 left)", n)
	}
	recs, _ = ReadRecords(o.Out)
	if len(recs) != 4 {
		t.Fatalf("records after the resume: %d", len(recs))
	}
	seen := map[string]int{}
	for _, r := range recs {
		seen[r.key()]++
	}
	for k, n := range seen {
		if n != 1 {
			t.Errorf("%s recorded %d times", k, n)
		}
	}
	// A third run has nothing to do and makes no call.
	if err := RunClaudeCode(ctx, o, f.ts, &out, &errw); err != nil || len(c.calls(t)) != 5 {
		t.Errorf("a finished run ran again: %v, %d calls", err, len(c.calls(t)))
	}
}

func (f runFixture) calls(t *testing.T, c *fakeClaude) []string {
	t.Helper()
	parts := strings.Split(c.log(t), "args: ")
	var out []string
	for _, p := range parts[1:] {
		out = append(out, "args: "+p)
	}
	return out
}

func TestLimitMessages(t *testing.T) {
	for _, m := range []string{
		"claude: Claude AI usage limit reached|1770000000", "You've hit your limit · resets 3pm", "5-hour limit reached",
		"weekly limit reached", "API Error: 429 rate_limit_error", "Credit balance is too low",
	} {
		if !isLimit(m) {
			t.Errorf("%q is a limit", m)
		}
	}
	for _, m := range []string{"agent: timed out after 10m0s", "claude: the run failed", "network unreachable"} {
		if isLimit(m) {
			t.Errorf("%q is not a limit", m)
		}
	}
}

func TestReportLabelsNotionalDollars(t *testing.T) {
	recs := []Record{{Task: "a", Family: Ownership, Arm: ClaudeCode, Seed: 1, Pass: true}, {Task: "a", Family: Ownership, Arm: ClaudeCodeAhto, Seed: 1, Pass: true}, {Task: "a", Family: Ownership, Arm: FilesGit, Seed: 1}}
	r := summarize(recs)
	if got := strings.Join(r.arms, ","); got != "files_git,claude_code,claude_code_ahto" {
		t.Errorf("arm order %s", got)
	}
	if n := notionalNote(r.arms); !strings.Contains(n, Notional) || strings.Contains(n, FilesGit) {
		t.Errorf("note %q", n)
	}
	if usdNote(FilesGit) != "" || usdNote(ClaudeCode) != Notional {
		t.Error("usd notes")
	}
}

// A stream whose init line names an API key source, or none at all, stops the whole run and
// the first call, records nothing and writes the stop file.
func TestKeySourceStopsTheRun(t *testing.T) {
	cleanEnv(t)
	ctx := context.Background()
	for name, fix := range map[string]string{"an API key": "claude_stream_apikey.jsonl", "no init line": "claude_stream_noinit.jsonl"} {
		t.Run(name, func(t *testing.T) {
			f := newRunFixture(t)
			c := newFake(t, fixture(t, "auth_subscription.json"))
			o := f.options(t, c, ClaudeCode, ClaudeCodeAhto)
			confirm(t, o)
			c.write(t, "reply-1.jsonl", strings.ReplaceAll(fixture(t, fix), "__REPLY__", f.replies[0]))
			f.reply(t, c, 2, 0)
			var errw bytes.Buffer
			err := RunClaudeCode(ctx, o, f.ts, &bytes.Buffer{}, &errw)
			if !errors.Is(err, ErrKeySource) {
				t.Fatalf("run: %v", err)
			}
			if n := len(c.calls(t)); n != 1 {
				t.Errorf("the run went on after the key source: %d calls", n)
			}
			if recs, _ := ReadRecords(o.Out); len(recs) != 0 {
				t.Errorf("a try on an API key was recorded: %+v", recs)
			}
			if b, _ := os.ReadFile(limitFile(o.Out)); !strings.Contains(string(b), f.ts[0].ID) {
				t.Errorf("no stop file: %q", b)
			}
			if !strings.Contains(errw.String(), "not on the subscription login") {
				t.Errorf("the stop does not say why:\n%s", errw.String())
			}
			// The first call checks the same.
			c2 := newFake(t, fixture(t, "auth_subscription.json"))
			c2.write(t, "reply-1.jsonl", strings.ReplaceAll(fixture(t, fix), "__REPLY__", "ok"))
			o2 := f.options(t, c2, ClaudeCode)
			if err := FirstCall(ctx, o2, &bytes.Buffer{}); !errors.Is(err, ErrKeySource) {
				t.Errorf("first call: %v", err)
			}
		})
	}
	if !strings.Contains(fixture(t, "claude_stream_apikey.jsonl"), `"apiKeySource":"ANTHROPIC_API_KEY"`) {
		t.Error("the fixture does not name an API key")
	}
}
