package history

// The claude-code arms ask the History questions inside Claude Code itself (headless
// `claude -p`), with ahto registered as a user would register it, and without. They are
// two more arms of the same bench: the questions, the grader (plain git on the lake's
// mirrors) and the report are the existing ones. What is new is the billing guard: these
// arms run on a person's subscription, so the harness refuses anything that could turn a
// run into API usage, makes one trivial call first that the owner checks, runs tries one
// at a time, and stops at a rate or usage limit (atlas/studies/0009).

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/skills"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/internal/childenv"
	"github.com/inorbithr/ahto/src/internal/loopback"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/safego"
)

// The claude-code arms.
const (
	ClaudeCode     = "claude_code"      // Claude Code in a fresh checkout, no ahto
	ClaudeCodeAhto = "claude_code_ahto" // the same, with ahto's MCP and its skill registered
)

// ClaudeArms are the claude-code arms, in report order. They are not in Arms, so a plain
// `bench history run` never starts one.
var ClaudeArms = []string{ClaudeCode, ClaudeCodeAhto}

// DemoMCP is the public gateway the claude-code arms read by default: not on the machine
// that runs the bench.
const DemoMCP = "https://demo.ahto.dev/api/mcp"

// Notional labels every dollar figure of a claude-code arm: Claude Code prices tokens as
// if they were API usage, but a subscription run is not billed per token.
const Notional = "notional (subscription)"

var (
	// ErrLimit stops a run at a rate or usage limit (the five-hour or the weekly one).
	ErrLimit = errors.New("claude reported a rate or usage limit")
	// ErrKeySource stops a run whose stream-json init line says the model is reached with an
	// API key (or says nothing): that run would be API usage, not the subscription.
	ErrKeySource = errors.New("claude reports an API key source, not a subscription login")
	// ErrNotConfirmed refuses a full run before the owner confirmed the first call.
	ErrNotConfirmed = errors.New("the first call is not confirmed")
	// ErrNeedGo ends a run that only showed its estimate.
	ErrNeedGo = errors.New("nothing ran: add -go to start")
)

// credentialNames are the variables that can send a Claude Code run to an API account, a
// cloud provider or a token instead of the subscription login. Any ANTHROPIC_* variable is
// refused too (credentialPrefixes).
var credentialNames = []string{
	"CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
	"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_BEARER_TOKEN_BEDROCK", "AWS_PROFILE",
	"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_API_KEY", "CLOUD_ML_REGION",
}

var credentialPrefixes = []string{"ANTHROPIC_", "CLAUDE_CODE_USE_"}

// CheckEnv refuses an environment that holds an API or cloud credential: it names the
// variables, never their values. Empty values count as unset, as Claude Code reads them.
func CheckEnv(environ []string) error {
	var bad []string
	for _, kv := range environ {
		name, val, _ := strings.Cut(kv, "=")
		if val == "" {
			continue
		}
		up := strings.ToUpper(name)
		if slices.Contains(credentialNames, up) || slices.ContainsFunc(credentialPrefixes, func(p string) bool { return strings.HasPrefix(up, p) }) {
			bad = append(bad, name)
		}
	}
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	return fmt.Errorf("refusing to start: %s set in the environment; these arms use the subscription login only. "+
		"Unset them (they are not passed to claude either way)", strings.Join(bad, ", "))
}

// Login is what `claude auth status` says about the sign-in, names only: no address, no
// organisation.
type Login struct {
	LoggedIn bool   `json:"loggedIn"`
	Method   string `json:"authMethod"`
	Provider string `json:"apiProvider"`
	Plan     string `json:"subscriptionType"`
}

// Subscription says why the login is not a subscription account, or "" when it is.
func (l Login) Subscription() string {
	switch {
	case !l.LoggedIn:
		return "claude is not logged in; run `claude auth login` with a subscription account"
	case l.Method != "claude.ai":
		return fmt.Sprintf("claude is logged in by %q, not a claude.ai subscription", l.Method)
	case l.Provider != "" && l.Provider != "firstParty":
		return fmt.Sprintf("claude's provider is %q, not Anthropic's own", l.Provider)
	case l.Plan == "":
		return "claude's login names no subscription plan"
	}
	return ""
}

// parseLogin reads the JSON of `claude auth status`; the other fields are not read.
func parseLogin(b []byte) (Login, error) {
	var l Login
	if err := json.Unmarshal(b, &l); err != nil {
		return l, fmt.Errorf("cannot read `claude auth status` (%w); refusing, since the account is unknown", err)
	}
	return l, nil
}

// scrubbedEnv is the environment claude runs in here: ahto's childenv allow list and the
// config folder, so no credential of this shell reaches it.
func scrubbedEnv() []string {
	return slices.DeleteFunc(childenv.Build(os.Environ(), slices.Concat(childenv.Base, []string{"CLAUDE_CONFIG_DIR"})), func(kv string) bool {
		return slices.ContainsFunc(claudeDropEnv, func(n string) bool { return strings.HasPrefix(kv, n+"=") })
	})
}

// CheckLogin runs `claude auth status` (no model call) and refuses a login that is not a
// subscription account.
func CheckLogin(ctx context.Context, binary string) (Login, error) {
	path, err := exec.LookPath(binary)
	if err != nil {
		return Login{}, fmt.Errorf("%s is not installed or not on PATH", binary)
	}
	cmd := exec.CommandContext(ctx, path, "auth", "status") //nolint:gosec // the user's own claude, with fixed arguments
	cmd.Env = scrubbedEnv()
	out, err := cmd.Output()
	if len(out) == 0 && err != nil {
		return Login{}, fmt.Errorf("`claude auth status` failed: %w", err)
	}
	l, perr := parseLogin(out)
	if perr != nil {
		return l, perr
	}
	if why := l.Subscription(); why != "" {
		return l, errors.New(why)
	}
	return l, nil
}

// Preflight is every refusal that does not need a model call: the environment, then the login.
func Preflight(ctx context.Context, binary string) (Login, error) {
	if err := CheckEnv(os.Environ()); err != nil {
		return Login{}, err
	}
	return CheckLogin(ctx, binary)
}

// keySource is the only apiKeySource a subscription run reports. Claude Code's reference lists
// ANTHROPIC_API_KEY, apiKeyHelper and "/login managed key" as the API key sources it reports,
// and "none" for any other sign-in (checked 2026-12-07; user, project, org, temporary and
// oauth are kept there only for old code). Anything but "none" is refused.
const keySource = "none"

// keyGuard reads the apiKeySource of a try's init line as it arrives and cancels the try
// the moment it is not a subscription's.
type keyGuard struct {
	mu     sync.Mutex
	seen   bool
	source string
	cancel context.CancelFunc
}

// guardKey returns the run's context, the Task.OnInit hook and the check to run when it ends.
func guardKey(ctx context.Context) (context.Context, func(string), func() error, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	g := &keyGuard{cancel: cancel}
	onInit := func(src string) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.seen, g.source = true, src
		if src != keySource {
			g.cancel()
		}
	}
	check := func() error {
		g.mu.Lock()
		defer g.mu.Unlock()
		switch {
		case !g.seen:
			return fmt.Errorf("%w: the stream had no init line, so the key source is unknown", ErrKeySource)
		case g.source != keySource:
			return fmt.Errorf("%w: apiKeySource is %q", ErrKeySource, g.source)
		}
		return nil
	}
	return ctx, onInit, check, cancel
}

// limitWords are what Claude Code's error says at a rate or usage limit, and when the
// account has no subscription left to draw on (billing). Lower case.
var limitWords = []string{
	"usage limit", "rate limit", "rate_limit", "hit your limit", "limit reached", "weekly limit",
	"5-hour limit", "five-hour limit", "out of extra usage", "credit balance", "429",
}

// isLimit says whether an error message is a rate or usage limit.
func isLimit(msg string) bool {
	msg = strings.ToLower(msg)
	return slices.ContainsFunc(limitWords, func(w string) bool { return strings.Contains(msg, w) })
}

// ClaudeOptions is one claude-code bench run: RunOptions with the arms of ClaudeArms, and
// the billing guard's settings.
type ClaudeOptions struct {
	RunOptions
	Binary       string // the claude CLI (default claude)
	Marker       string // the file the owner's confirmation writes
	Go           bool   // start the full run; without it only the estimate shows
	LocalGateway bool   // allow an MCP URL on this machine (the bench runs beside its gateway)
}

// markerPaths are the confirmation marker and the first call's receipt beside it.
func markerPaths(marker string) (confirmed, called string) { return marker, marker + ".called" }

// DefaultMarker is where the confirmation lives: the user's config folder, so it holds for
// every run on this machine and never lands in a checkout.
func DefaultMarker() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "ahto", "claude-code-bench-confirmed")
}

type marker struct {
	At      time.Time `json:"at"`
	Note    string    `json:"note,omitempty"`
	Version string    `json:"claude_version,omitempty"`
}

// Confirm writes the marker the full run needs. It is its own command: it makes no model
// call, and refuses until a first call was made.
func Confirm(o ClaudeOptions, stdout io.Writer) error {
	confirmed, called := markerPaths(o.Marker)
	if _, err := os.Stat(called); err != nil {
		return errors.New("no first call yet: run `bench history claude-code -first-call` and check the Console")
	}
	b, _ := json.Marshal(marker{At: time.Now().UTC(), Note: "the owner checked the Console: the first call was not billed as API usage"})
	if err := os.MkdirAll(filepath.Dir(confirmed), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(confirmed, append(b, '\n'), 0o600); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "confirmed; the full run may start (%s)\n", confirmed)
	return nil
}

// checkMarker is the gate of the full run.
func checkMarker(marker string) error {
	confirmed, _ := markerPaths(marker)
	if _, err := os.Stat(confirmed); err != nil {
		return fmt.Errorf("%w: run `bench history claude-code -first-call`, check the Console shows no API usage for it, then `bench history claude-code -confirm`", ErrNotConfirmed)
	}
	return nil
}

// claudeAgentFor is the agent for one try, from the hook or the claude CLI.
func (o ClaudeOptions) claudeAgentFor(servers map[string]agent.MCPServer) (agent.Agent, error) {
	if o.NewAgent != nil {
		return o.NewAgent(servers)
	}
	f := o.RunOptions
	f.Claude.Binary = o.Binary
	return claudeAgents(f)(servers)
}

// FirstCall makes exactly one trivial `claude -p` call and stops, so the owner can check
// the Console that it was not billed as API usage. It refuses a second call.
func FirstCall(ctx context.Context, o ClaudeOptions, stdout io.Writer) error {
	_, called := markerPaths(o.Marker)
	if _, err := os.Stat(called); err == nil {
		return fmt.Errorf("the first call was already made (%s); check the Console, then run -confirm", called)
	}
	login, err := Preflight(ctx, o.Binary)
	if err != nil {
		return err
	}
	a, err := o.claudeAgentFor(nil)
	if err != nil {
		return err
	}
	// Written before the call: a call that fails half way may still have billed, so a
	// second one waits for a look at the Console too.
	if err := os.MkdirAll(filepath.Dir(called), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(called, []byte(time.Now().UTC().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		return err
	}
	start := time.Now()
	ctx, onInit, keyErr, cancel := guardKey(ctx)
	defer cancel()
	ch, err := a.Run(ctx, agent.Task{Prompt: "Reply with the single word: ok", Model: o.Model, Tools: []string{}, MaxTurns: 1, Isolated: true, OnInit: onInit, DropEnv: claudeDropEnv})
	if err != nil {
		return err
	}
	res, runErr := agent.Collect(ctx, ch)
	if err := keyErr(); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(stdout, "first call: login %s (%s), %.1fs, %d in / %d out tokens, %d turns, reply %q\n",
		login.Plan, login.Method, time.Since(start).Seconds(), res.Usage.InputTokens, res.Usage.OutputTokens, res.Usage.Turns, shorten(res.Text, 40))
	if runErr != nil {
		return runErr
	}
	_, _ = fmt.Fprintln(stdout, "Now check the Console: this call must not show as API usage. Then run `bench history claude-code -confirm`.")
	return nil
}

// Plan is what a full run would do.
type Plan struct {
	Runs, Done, Tasks int
	Arms              []string
	Seeds             int
}

// PlanRuns counts the claude -p runs: one per task, arm and try, minus those already in Out.
func PlanRuns(o ClaudeOptions, ts []Task) (Plan, error) {
	todo, err := todo(o.RunOptions, ts)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Tasks: len(ts), Arms: o.Arms, Seeds: o.Seeds}
	for _, arm := range o.Arms {
		p.Runs += todo[arm]
	}
	p.Done = len(ts)*o.Seeds*len(o.Arms) - p.Runs
	return p, nil
}

func (p Plan) String() string {
	return fmt.Sprintf("%d claude -p runs to do (%d tasks x %d tries x %d arms (%s), %d already done)",
		p.Runs, p.Tasks, p.Seeds, len(p.Arms), strings.Join(p.Arms, ", "), p.Done)
}

// checkArms accepts only the claude-code arms.
func checkClaudeArms(arms []string) error {
	if len(arms) == 0 {
		return errors.New("no arm given")
	}
	for _, a := range arms {
		if !contains(ClaudeArms, a) {
			return fmt.Errorf("unknown arm %q; the claude-code arms are %s", a, strings.Join(ClaudeArms, ", "))
		}
	}
	return nil
}

// checkGateway refuses an MCP URL on this machine (unless allowed) and reads the gateway's
// tools and which repositories it holds, so a run does not start against a gateway that
// lacks the questions' repositories. It returns the gateway's tools and which only read.
func checkGateway(ctx context.Context, o ClaudeOptions, ts []Task) ([]string, map[string]bool, error) {
	u, err := withParam(o.MCPURL, "tools", ahtoGroups, true)
	if err != nil {
		return nil, nil, err
	}
	if !o.LocalGateway && hostIsLocal(u) {
		return nil, nil, fmt.Errorf("the MCP URL %s is on this machine; use a gateway elsewhere (the public demo), or -local-gateway when the bench runs beside it", o.MCPURL)
	}
	names, ro, err := listTools(ctx, u)
	if err != nil {
		return nil, nil, fmt.Errorf("ahto's tools at %s: %w", o.MCPURL, err)
	}
	held, err := gatewayRepos(ctx, u)
	if err != nil {
		return nil, nil, err
	}
	var missing []string
	for _, t := range ts {
		for _, p := range t.Pins() {
			if !strings.Contains(held, p.Repo) && !slices.Contains(missing, p.Repo) {
				missing = append(missing, p.Repo)
			}
		}
	}
	if len(missing) > 0 {
		return nil, nil, fmt.Errorf("the gateway does not list %s", strings.Join(missing, ", "))
	}
	return names, ro, nil
}

func hostIsLocal(raw string) bool {
	i := strings.Index(raw, "://")
	if i < 0 {
		return true
	}
	host := raw[i+3:]
	host, _, _ = strings.Cut(host, "/")
	host = strings.TrimPrefix(host, "[")
	if j := strings.LastIndex(host, ":"); j > 0 && !strings.Contains(host[j:], "]") {
		host = host[:j]
	}
	return loopback.Host(strings.TrimSuffix(host, "]"))
}

// mcpTimeout bounds one mcpCall, so a hung gateway cannot hang the bench.
var mcpTimeout = 30 * time.Second

// mcpCall connects to the MCP endpoint, calls one tool, and answers the joined text of the
// reply and whether the tool called it an error. It is the one MCP caller of the bench.
func mcpCall(ctx context.Context, endpoint, tool string, args map[string]any) (string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
	defer cancel()
	// The SDK waits up to 5 s of its own to cancel and close against a server that never
	// answers, so the call runs detached and answers at ctx.Done() (issue 1376).
	res, err := safego.Bounded(ctx, "bench: mcp call", func() (*mcp.CallToolResult, error) {
		client := mcp.NewClient(&mcp.Implementation{Name: "bench-history", Version: "1"}, nil)
		cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint}, nil)
		if err != nil {
			return nil, err
		}
		defer func() { _ = cs.Close() }()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", tool, err)
		}
		return res, nil
	}, nil)
	if err != nil {
		return "", false, err
	}
	var b strings.Builder
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String(), res.IsError, nil
}

// gatewayRepos is the text of the gateway's source_list_repositories answer.
func gatewayRepos(ctx context.Context, endpoint string) (string, error) {
	text, _, err := mcpCall(ctx, endpoint, "source_list_repositories", map[string]any{})
	return text, err
}

// limitFile is the progress note a limit stop leaves beside Out.
func limitFile(out string) string { return out + ".stopped.json" }

type stopNote struct {
	At      time.Time `json:"at"`
	Task    string    `json:"task"`
	Arm     string    `json:"arm"`
	Seed    int       `json:"seed"`
	Done    int       `json:"done"`
	Total   int       `json:"total"`
	Message string    `json:"message"`
}

// RunClaudeCode runs the claude-code arms: every refusal first, then the tries one at a
// time, each result appended to o.Out as it finishes. A rerun skips the tries in Out.
func RunClaudeCode(ctx context.Context, o ClaudeOptions, ts []Task, stdout, stderr io.Writer) error {
	if err := checkClaudeArms(o.Arms); err != nil {
		return err
	}
	if len(ts) == 0 {
		return errors.New("no tasks selected")
	}
	if hasFix(ts) {
		// This path runs the agent in the shared clones and runs git on them afterwards, on the
		// host and unconfined; it has no prefetch, no grader view and no bench-home check. A fix
		// task goes through `bench history run` (RFC 0031, issue 1355).
		return errors.New("fix tasks are not run by claude-code: use `bench history run`, whose fix path has the account check, the confined grader and a clone per run")
	}
	if o.Binary == "" {
		o.Binary = "claude"
	}
	plan, err := PlanRuns(o, ts)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(stdout, plan)
	if !o.Go {
		return ErrNeedGo
	}
	if err := checkMarker(o.Marker); err != nil {
		return err
	}
	if _, err := Preflight(ctx, o.Binary); err != nil {
		return err
	}
	tools, readOnly, err := checkGateway(ctx, o, ts)
	if err != nil {
		return err
	}
	truths, err := Truths(ctx, o.Lake, ts)
	if err != nil {
		return err
	}
	lakeAbs, err := filepath.Abs(o.Lake)
	if err != nil {
		return err
	}
	work := o.Work
	if work == "" {
		if work, err = os.MkdirTemp("", "history-claude-code-*"); err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(work) }()
	} else if work, err = filepath.Abs(work); err != nil {
		return err
	}
	old, err := ReadRecords(o.Out)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	done := map[string]bool{}
	for _, r := range old {
		done[r.key()] = true
	}
	out, err := openResults(o.Out, ts)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()

	b := &bench{f: o.RunOptions, stderr: stderr, truths: truths, lakeAbs: lakeAbs, ahtoTools: tools, readOnly: readOnly, guarded: true}
	b.f.Work = work
	if err := b.setupGrader(ctx, ts); err != nil {
		return err
	}
	if err := b.setupBenchHome(ts); err != nil {
		return err
	}
	if sh, err := exec.LookPath("bash"); err == nil { // as Run: Bash without the user's aliases
		_ = os.Setenv("SHELL", sh)
	}
	ahtoURL, _ := withParam(o.MCPURL, "tools", ahtoGroups, true)

	// Seed by seed, the arms of a task next to each other, one try at a time.
	failures, wrote, total := 0, 0, plan.Runs
	for seed := 1; seed <= o.Seeds; seed++ {
		for _, t := range ts {
			for _, arm := range o.Arms {
				if done[Record{Task: t.ID, Arm: arm, Seed: seed}.key()] {
					continue
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				rec, err := b.try(ctx, o, work, ahtoURL, t, arm, seed)
				switch {
				case errors.Is(err, ErrLimit), errors.Is(err, ErrKeySource):
					note, _ := json.Marshal(stopNote{At: time.Now().UTC(), Task: t.ID, Arm: arm, Seed: seed, Done: wrote, Total: total, Message: shorten(err.Error(), 300)})
					_ = os.WriteFile(limitFile(o.Out), append(note, '\n'), 0o644) //nolint:gosec // progress to share, not secrets
					why := "stopped at a limit; rerun the same command after the limit resets"
					if errors.Is(err, ErrKeySource) {
						why = "stopped: the try was not on the subscription login; fix that before any rerun"
					}
					_, _ = fmt.Fprintf(stderr, "%s: %d of %d tries done in %s; next is %s %s try %d.\n", why, wrote, total, o.Out, t.ID, arm, seed)
					return err
				case errors.Is(err, errDirty):
					line, _ := json.Marshal(rec)
					_, _ = out.Write(append(line, '\n'))
					return err
				case err != nil:
					failures++
					_, _ = fmt.Fprintf(stderr, "%s: not recorded: %v\n", rec.key(), err)
					if failures >= 3 {
						return errors.New("three tries in a row failed before the model answered; stopping")
					}
					continue
				}
				failures = 0
				line, _ := json.Marshal(rec)
				if _, err := out.Write(append(line, '\n')); err != nil {
					return err
				}
				wrote++
				if !o.Quiet {
					_, _ = fmt.Fprintln(stdout, TryLine(rec))
				}
			}
		}
	}
	_, _ = fmt.Fprintf(stderr, "%d tries recorded in %s\n", wrote, o.Out)
	return nil
}

// TryLine is one try's line: turns, tool calls by tool, tokens, time and the notional price.
func TryLine(r Record) string {
	var calls []string
	for _, n := range slices.Sorted(maps.Keys(r.Tools)) {
		calls = append(calls, fmt.Sprintf("%s:%d", n, r.Tools[n]))
	}
	return fmt.Sprintf("%-30s %-17s try %d  pass=%-5t %5.0fs %2d turns %2d calls [%s] in %d out %d cached %d  %s $%.3f",
		r.Task, r.Arm, r.Seed, r.Pass, r.Seconds, r.Usage.Turns, r.Calls, strings.Join(calls, " "),
		r.Usage.InputTokens, r.Usage.OutputTokens, r.Usage.CachedTokens, Notional, r.Usage.CostUSD)
}

// projectSettings are the files of a checkout that could run a command or change the
// model's credential: a try is refused when the pinned commit carries one.
var projectSettings = []string{".claude/settings.json", ".claude/settings.local.json"}

// try is one try in a fresh scratch checkout at the pin, removed after it.
func (b *bench) try(ctx context.Context, o ClaudeOptions, work, ahtoURL string, t Task, arm string, seed int) (Record, error) {
	rec := Record{Task: t.ID, Family: t.Family, Arm: arm, Seed: seed, Model: b.f.Model, At: time.Now().UTC()}
	dir, err := os.MkdirTemp(work, "try-")
	if err != nil {
		return rec, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	b.clones, err = makeClones(ctx, RunOptions{Lake: b.f.Lake, Work: dir}, []Task{t}, b.stderr)
	if err != nil {
		return rec, err
	}
	if b.crossDirs, err = linkClones(dir, []Task{t}, b.clones); err != nil {
		return rec, err
	}
	for _, c := range b.clones {
		for _, f := range projectSettings {
			if _, err := os.Stat(filepath.Join(c, f)); err == nil {
				return rec, fmt.Errorf("%w: the checkout carries %s, which could run commands; not run", errDirty, f)
			}
		}
	}
	at := agent.Task{Prompt: t.Prompt(), Model: b.f.Model, MaxTurns: b.f.MaxTurns, ProjectOnly: true}
	b.files(&at, t)
	// Claude Code's own tool set; what is not allowed here is refused (the web too: the
	// repositories are public and the answers must come from the checkout or from ahto).
	at.Tools = nil
	at.Deny = append(at.Deny, "WebFetch", "WebSearch")
	var servers map[string]agent.MCPServer
	var allow []string // checkClone lines to leave alone: none for the plain arm
	if arm == ClaudeCodeAhto {
		u := ahtoURL
		if len(t.Pins()) == 1 { // a gateway's ids are its own: name the repository
			if u, err = withParam(ahtoURL, "repo", t.Repo, false); err != nil {
				return rec, err
			}
		}
		servers = map[string]agent.MCPServer{"ahto": {URL: u}}
		at.Allow = append(at.Allow, "mcp__ahto")
		at.Deny = append(at.Deny, b.ahtoDenied()...)
		// What `ahto setup` puts in a project: the ahto-mcp skill, kept out of git's view.
		if _, err := skills.Write(filepath.Join(at.Dir, ".claude", "skills")); err != nil {
			return rec, err
		}
		for _, c := range b.clones {
			ex := filepath.Join(c, ".git", "info", "exclude")
			if err := os.MkdirAll(filepath.Dir(ex), 0o750); err != nil {
				return rec, err
			}
			f, err := os.OpenFile(ex, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644) //nolint:gosec // git's own exclude file
			if err != nil {
				return rec, err
			}
			_, err = f.WriteString(".claude/\n")
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return rec, err
			}
		}
		allow = []string{"!! .claude/"}
	}
	a, err := o.claudeAgentFor(servers)
	if err != nil {
		return rec, err
	}
	check := func() error {
		for _, p := range t.Pins() {
			if err := checkClone(ctx, b.clones[p.RepoID], p.Commit, allow...); err != nil {
				return err
			}
		}
		return nil
	}
	return b.execute(ctx, rec, t, at, a, check)
}

// cmdClaudeCode is `bench history claude-code`.
func cmdClaudeCode(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("claude-code", flag.ContinueOnError)
	var o ClaudeOptions
	var arms, only, tasks string
	var first, confirm bool
	fs.BoolVar(&first, "first-call", false, "make exactly one trivial claude -p call and stop, to check the Console")
	fs.BoolVar(&confirm, "confirm", false, "record that the first call was checked in the Console (no model call)")
	fs.BoolVar(&o.Go, "go", false, "start the full run (without it only the estimate shows)")
	fs.BoolVar(&o.LocalGateway, "local-gateway", false, "allow an MCP URL on this machine")
	fs.StringVar(&o.Marker, "marker", DefaultMarker(), "the confirmation marker")
	fs.StringVar(&o.Binary, "claude", "claude", "the claude CLI")
	fs.StringVar(&o.Lake, "lake", lakedir.Default(), "the lake, for the pinned checkouts and the truths")
	fs.StringVar(&o.MCPURL, "mcp", DemoMCP, "ahto's MCP over streamable HTTP, not on this machine")
	fs.StringVar(&arms, "arms", strings.Join(ClaudeArms, ","), "the arms")
	fs.IntVar(&o.Seeds, "seeds", 3, "tries per question and arm")
	fs.StringVar(&only, "only", "", "task ids or families to run")
	fs.StringVar(&o.Model, "model", agent.ClaudeSonnet, "the claude model, a full id")
	fs.IntVar(&o.MaxTurns, "max-turns", 25, "tool rounds per try")
	fs.DurationVar(&o.Timeout, "timeout", 10*time.Minute, "per try")
	fs.StringVar(&o.BenchHome, "bench-home", "", "fix tasks: the folder that is this user's whole home; refused unless $HOME and the account's home are under it and hold no credential folder (see bench history run -h)")
	fs.StringVar(&o.Work, "work", "", "where the scratch checkouts go (default a temporary folder)")
	fs.StringVar(&o.Out, "out", "claude-code-runs.jsonl", "the JSON lines; tries already in it are skipped")
	fs.StringVar(&tasks, "tasks", "", "the tasks (default the embedded set)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	o.Arms = splitList(arms)
	switch {
	case first && confirm:
		return errors.New("-first-call and -confirm are two commands: run them one after the other")
	case confirm:
		return Confirm(o, stdout)
	case first:
		return FirstCall(ctx, o, stdout)
	}
	ts, err := LoadTasks(tasks)
	if err != nil {
		return err
	}
	if ts = selectTasks(ts, splitList(only)); len(ts) == 0 {
		return errors.New("no tasks selected")
	}
	if !o.Go { // the estimate needs no lake and no gateway
		if err := checkClaudeArms(o.Arms); err != nil {
			return err
		}
		plan, err := PlanRuns(o, ts)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout, plan)
		_, _ = fmt.Fprintln(stdout, "nothing ran. Steps: -first-call, check the Console, -confirm, then this command with -go.")
		return nil
	}
	return RunClaudeCode(ctx, o, ts, stdout, stderr)
}
