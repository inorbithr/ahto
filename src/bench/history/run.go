package history

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/protocol"
)

// Arms of the bench.
const (
	FilesGit     = "files_git"      // a clean clone at the pin, and read-only git in a shell
	FilesGitAhto = "files_git_ahto" // the same, and ahto's read-only tools
	AhtoOnly     = "ahto_only"      // ahto's read-only tools, and nothing else
)

// Arms in report order.
var Arms = []string{FilesGit, FilesGitAhto, AhtoOnly}

// profile is the ahto tools both ahto arms must find served: the few every history question
// can be answered with. The arms get every read-only tool beside them (ahtoDenied refuses only the writers): an
// arm that lacks source_search or source_list_authors falls back to many git calls.
var profile = []string{
	"source_list_repositories", "source_run_query", "source_get_blame",
	"source_list_history", "source_get_file", "function_call",
}

// claudeDropEnv are the variables of the allow list (childenv.Base, agent.claude env) that a
// bench run's claude does not get: the ssh agent (a way to act as the user elsewhere), a token
// from `claude setup-token` (the arms use the CLI's own login), and the user's runtime folder
// (the session bus, the gpg and keyring sockets live there). Dropping the variable removes the
// pointer, not the folder: the CLI can still open /run/user/<uid> by path, which is one more
// reason the bench user must be an account made for it (benchhome.go).
var claudeDropEnv = []string{"SSH_AUTH_SOCK", "CLAUDE_CODE_OAUTH_TOKEN", "XDG_RUNTIME_DIR"}

// filesTools are the plain git arms' tools. Bash runs in Claude Code's sandbox: it writes
// only to the clone and the temp folder, reaches no network and cannot leave the sandbox,
// so pipes, xargs and awk work as they do for any sandboxed user. Bash is allowed outright
// too: the sandbox alone still refuses a command with a shell variable, such as a loop
// over the repositories ("a variable in this command can't be checked"), which a person
// at a shell would run.
var filesTools = []string{"Bash", "Read", "Grep", "Glob"}

// ahtoGroups is the view the ahto arms' MCP lists (?tools=, protocol/mcpviews.go): core,
// the tools agents call, every profile tool among them, with the short instructions.
const ahtoGroups = "core"

// ahtoSystem is what the ahto-only arm is told on top of ahto's own MCP instructions:
// nothing, so the arm measures what the product says of itself.
const ahtoSystem = ""

// bothSystem tells the arm with git and ahto which to reach for first, so the model does not
// walk history with git log one commit at a time.
const bothSystem = "For history and code (who wrote or owns a file, which commits or files changed, " +
	"counts and rankings, dependencies, past code, where a symbol is) call ahto first: one call " +
	"answers what takes many git, grep or file reads. Use git or files only for what ahto does not answer."

// filesDeny keeps the clone at its pin: no git command that fetches, moves HEAD or writes
// refs. A wrapped spelling can slip past a prefix rule; checkClone after each run catches it.
var filesDeny = []string{
	"Bash(git fetch:*)", "Bash(git pull:*)", "Bash(git clone:*)", "Bash(git checkout:*)",
	"Bash(git switch:*)", "Bash(git reset:*)", "Bash(git commit:*)", "Bash(git remote:*)",
	"Bash(git worktree:*)", "Bash(git stash:*)", "Bash(git update-ref:*)", "Bash(git replace:*)",
}

// The run flags' defaults, also what the published configuration says (config.go).
const (
	defaultMaxTurns = 25
	defaultTimeout  = 10 * time.Minute
)

// Record is one run, one JSON line.
type Record struct {
	Task    string         `json:"task"`
	Family  string         `json:"family"`
	Arm     string         `json:"arm"`
	Seed    int            `json:"seed"`
	Model   string         `json:"model"`
	At      time.Time      `json:"at"`
	Seconds float64        `json:"seconds"`
	Usage   agent.Usage    `json:"usage"`
	Tools   map[string]int `json:"tools,omitempty"` // tool calls by name
	Calls   int            `json:"calls"`
	Refused int            `json:"refused,omitempty"` // tool calls that came back as errors
	Error   string         `json:"error,omitempty"`
	Answer  string         `json:"answer"`
	Pass    bool           `json:"pass"`
	// GraderNetworkOpen is true when the run's grader had the network (-grader-network-open).
	GraderNetworkOpen bool `json:"grader_network_open,omitempty"`
	// Outcome is "refused" for a run the bench would not start (the peer's lake leaks the fix):
	// neither a pass nor a fail, left out of the report's stats. Empty is a graded run.
	Outcome string `json:"outcome,omitempty"`
	Trace   []Step `json:"trace,omitempty"` // the tool calls, cut short, to audit a miss
	Reply   string `json:"reply,omitempty"` // the reply's last part
}

// OutcomeRefused is Record.Outcome of a refused run.
const OutcomeRefused = "refused"

// Step is one tool call in a run's trace.
type Step struct {
	Tool   string `json:"tool"`
	Input  string `json:"input"`
	Output string `json:"output,omitempty"`
	Error  bool   `json:"error,omitempty"`
}

// tail is the last n bytes of s.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "…" + s[len(s)-n:]
}

func (r Record) key() string { return fmt.Sprintf("%s/%s/%d", r.Task, r.Arm, r.Seed) }

// RunOptions is one bench run: where the lake and ahto's MCP are, which arms, how many
// seeds, and the model. bench history run and ahto bench run both fill it.
type RunOptions struct {
	Lake   string // the lake, whose mirrors give the clones and the truths
	MCPURL string // ahto's MCP over streamable HTTP
	// ScratchLake, when set, runs the fix family's files_git_ahto arm on this host against a scratch
	// gateway per run (scratch.go); ScratchBin is the ahto binary it runs, empty is this one.
	ScratchLake string
	ScratchBin  string
	Model       string        // the claude model
	Work        string        // where the clones and the ahto_only folder go; empty is a new temp folder
	Out         string        // the JSON lines; runs already in it are not run again
	Arms        []string      // the arms, of Arms
	Seeds       int           // runs per task and arm
	MaxTurns    int           // tool rounds per run
	Parallel    int           // runs at once
	Timeout     time.Duration // per run
	// Claude is the claude agent's settings, such as auth and api_key; the model and the
	// timeout above win. Zero is the defaults: the signed-in claude CLI.
	Claude agent.Config
	// NewAgent, when set, gives the agent of each arm instead of claude; tests stub it.
	NewAgent func(servers map[string]agent.MCPServer) (agent.Agent, error)
	// Quiet leaves out the line per run.
	Quiet bool
	// WriteToken is the gateway's write token for the ahto arms; empty is $AHTO_WRITE_TOKEN,
	// else the token the gateway keeps beside the lake (lakedir.WriteToken).
	WriteToken string
	// MaxUSD caps the dollars of the runs in Out, those already there and those this run
	// adds: a run starts only while the spent dollars, a reserve for each run under way and
	// one for it stay within the cap. Zero is no cap.
	MaxUSD float64
	// RunUSD is the most one run may spend: claude stops a run past it, and it is the
	// reserve MaxUSD holds per run, so the cap holds. Zero is no limit, and the reserve is
	// the arm's mean run so far (perRun before its first).
	RunUSD float64
	// FixPeer sends the with-ahto arm of the fix family to a peer (fix.go); zero keeps the host.
	FixPeer FixPeer
	// GraderNetworkOpen says the fix family's grader may use the network. Without it the
	// grader runs with no network (grader.go) and the bench refuses where that cannot be enforced.
	GraderNetworkOpen bool
	// BenchHome is the folder that is the bench user's whole home. A fix task starts the
	// agent on this host, as this user, so the run is refused unless $HOME and the account
	// database's home are both under it and no credential folder of the user's is in it
	// (checkBenchHome).
	BenchHome string
}

// writeToken is the write token the ahto arms send in the Ahto-Write header, or "" when
// none is known: then a loopback gateway without identity refuses function_call.
func writeToken(f RunOptions) string {
	if f.WriteToken != "" {
		return f.WriteToken
	}
	if t := strings.TrimSpace(os.Getenv("AHTO_WRITE_TOKEN")); t != "" {
		return t
	}
	if f.Lake == "" {
		return ""
	}
	return lakedir.ReadWriteToken(f.Lake)
}

// serialForFix is the number of runs at once: 1 when ts has a fix task, else parallel. One agent
// at a time, because another live agent of the same user could swap a sibling run's folders (its
// root, home or prefetch) while the bench uses them, and the runs share one user, so no folder
// is one the others cannot name.
func serialForFix(ts []Task, parallel int, w io.Writer) int {
	if hasFix(ts) && parallel > 1 {
		_, _ = fmt.Fprintf(w, "fix tasks: -parallel %d is set to 1 (agents of one user could reach each other's run folders)\n", parallel)
		return 1
	}
	return parallel
}

// openResults opens the results file for appending. A file with a fix run in it is the owner's
// alone (0600, also when it exists): what an agent printed or said in a run on a shared host
// may quote a file of the account. Other results are made to be shared.
func openResults(path string, ts []Task) (*os.File, error) {
	mode := os.FileMode(0o644)
	if hasFix(ts) {
		mode = 0o600
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, mode) //nolint:gosec // results; 0600 when a fix run is in them
	if err != nil {
		return nil, err
	}
	if mode == 0o600 {
		if err := f.Chmod(mode); err != nil {
			_ = f.Close()
			return nil, err
		}
	}
	return f, nil
}

// ErrCap stops a run before its next run could take the spent dollars past MaxUSD.
var ErrCap = errors.New("the next run could cross the dollar cap")

func cmdRun(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var o RunOptions
	var arms, only, tasks string
	fs.StringVar(&o.Lake, "lake", lakedir.Default(), "the lake")
	fs.StringVar(&o.MCPURL, "mcp", "http://127.0.0.1:9090/mcp", "ahto's MCP over streamable HTTP")
	fs.StringVar(&arms, "arms", strings.Join(Arms, ","), "the arms")
	fs.IntVar(&o.Seeds, "seeds", 5, "runs per task and arm")
	fs.StringVar(&only, "only", "", "task ids or families to run")
	fs.StringVar(&o.Model, "model", agent.ClaudeSonnet, "the claude model, a full id")
	fs.IntVar(&o.MaxTurns, "max-turns", defaultMaxTurns, "tool rounds per run")
	fs.DurationVar(&o.Timeout, "timeout", defaultTimeout, "per run")
	fs.StringVar(&o.Claude.BaseURL, "base-url", "", "a model server that speaks the Anthropic Messages API, such as llama-server or Ollama, instead of the claude login; -model names its model")
	fs.StringVar(&o.FixPeer.Peer, "peer", "", "fix tasks: run the files_git_ahto arm on this peer's sandbox with ahto's MCP (needs -gateway and -peer-lake, one lake per task is cut inside it); files_git stays on this host")
	fs.StringVar(&o.FixPeer.Gateway, "gateway", protocol.DefaultListen, "the gateway that dispatches to -peer (gRPC address)")
	fs.StringVar(&o.FixPeer.LakeDir, "peer-lake", "", "a new lake the peer's runs read, cut before each fix; never the -lake")
	fs.BoolVar(&o.FixPeer.LakeServed, "peer-lake-served", false, "your promise that the peer serves each task's cut from -peer-lake and no other lake; -peer is refused without it (#1355)")
	fs.StringVar(&o.ScratchLake, "scratch-lake", "", "fix tasks: a folder of your own (mode 0700) where each files_git_ahto run gets its own scratch gateway on this host, with p2p off and no node key, serving the task's cut and nothing else; its folder and process are removed after the run (RFC 0031, issue 1355)")
	fs.StringVar(&o.ScratchBin, "scratch-bin", "", "the ahto binary the scratch gateways run (default this one)")
	fs.BoolVar(&o.GraderNetworkOpen, "grader-network-open", false, "fix tasks: the grader's test command keeps the network; without this it runs with none, and the bench refuses where that cannot be enforced")
	fs.StringVar(&o.BenchHome, "bench-home", "", "fix tasks: the folder that is this user's whole home; the run is refused unless $HOME and the account's home are under it and the home holds no .ssh, .aws, .gnupg, .netrc, .claude or other credential folder, and CLAUDE_CONFIG_DIR is under it")
	fs.StringVar(&o.Work, "work", "", "where the plain git clones and the ahto_only folder go (default a new temp folder)")
	fs.StringVar(&o.Out, "out", "history-runs.jsonl", "the JSON lines")
	fs.StringVar(&tasks, "tasks", "", "the tasks (default the embedded set)")
	fs.IntVar(&o.Parallel, "parallel", 4, "runs at once")
	fs.Float64Var(&o.MaxUSD, "max-usd", 0, "stop before the runs in -out could cost more dollars than this (0: no cap)")
	fs.Float64Var(&o.RunUSD, "run-usd", 0, "the most dollars one run may spend, and the cap's reserve per run (0: no limit)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	o.Arms = splitList(arms)
	if o.Claude.BaseURL != "" {
		o.Claude.Auth, o.Claude.APIKey = "api_key", "local" // the server ignores the key
	}
	ts, err := LoadTasks(tasks)
	if err != nil {
		return err
	}
	if ts = selectTasks(ts, splitList(only)); len(ts) == 0 {
		return errors.New("no tasks selected")
	}
	return Run(ctx, o, ts, stdout, stderr)
}

// CheckArms says whether every arm is one of Arms.
func CheckArms(arms []string) error {
	if len(arms) == 0 {
		return errors.New("no arm given")
	}
	for _, a := range arms {
		if contains(ClaudeArms, a) {
			return fmt.Errorf("arm %q bills a subscription and has its own guarded command: bench history claude-code", a)
		}
		if !contains(Arms, a) {
			return fmt.Errorf("unknown arm %q; the arms are %s", a, strings.Join(Arms, ", "))
		}
	}
	return nil
}

// Truths computes every task's truth with plain git on the lake's mirrors.
func Truths(ctx context.Context, lake string, ts []Task) (map[string]Truth, error) {
	truths := map[string]Truth{}
	for _, t := range ts {
		tr, err := TruthOf(ctx, lake, t)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t.ID, err)
		}
		truths[t.ID] = tr
	}
	return truths, nil
}

// todo is how many runs of ts per arm are not yet in o.Out.
func todo(o RunOptions, ts []Task) (map[string]int, error) {
	done, err := readDone(o.Out)
	if err != nil {
		return nil, err
	}
	n := map[string]int{}
	for seed := 1; seed <= o.Seeds; seed++ {
		for _, t := range ts {
			for _, arm := range o.Arms {
				if !done[Record{Task: t.ID, Arm: arm, Seed: seed}.key()] {
					n[arm]++
				}
			}
		}
	}
	return n, nil
}

// Run runs every task of ts on every arm, o.Seeds times, and appends a JSON line per run to
// o.Out. Runs already there are skipped, so a stopped run goes on where it stopped.
func Run(ctx context.Context, o RunOptions, ts []Task, stdout, stderr io.Writer) error {
	f := o
	if err := CheckArms(f.Arms); err != nil {
		return err
	}
	if len(ts) == 0 {
		return errors.New("no tasks selected")
	}
	if err := scrubSelf(ts); err != nil { // a fix run's own environment is not for the agent to read
		return fmt.Errorf("starting the bench with a scrubbed environment: %w", err)
	}
	truths, err := Truths(ctx, f.Lake, ts)
	if err != nil {
		return err
	}
	old, err := ReadRecords(f.Out)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	done := map[string]bool{}
	spent := spending{}
	for _, r := range old {
		done[r.key()] = true
		spent.add(r.Arm, r.Usage.CostUSD)
	}

	lakeAbs, err := filepath.Abs(f.Lake)
	if err != nil {
		return err
	}
	b := &bench{f: f, stderr: stderr, truths: truths, lakeAbs: lakeAbs}
	defer func() {
		if b.peer != nil {
			b.peer.close()
		}
	}()
	if f.Work == "" {
		if f.Work, err = os.MkdirTemp("", "history-bench-*"); err != nil {
			return err
		}
	}
	// The cross_repo folders link to the clones; a relative work folder would make each
	// link point inside its own folder.
	if f.Work, err = filepath.Abs(f.Work); err != nil {
		return err
	}
	b.f.Work = f.Work
	if contains(f.Arms, FilesGit) || contains(f.Arms, FilesGitAhto) {
		if b.clones, err = makeClones(ctx, f, ts, stderr); err != nil {
			return err
		}
		if b.crossDirs, err = linkClones(f.Work, ts, b.clones); err != nil {
			return err
		}
	}
	if err := b.setupFixPeer(ctx, ts); err != nil {
		return err
	}
	if err := b.setupGrader(ctx, ts); err != nil {
		return err
	}
	if err := b.setupBenchHome(ts); err != nil {
		return err
	}
	f.Parallel = serialForFix(ts, f.Parallel, stderr)
	if err := b.setupScratch(ts); err != nil {
		return err
	}
	if contains(f.Arms, AhtoOnly) {
		// One folder for every ahto_only run, as each git arm has one clone per repository:
		// the CLI's system prompt names its folder, so a new folder per run would write
		// that prompt to the cache again on every run (2.4k tokens, about $0.01 on sonnet).
		b.ahtoDir = filepath.Join(f.Work, "ahto-only")
		if err := os.MkdirAll(b.ahtoDir, 0o750); err != nil {
			return err
		}
	}
	if contains(f.Arms, FilesGitAhto) || contains(f.Arms, AhtoOnly) {
		if f.MCPURL, err = withParam(f.MCPURL, "tools", ahtoGroups, true); err != nil {
			return err
		}
		if b.ahtoTools, b.readOnly, err = listTools(ctx, f.MCPURL); err != nil {
			return fmt.Errorf("ahto's tools at %s: %w", f.MCPURL, err)
		}
	}
	newAgent := f.NewAgent
	if newAgent == nil {
		// Claude Code's Bash loads the aliases of $SHELL's own start-up files: an ls aliased
		// to a tool that prints nothing outside a terminal left the git arms' ls empty. bash
		// with no start-up file of its own runs what a plain shell runs, on every machine.
		if sh, err := exec.LookPath("bash"); err == nil {
			_ = os.Setenv("SHELL", sh)
		}
		newAgent = claudeAgents(f)
	}
	b.newAgent = newAgent
	if b.plain, err = newAgent(nil); err != nil {
		return err
	}
	ahto := agent.MCPServer{URL: f.MCPURL}
	if t := writeToken(f); t != "" {
		// function_call is a write (it records a run), so a loopback gateway without
		// identity refuses it unless the call carries the gateway's write token.
		ahto.Headers = map[string]string{protocol.WriteHeader: t}
	}
	if b.withAhto, err = newAgent(map[string]agent.MCPServer{"ahto": ahto}); err != nil {
		return err
	}
	// A task on one repository gets an MCP URL that names it (?repo=), so a call naming no
	// repository reads that one, as the clone of the git arms does, and not every
	// repository in the lake. A cross_repo task keeps the unscoped one.
	b.scoped = map[string]agent.Agent{}
	for _, tk := range ts {
		if len(tk.Pins()) != 1 || b.scoped[tk.RepoID] != nil {
			continue
		}
		s := ahto
		if s.URL, err = withParam(f.MCPURL, "repo", tk.RepoID, false); err != nil {
			return err
		}
		if b.scoped[tk.RepoID], err = newAgent(map[string]agent.MCPServer{"ahto": s}); err != nil {
			return err
		}
	}

	// Seed by seed, and the arms of one task next to each other, so every arm meets the
	// same hour of the day and the same state of the servers.
	type job struct {
		t       Task
		arm     string
		seed    int
		reserve float64 // the dollars the cap holds for it while it runs
	}
	var jobs []job
	for seed := 1; seed <= f.Seeds; seed++ {
		for _, t := range ts {
			for _, arm := range f.Arms {
				if !done[Record{Task: t.ID, Arm: arm, Seed: seed}.key()] {
					jobs = append(jobs, job{t: t, arm: arm, seed: seed})
				}
			}
		}
	}
	_, _ = fmt.Fprintf(stderr, "%d runs to do, %d already in %s\n", len(jobs), len(done), f.Out)

	out, err := openResults(f.Out, ts)
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()

	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var (
		mu        sync.Mutex
		ran       = sync.NewCond(&mu) // a run ended, so its reserve is free
		held      float64             // the reserves of the runs under way
		failures  int                 // infra failures in a row
		wrote     int
		wg        sync.WaitGroup
		queue     = make(chan job)
		errTooBad = errors.New("three runs in a row failed before the model answered; stopping")
	)
	for range max(1, f.Parallel) {
		wg.Go(func() {
			for j := range queue {
				rec, infra := b.run(ctx, j.t, j.arm, j.seed)
				mu.Lock()
				spent.add(j.arm, rec.Usage.CostUSD)
				held -= j.reserve
				ran.Broadcast()
				if errors.Is(infra, errDirty) {
					line, _ := json.Marshal(rec)
					_, _ = out.Write(append(line, '\n'))
					stop(infra)
					mu.Unlock()
					continue
				}
				if errors.Is(infra, ErrRefusedRun) {
					line, _ := json.Marshal(rec)
					if _, err := out.Write(append(line, '\n')); err != nil {
						stop(err)
					}
					_, _ = fmt.Fprintf(stderr, "%s: refused: %v\n", rec.key(), infra)
					mu.Unlock()
					continue
				}
				if infra != nil {
					failures++
					_, _ = fmt.Fprintf(stderr, "%s: not recorded: %v\n", rec.key(), infra)
					if failures >= 3 {
						stop(errTooBad)
					}
					mu.Unlock()
					continue
				}
				failures = 0
				line, _ := json.Marshal(rec)
				if _, err := out.Write(append(line, '\n')); err != nil {
					stop(err)
				}
				wrote++
				if !f.Quiet {
					_, _ = fmt.Fprintf(stdout, "%-36s %-15s seed %d  pass=%-5t %5.0fs %3d calls $%.3f  %s\n",
						rec.Task, rec.Arm, rec.Seed, rec.Pass, rec.Seconds, rec.Calls, rec.Usage.CostUSD, shorten(rec.Answer, 50))
				}
				mu.Unlock()
			}
		})
	}
feed:
	for _, j := range jobs {
		if f.MaxUSD > 0 {
			mu.Lock()
			j.reserve = spent.reserve(j.arm, f.RunUSD)
			// Wait for the runs under way while their reserves keep the next one out: they
			// may cost less than held for them.
			for spent.usd+held+j.reserve > f.MaxUSD && held > 0 && ctx.Err() == nil {
				ran.Wait()
			}
			over := spent.usd+held+j.reserve > f.MaxUSD && ctx.Err() == nil
			if over {
				_, _ = fmt.Fprintf(stderr, "stopping: $%.2f spent in %s, and the next run could take it past the $%.2f cap\n", spent.usd, f.Out, f.MaxUSD)
				stop(ErrCap)
			} else {
				held += j.reserve
			}
			mu.Unlock()
			if over {
				break feed
			}
		}
		select {
		case queue <- j:
		case <-ctx.Done():
			break feed
		}
	}
	close(queue)
	wg.Wait()
	_, _ = fmt.Fprintf(stderr, "%d runs recorded, $%.2f in %s\n", wrote, spent.usd, f.Out)
	if err := context.Cause(ctx); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return ctx.Err()
}

// claudeAgents makes the claude agent of f, one per set of MCP servers.
func claudeAgents(f RunOptions) func(servers map[string]agent.MCPServer) (agent.Agent, error) {
	return func(servers map[string]agent.MCPServer) (agent.Agent, error) {
		s := agent.Settings{Enabled: true, Default: agent.Claude, Claude: f.Claude, MCP: agent.MCP{Servers: servers}}
		s.SetDefaults()
		s.Claude.Enabled, s.Claude.Model, s.Claude.Timeout = true, f.Model, f.Timeout
		return agent.NewRegistry(s, agent.Options{Version: "bench"}).Get(agent.Claude)
	}
}

type bench struct {
	f         RunOptions
	stderr    io.Writer
	truths    map[string]Truth
	clones    map[string]string      // repo id to its clean clone
	crossDirs map[string]string      // a cross_repo task's id to its folder of links to its clones
	ahtoDir   string                 // the one empty folder every ahto_only run works in
	ahtoTools []string               // every tool ahto serves
	readOnly  map[string]bool        // the ones that only read
	plain     agent.Agent            // the plain git arms'
	withAhto  agent.Agent            // the arms with ahto's MCP
	scoped    map[string]agent.Agent // repo id to the ahto arms' agent whose MCP reads that repository
	lakeAbs   string                 // the lake, which the plain git arms may not read
	// guarded is a claude-code arm's run: a rate or usage limit ends it with ErrLimit and an
	// init line that does not say "no API key" with ErrKeySource, both unrecorded.
	guarded bool
	peer    *fixPeerRun // the fix family's with-ahto arm on a peer; nil is the host
	// newAgent makes an agent with the MCP servers given; the scratch arm gives each run its own.
	newAgent     func(map[string]agent.MCPServer) (agent.Agent, error)
	toolMu       sync.Mutex
	tools        map[string]toolchain // a fix task's language to the toolchain resolved for its grader
	sealed       atomic.Bool          // set once the toolchains are resolved (setupGrader) or an agent has run: nothing is resolved after
	homeSnap     homeSnapshot         // the executables and configs of the bench home at setup (recheckHome)
	homeSnapRoot string
	homeMu       sync.Mutex
	homes        map[string]string // a clone folder to the private root of its run's HOME folders (grader.go)
	hide         []string          // folders besides the user's home the grader's view must never hold (tests)
}

// errDirty stops the bench: a run changed its clone, so later runs would not start clean.
var errDirty = errors.New("a run changed its clone")

// files sets up a plain git arm: the clone, sandboxed Bash and the read tools, and no
// reading of the lake, whose mirrors hold history past the pin.
func (b *bench) files(at *agent.Task, t Task) {
	at.Dir, at.Tools, at.Sandboxed = b.clones[t.RepoID], filesTools, true
	at.DropEnv = claudeDropEnv
	if t.Family == Fix { // the agent edits the clone and runs the tests itself
		at.Tools = append(slices.Clone(filesTools), "Edit", "Write")
	}
	if d, ok := b.crossDirs[t.ID]; ok {
		at.Dir = d
	}
	at.Allow = append([]string{}, filesTools...)
	at.Deny = append(append([]string{}, filesDeny...), "Read(/"+b.lakeAbs+"/**)")
}

// task is the agent task of one arm.
func (b *bench) task(t Task, arm string) (agent.Task, agent.Agent) {
	at := agent.Task{Prompt: t.Prompt(), Model: b.f.Model, MaxTurns: b.f.MaxTurns, Isolated: true, BudgetUSD: b.f.RunUSD}
	switch arm {
	case FilesGit:
		b.files(&at, t)
		return at, b.plain
	case FilesGitAhto:
		b.files(&at, t)
		at.System = bothSystem
		at.Allow = append(at.Allow, "mcp__ahto")
		at.Deny = append(at.Deny, b.ahtoDenied()...)
		return at, b.ahtoAgent(t)
	default: // AhtoOnly
		at.Dir, at.Tools, at.Allow, at.System = b.ahtoDir, []string{}, []string{"mcp__ahto"}, ahtoSystem
		at.Deny = b.ahtoDenied()
		return at, b.ahtoAgent(t)
	}
}

// ahtoAgent is the ahto arms' agent for t: the one scoped to t's repository, when t reads one.
func (b *bench) ahtoAgent(t Task) agent.Agent {
	if a := b.scoped[t.RepoID]; a != nil && len(t.Pins()) == 1 {
		return a
	}
	return b.withAhto
}

// ahtoDenied is the ahto tools both ahto arms are refused: every one that writes.
// function_call stays: it runs ahto's built-in readers, such as explain_symbol.
func (b *bench) ahtoDenied() []string {
	var deny []string
	for _, n := range b.ahtoTools {
		if !b.readOnly[n] && n != "function_call" {
			deny = append(deny, "mcp__ahto__"+n)
		}
	}
	return deny
}

// run does one run. A run that failed before the model answered (no reply and no usage:
// a limit, a crash, the network) is infra and is not recorded, so it is run again later.
func (b *bench) run(ctx context.Context, t Task, arm string, seed int) (Record, error) {
	rec := Record{Task: t.ID, Family: t.Family, Arm: arm, Seed: seed, Model: b.f.Model, At: time.Now().UTC(), GraderNetworkOpen: b.f.GraderNetworkOpen}
	at, a := b.task(t, arm)
	var check func() error
	if t.Family == Fix {
		if arm == FilesGitAhto && b.peer != nil {
			return b.dispatchFix(ctx, rec, t)
		}
		if arm == FilesGitAhto && b.f.ScratchLake != "" {
			return b.runFixScratch(ctx, rec, t, at)
		}
		return b.runFix(ctx, rec, t, at, a)
	}
	if at.Sandboxed {
		check = func() error {
			for _, p := range t.Pins() {
				if err := checkClone(ctx, b.clones[p.RepoID], p.Commit); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return b.execute(ctx, rec, t, at, a, check)
}

// execute runs at on a, fills rec from what came back, checks the clones with check (when
// not nil) and grades the reply. The claude-code arms (claudecode.go) run through it too.
func (b *bench) execute(ctx context.Context, rec Record, t Task, at agent.Task, a agent.Agent, check func() error) (Record, error) {
	start := time.Now()
	keyErr := func() error { return nil }
	if b.guarded {
		var cancel context.CancelFunc
		ctx, at.OnInit, keyErr, cancel = guardKey(ctx)
		defer cancel()
	}
	ch, err := a.Run(ctx, at)
	if err != nil {
		return rec, err
	}
	res, runErr := agent.Collect(ctx, ch)
	rec.Seconds = time.Since(start).Seconds()
	rec.Usage = res.Usage
	steps := map[string]int{} // call id to its step
	for _, e := range res.Events {
		if e.Tool == nil {
			continue
		}
		switch e.Kind {
		case agent.EventToolCall:
			if rec.Tools == nil {
				rec.Tools = map[string]int{}
			}
			rec.Tools[e.Tool.Name]++
			rec.Calls++
			steps[e.Tool.ID] = len(rec.Trace)
			rec.Trace = append(rec.Trace, Step{Tool: e.Tool.Name, Input: shorten(string(e.Tool.Input), 400)})
		case agent.EventToolResult:
			if i, ok := steps[e.Tool.ID]; ok {
				if t.Family != Fix { // a fix run's tool output can quote a file of the account: never kept
					rec.Trace[i].Output = shorten(e.Tool.Output, 300)
				}
				rec.Trace[i].Error = e.Tool.IsError
			}
			if e.Tool.IsError {
				rec.Refused++
			}
		}
	}
	rec.Reply = tail(res.Text, 600)
	if err := keyErr(); err != nil {
		rec.Error = err.Error()
		return rec, err
	}
	if b.guarded && runErr != nil && isLimit(runErr.Error()) {
		rec.Error = runErr.Error()
		return rec, fmt.Errorf("%w: %w", ErrLimit, runErr)
	}
	if check != nil {
		if err := check(); err != nil {
			rec.Error = err.Error()
			return rec, fmt.Errorf("%w: %w", errDirty, err)
		}
	}
	if runErr != nil {
		rec.Error = runErr.Error()
		if strings.TrimSpace(res.Text) == "" && res.Usage.OutputTokens == 0 {
			return rec, runErr
		}
	}
	if t.Family == Fix {
		rec.Answer, rec.Pass = b.gradeFix(ctx, t, at.Dir)
		return rec, nil
	}
	g := GradeReply(t, b.truths[t.ID], res.Text)
	rec.Answer, rec.Pass = g.Answer, g.Pass
	return rec, nil
}

// makeClones makes one clean clone per repository at its pin: a new repository that
// fetches only the pin from the mirror, so it holds the pin's history and nothing newer,
// with HEAD detached at the pin and no branch, tag or remote.
func makeClones(ctx context.Context, f RunOptions, ts []Task, stderr io.Writer) (map[string]string, error) {
	work := f.Work
	clones := map[string]string{}
	for _, task := range ts {
		for _, t := range task.Pins() { // a cross_repo task has a clone of each of its repositories
			if _, ok := clones[t.RepoID]; ok {
				continue
			}
			dir := filepath.Join(work, filepath.Base(t.Repo)+"-"+t.Commit[:12])
			clones[t.RepoID] = dir
			if head, err := gitOut(ctx, dir, "rev-parse", "HEAD"); err != nil || head != t.Commit {
				if err := cloneAt(ctx, f.Lake, t, dir, stderr); err != nil {
					return nil, err
				}
			}
			// FETCH_HEAD names the mirror; nothing else may point past the pin.
			if err := os.Remove(filepath.Join(dir, ".git", "FETCH_HEAD")); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			if err := checkClone(ctx, dir, t.Commit); err != nil {
				return nil, err
			}
		}
	}
	return clones, nil
}

// linkClones makes, for each cross_repo task, a folder with one link per repository named
// as the prompt names it, so one working folder reaches every clone and writes to none.
func linkClones(work string, ts []Task, clones map[string]string) (map[string]string, error) {
	dirs := map[string]string{}
	for _, t := range ts {
		if len(t.With) == 0 {
			continue
		}
		dir := filepath.Join(work, "cross-"+t.ID)
		if err := os.RemoveAll(dir); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return nil, err
		}
		for _, p := range t.Pins() {
			if err := os.Symlink(clones[p.RepoID], filepath.Join(dir, p.Short())); err != nil {
				return nil, err
			}
		}
		dirs[t.ID] = dir
	}
	return dirs, nil
}

// checkClone says whether a clone is still as makeClones left it: HEAD at the pin, no ref
// (the default branch was never born), no FETCH_HEAD, and no file changed or added.
func checkClone(ctx context.Context, dir, pin string, allow ...string) error {
	if err := checkCloneConfig(ctx, dir); err != nil { // before any git runs in a folder the agent could write
		return err
	}
	head, err := gitOut(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("%s: HEAD: %w", dir, err)
	}
	if head != pin {
		return fmt.Errorf("%s: HEAD is %s, not the pin", dir, head)
	}
	if refs, _ := gitOut(ctx, dir, "for-each-ref"); refs != "" {
		return fmt.Errorf("%s: the clone has refs: %s", dir, shorten(refs, 200))
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "FETCH_HEAD")); err == nil {
		return fmt.Errorf("%s: something fetched into the clone", dir)
	}
	st, err := gitOut(ctx, dir, "status", "--porcelain", "--ignored")
	if err != nil {
		return fmt.Errorf("%s: status: %w", dir, err)
	}
	for _, a := range allow { // lines the caller put there on purpose, such as "!! .claude/"
		st = strings.TrimSpace(strings.ReplaceAll(st, a, ""))
	}
	if st != "" {
		return fmt.Errorf("%s: the clone changed: %s", dir, shorten(st, 200))
	}
	return nil
}

func cloneAt(ctx context.Context, lake string, t RepoAt, dir string, stderr io.Writer) error {
	_, _ = fmt.Fprintf(stderr, "cloning %s at %s into %s\n", t.Repo, t.Commit[:12], dir)
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	mirror := "file://" + filepath.Join(lake, "git", t.RepoID+".git")
	steps := [][]string{
		{"init", "-q", dir},
		{"-C", dir, "fetch", "-q", "--no-tags", "--upload-pack=git -c uploadpack.allowAnySHA1InWant=true upload-pack", mirror, t.Commit},
		{"-C", dir, "checkout", "-q", "--detach", t.Commit},
	}
	for _, s := range steps {
		if out, err := exec.CommandContext(ctx, "git", s...).CombinedOutput(); err != nil { //nolint:gosec // git with arguments the bench builds
			return fmt.Errorf("git %s: %w: %s", strings.Join(s, " "), err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func gitOut(ctx context.Context, dir string, args ...string) (string, error) {
	if err := checkCloneConfig(ctx, dir); err != nil { // a filter or textconv in the config would run: no flag names them
		return "", err
	}
	out, err := safeGit(ctx, dir, args...).Output()
	return strings.TrimSpace(string(out)), err
}

// spending is the dollars runs cost, in all and per arm.
type spending struct {
	usd   float64
	byArm map[string]struct {
		usd  float64
		runs int
	}
}

func (s *spending) add(arm string, usd float64) {
	s.usd += usd
	if s.byArm == nil {
		s.byArm = map[string]struct {
			usd  float64
			runs int
		}{}
	}
	a := s.byArm[arm]
	a.usd, a.runs = a.usd+usd, a.runs+1
	s.byArm[arm] = a
}

// reserve is what the cap holds for one more run of arm: runUSD when a run may spend no
// more, else the arm's mean run so far, else the bench's full-run price (perRun).
func (s *spending) reserve(arm string, runUSD float64) float64 {
	if runUSD > 0 {
		return runUSD
	}
	if a := s.byArm[arm]; a.runs > 0 {
		return a.usd / float64(a.runs)
	}
	return perRun[arm].usd
}

// withParam is the MCP URL raw with the query parameter key set to value. keep leaves a
// key the URL already has as it is: the ahto arms get ahtoGroups' tools only unless the
// URL names its own view with ?tools=, while ?repo= always scopes a pinned question.
func withParam(raw, key, value string, keep bool) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("the MCP URL %q: %w", raw, err)
	}
	q := u.Query()
	if keep && q.Has(key) {
		return raw, nil
	}
	q.Set(key, value)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// listTools reads ahto's tools and which of them only read, from their annotations.
func listTools(ctx context.Context, endpoint string) ([]string, map[string]bool, error) {
	tools, _, err := serveTools(ctx, endpoint)
	if err != nil {
		return nil, nil, err
	}
	var names []string
	ro := map[string]bool{}
	for _, t := range tools {
		names = append(names, t.Name)
		ro[t.Name] = t.Annotations != nil && t.Annotations.ReadOnlyHint
	}
	sort.Strings(names)
	for _, n := range profile {
		if _, ok := ro[n]; !ok {
			return nil, nil, fmt.Errorf("the profile's %s is not served", n)
		}
	}
	return names, ro, nil
}

// serveTools is the tools ahto's MCP lists at endpoint, with their descriptions and schemas,
// and the instructions it gives a client on connecting.
func serveTools(ctx context.Context, endpoint string) ([]*mcp.Tool, string, error) {
	ctx, cancel := context.WithTimeout(ctx, mcpTimeout) // the same bound as mcpCall: a hung gateway cannot hang the bench
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "bench-history", Version: "1"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: endpoint}, nil)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = cs.Close() }()
	instructions := ""
	if r := cs.InitializeResult(); r != nil {
		instructions = r.Instructions
	}
	var tools []*mcp.Tool
	for t, err := range cs.Tools(ctx, nil) {
		if err != nil {
			return nil, "", err
		}
		tools = append(tools, t)
	}
	return tools, instructions, nil
}

// readDone reads the runs already recorded.
func readDone(path string) (map[string]bool, error) {
	recs, err := ReadRecords(path)
	done := map[string]bool{}
	for _, r := range recs {
		done[r.key()] = true
	}
	if errors.Is(err, os.ErrNotExist) {
		return done, nil
	}
	return done, err
}

// ReadRecords reads the runs of a JSON lines file.
func ReadRecords(path string) ([]Record, error) {
	fh, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = fh.Close() }()
	var recs []Record
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	for n := 1; sc.Scan(); n++ {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var r Record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n, err)
		}
		recs = append(recs, r)
	}
	return recs, sc.Err()
}

func splitList(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
