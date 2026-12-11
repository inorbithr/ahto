package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/internal/capbuf"
	"github.com/inorbithr/ahto/src/internal/redact"
	"github.com/inorbithr/ahto/src/internal/tail"
	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
	"github.com/inorbithr/ahto/src/secscan"
	"google.golang.org/grpc/codes"
)

// ModelAPIHost is the Anthropic API host, the default model host of a sandboxed run. A run
// with another agents.claude.base_url reaches that host instead (claudeAgent.modelHost).
const ModelAPIHost = "api.anthropic.com"

// MaxListed is the most entries a patch keeps in its files, hosts and refused hosts (and
// maxCommands in its commands); past it the list is cut and Patch.ListsCut is set. It is
// the cap of the run table (runs.MaxListed), which cuts a peer's lists there too.
const MaxListed = runs.MaxListed

// MaxDiff is the largest diff a dispatched run sends back; a larger one is named by its
// hash only.
const MaxDiff = 16 << 20

const (
	// The files a sandboxed run passes through the guest's /tmp.
	guestTree   = "/tmp/ahto-tree.tar"
	guestPrompt = "/tmp/ahto-prompt"
	guestPatch  = "/tmp/ahto-patch"
	guestFiles  = "/tmp/ahto-files"
	// guestPath finds git, node and the CLIs npm installed in the image.
	guestPath = "PATH=/usr/local/bin:/usr/bin:/bin"
	// setupTimeout bounds unpacking the tree and collecting the diff.
	setupTimeout = 5 * time.Minute
	// maxCommands is how many of the agent's shell commands the patch lists.
	maxCommands = 200
	maxCommand  = 2 << 10
)

// stoppedCollectTimeout bounds collecting the diff of a run that was stopped on request: the
// guest may have stalled (that is often why it is stopped), and a second cancel cannot
// escalate while the run waits. Past it the run ends cancelled without its patch. It is the
// whole collect step, its copy-outs included, not each command (RFC 0030, C).
var stoppedCollectTimeout = 30 * time.Second

// sandboxRun is one run of the claude CLI in a sandbox, for another peer (RFC 0030).
type sandboxRun struct {
	prov         sandbox.Provider
	fetch        func(ctx context.Context, repo, commit string) ([]byte, error)
	agent        *claudeAgent
	cred         secret
	token        string // the gate route's per-run token, set by run
	repo, commit string
	// hosts are the hosts the run named beside the model host.
	hosts []string
	task  Task
	// mcpBase, when set, is the gateway's own loopback base URL ("http://127.0.0.1:8088"):
	// the run then also reaches ahto's MCP at /ahto/mcp in the guest, pinned to repo, over
	// a route with its own token (RFC 0030, issue 1253). Empty, the default, means off.
	mcpBase  string
	mcpToken string // that route's per-run token, set by run
	// mcpCred, when set with mcpBase, makes the run's ahto credential (chunk 3): a new
	// session that reads only repo, revoked when the run ends. It answers "" with identity
	// off, and then the pin is the only protection.
	mcpCred RunCredential
	mcpSess string // the credential's session, set by run; scrubbed from events like the tokens
	// phases, when set, is filled with the time of each step of run (LocalRunner reads it).
	phases *Phases
	// stop, when set, ends only the agent's command once it is done (CancelDispatch): the
	// run then collects what the agent wrote, sends it as a partial patch and ends. The run's
	// own context is for the caller leaving: that one kills the run with no patch.
	stop context.Context
}

// stopped says whether the agent was stopped on request.
func (r sandboxRun) stopped() bool { return r.stop != nil && r.stop.Err() != nil }

// Phases is the wall time of each step of one sandboxed run. Fetch is the tree's making on
// the host, Boot the provider's Create, CopyIn the copies into the guest and the unpack,
// Agent the CLI, PatchOut the diff's collection and copy out. Done is when the run ended.
type Phases struct {
	Fetch, Boot, CopyIn, Agent, PatchOut time.Duration
	Done                                 time.Time
}

// lap adds the time since *t to d (when ph is set) and restarts *t.
func (ph *Phases) lap(d *time.Duration, t *time.Time) {
	if ph != nil {
		*d += time.Since(*t)
	}
	*t = time.Now()
}

// RunCredential makes a credential for one run's reads of repo at the gateway: the session
// to send, and a revoke to call when the run ends, with a context that outlives the run.
// The read grant ends by itself after ttl (RunCredentialTTL), so a revoke that never comes,
// a gateway killed with the run, leaves nothing readable. session is "" when identity is
// off, and revoke is then a no-op. It is a new secret each call and touches no existing key,
// token or secret.
type RunCredential func(ctx context.Context, repo string, ttl time.Duration) (session string, revoke func(context.Context), err error)

// runCredentialMargin is the slack the run credential's grant keeps over the run's own time
// limit: the clocks of two nodes, the time the revoke takes. The sweep and the revoke end
// the credential earlier whenever the run ends; this is only the backstop.
const runCredentialMargin = 5 * time.Minute

// RunCredentialTTL is how long the read grant of a run's credential lasts: the run's own
// time limit (the agent's timeout, DefaultTimeout when unset) plus the two steps around the
// run that each get up to setupTimeout (unpacking the tree before, collecting the diff
// after), plus runCredentialMargin. With the default timeout of 10 minutes it is 25 minutes
// (RFC 0030, issue 1309). The credential is made before the unpack, so the whole run fits.
func RunCredentialTTL(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return timeout + 2*setupTimeout + runCredentialMargin
}

// sandboxed runs r and streams its events: the agent's own, then an EventPatch with what
// it changed, then the end. The sandbox is destroyed before the channel closes.
func sandboxed(ctx context.Context, r sandboxRun) <-chan Event {
	em := newEmitter(ctx)
	go func() {
		text, code, err := r.run(ctx, em)
		if err != nil {
			text = ""
			err = errors.New(r.scrub(err.Error()))
		}
		em.finish(text, err, code)
	}()
	return em.ch
}

func (r *sandboxRun) run(ctx context.Context, em *emitter) (string, *int, error) {
	maxCopy := r.prov.Capabilities().MaxCopy
	if maxCopy <= 0 {
		maxCopy = wire.MaxCopy
	}
	lapAt := time.Now()
	defer func() {
		if r.phases != nil {
			r.phases.Done = time.Now()
		}
	}()
	// sctx is the context of the steps a stop request ends alone: the tree, the boot, the
	// copy-in and the agent's command. The run's own context is for the caller leaving: that
	// one kills the run with no patch.
	sctx := ctx
	if r.stop != nil {
		var scancel context.CancelFunc
		sctx, scancel = context.WithCancel(ctx)
		defer scancel()
		defer context.AfterFunc(r.stop, scancel)()
	}
	// early ends a run that was stopped before the agent started, with nothing to collect;
	// any other failure of the setup is the run's error.
	early := func(err error) (string, *int, error) {
		if ctx.Err() == nil && r.stopped() {
			em.send(Event{Kind: EventCancelled, Text: "stopped on request before the agent started; no patch"})
			return "", nil, nil
		}
		return "", nil, err
	}
	tree, err := r.fetch(sctx, r.repo, r.commit)
	if r.phases != nil {
		r.phases.lap(&r.phases.Fetch, &lapAt)
	}
	if err != nil {
		return early(fmt.Errorf("fetching %s at %s: %w", git.Redact(r.repo), r.commit, err))
	}
	if int64(len(tree)) > maxCopy {
		return "", nil, fmt.Errorf("the tree of %s is %d bytes, over the sandbox's %d", r.commit, len(tree), maxCopy)
	}

	// The credential stays on the host: the guest sends its API calls to the gate's own
	// address with this route's token, and the route adds the credential on the way out.
	route, err := egress.NewHandler(ctx, r.cred.route(r.agent.api))
	if err != nil {
		return "", nil, fmt.Errorf("the model API route: %w", err)
	}
	defer route.Close() // after Destroy below: no request is left
	r.token = route.Token()
	var gateRoute http.Handler = route
	if r.mcpBase != "" {
		if r.mcpCred != nil {
			sess, revoke, err := r.mcpCred(ctx, r.repo, RunCredentialTTL(r.agent.cfg.Timeout))
			if err != nil {
				return "", nil, fmt.Errorf("the run's ahto credential: %w", err)
			}
			defer func() { revoke(context.WithoutCancel(ctx)) }() // also when the run fails or is cancelled
			if sess != "" && len(sess) < redact.MinSecret {
				return "", nil, fmt.Errorf("the run's ahto credential is shorter than %d bytes and could not be masked", redact.MinSecret)
			}
			r.mcpSess = sess
		}
		mcp, err := r.mcpRoute(ctx)
		if err != nil {
			return "", nil, err
		}
		defer mcp.Close()
		r.mcpToken = mcp.Token()
		gateRoute = egress.Mux(route, mcpPrefix, mcp)
	}

	var (
		mu               sync.Mutex
		reached, refused = map[string]bool{}, map[string]bool{}
		cut              bool // a host list reached MaxListed
	)
	// The gate lists the model host (a tunnel to it carries only the route's token), unless
	// the model is on this machine: then it is reached through the route only, and no
	// tunnel to a loopback address exists.
	modelHost, local := r.agent.modelHost()
	var listed []string
	if !local {
		listed = []string{modelHost}
	}
	sb, err := r.prov.Create(sctx, sandbox.Spec{Egress: &sandbox.Egress{
		Hosts: slices.Concat(listed, r.hosts),
		Route: gateRoute,
		Report: func(host string, _ uint16, allowed bool) {
			mu.Lock()
			defer mu.Unlock()
			m := refused
			if allowed {
				m = reached
			}
			if len(m) < MaxListed || m[host] {
				m[host] = true
			} else {
				cut = true
			}
		},
	}})
	if r.phases != nil {
		r.phases.lap(&r.phases.Boot, &lapAt)
	}
	if err != nil {
		if errors.Is(err, sandbox.ErrHostFull) {
			return "", nil, hostFullStatus(err)
		}
		return early(fmt.Errorf("sandbox: %w", err))
	}
	defer func() {
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		_ = sb.Destroy(dctx)
	}()
	if err := sb.CopyIn(sctx, guestTree, tree, 0o644); err != nil {
		return early(fmt.Errorf("copying the tree in: %w", err))
	}
	if err := sb.CopyIn(sctx, guestPrompt, []byte(r.task.Prompt), 0o644); err != nil {
		return early(fmt.Errorf("copying the prompt in: %w", err))
	}

	// A clean checkout of the commit at /work, committed so the diff has a base.
	gitEnv := []string{"HOME=" + sandbox.GuestHome, guestPath, "LANG=C.UTF-8",
		"GIT_AUTHOR_NAME=ahto", "GIT_AUTHOR_EMAIL=", "GIT_COMMITTER_NAME=ahto", "GIT_COMMITTER_EMAIL="}
	var out bytes.Buffer
	setup := `set -e
tar -xf ` + guestTree + ` -C /work
git init -q
printf 'lost+found\n' >> .git/info/exclude
git add -A
git commit -q --no-verify --allow-empty -m base
git rev-parse HEAD`
	if err := r.exec(sctx, sb, []string{"/bin/sh", "-c", setup}, gitEnv, setupTimeout, &out); err != nil {
		return early(fmt.Errorf("unpacking the tree: %w", err))
	}
	base := strings.TrimSpace(out.String())
	if _, _, err := git.ParseOID(base); err != nil {
		return "", nil, fmt.Errorf("unpacking the tree: no base commit: %w", err)
	}

	if r.phases != nil {
		r.phases.lap(&r.phases.CopyIn, &lapAt)
	}
	text, code, commands, runErr := r.agentRun(ctx, sctx, sb, em)
	if r.phases != nil {
		r.phases.lap(&r.phases.Agent, &lapAt)
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	stopped := r.stopped()
	// A stopped run collects the patch like a finished one; if that fails it still ends, and
	// the cancelled event says what it lost. A failure of an unstopped run is its error.
	fail := func(err error) (string, *int, error) {
		if stopped {
			em.send(Event{Kind: EventCancelled, Text: "stopped on request; the partial patch was not kept: " + r.scrub(err.Error())})
			return text, code, nil
		}
		return text, code, errors.Join(runErr, err)
	}

	// What the agent changed, against the base even when it committed. A stopped run has a
	// short bound for the whole step (stoppedCollectTimeout), so a stalled guest cannot hold it.
	if stopped {
		var ccancel context.CancelFunc
		ctx, ccancel = context.WithTimeout(ctx, stoppedCollectTimeout)
		defer ccancel()
	}
	out.Reset()
	collect := `set -e
git add -A
git diff --cached --binary --no-ext-diff --no-textconv ` + base + ` > ` + guestPatch + `
git diff --cached --name-only -z --no-ext-diff ` + base + ` > ` + guestFiles + `
wc -c < ` + guestPatch + `
sha256sum ` + guestPatch
	if err := r.exec(ctx, sb, []string{"/bin/sh", "-c", collect}, gitEnv, setupTimeout, &out); err != nil {
		return fail(fmt.Errorf("collecting the diff: %w", err))
	}
	size, sum, err := sizeAndSum(out.String())
	if err != nil {
		return fail(fmt.Errorf("collecting the diff: %w", err))
	}
	files, err := sb.CopyOut(ctx, guestFiles)
	if err != nil {
		return fail(fmt.Errorf("copying the file list out: %w", err))
	}
	// The lists come from the sandbox: each is cut at MaxListed and scrubbed like the
	// agent's events, as a file or host name can carry the credential too.
	p := &Patch{Patch: runs.Patch{BaseCommit: r.commit, DiffSHA256: sum, Commands: commands}, Partial: stopped}
	for f := range strings.SplitSeq(string(files), "\x00") {
		if f == "" {
			continue
		}
		if len(p.Files) == MaxListed {
			p.ListsCut = true
			break
		}
		p.Files = append(p.Files, r.scrub(f))
	}
	if len(p.Commands) > maxCommands {
		p.Commands, p.ListsCut = p.Commands[:maxCommands], true
	}
	if size > MaxDiff {
		p.Truncated = true
	} else {
		diff, err := sb.CopyOut(ctx, guestPatch)
		if err != nil {
			return fail(fmt.Errorf("copying the diff out: %w", err))
		}
		// If the agent wrote a run secret (credential, route or MCP token, session) into the
		// tree, only the run secrets are masked: a wider redaction would change lines the patch needs to apply.
		diff = []byte(redact.Values(string(diff), r.secrets()))
		h := sha256.Sum256(diff)
		p.Diff, p.DiffSHA256 = diff, hex.EncodeToString(h[:])
	}
	mu.Lock()
	if route.Sent() > 0 {
		reached[modelHost] = true
	}
	p.Hosts, p.RefusedHosts = r.scrubAll(slices.Sorted(maps.Keys(reached))), r.scrubAll(slices.Sorted(maps.Keys(refused)))
	p.ListsCut = p.ListsCut || cut
	mu.Unlock()
	if r.phases != nil {
		r.phases.lap(&r.phases.PatchOut, &lapAt)
	}
	em.send(Event{Kind: EventPatch, Patch: p})
	if stopped {
		em.send(Event{Kind: EventCancelled, Text: "stopped on request; the partial patch is kept"})
	}
	return text, code, runErr
}

// agentRun runs the claude CLI at /work. The credential never enters the sandbox: the CLI
// sends its API calls to the gate's address in the guest (wire.ProxyAddr) with the
// route's per-run token, which is good for nothing once the run ends. Every event is
// still scrubbed of the credential.
func (r sandboxRun) agentRun(ctx, actx context.Context, sb sandbox.Sandbox, em *emitter) (string, *int, []string, error) {
	argv := append([]string{"/bin/sh", "-c", `exec "$0" "$@" < ` + guestPrompt, "claude"}, r.agent.args(r.task, true)...)
	env := []string{"HOME=" + sandbox.GuestHome, guestPath, "LANG=C.UTF-8", RunEnv + "=1",
		"DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
		"ANTHROPIC_BASE_URL=http://" + wire.ProxyAddr, r.cred.env(r.token)}
	if r.mcpToken != "" {
		// ahto's MCP at the gate's /ahto/mcp with the route's token: the one server the
		// guest has (--strict-mcp-config is in args). The ahto session stays on the host.
		argv = append(argv, "--mcp-config", claudeMCP(map[string]MCPServer{"ahto": {
			URL: "http://" + wire.ProxyAddr + mcpPrefix + "mcp", Headers: map[string]string{"Authorization": "Bearer " + r.mcpToken},
		}}))
	}
	ps := &sandboxParser{claudeParser: claudeParser{names: map[string]string{}, noCost: !r.agent.anthropicAPI()}, scrub: r.scrub}
	pr, pw := io.Pipe()
	fed := make(chan error, 1)
	go func() {
		listening, err := feed(pr, ps, em)
		if !listening || err != nil {
			_, _ = io.Copy(io.Discard, pr)
		}
		fed <- err
	}()
	errTail := &tail.Buffer{Max: stderrTail}
	started := time.Now()
	code, execErr := sb.Exec(actx, sandbox.ExecRequest{
		Argv: argv, Env: env, UID: sandbox.GuestUser, GID: sandbox.GuestUser, Timeout: r.agent.cfg.Timeout,
	}, func(e sandbox.Event) {
		switch e.Type {
		case sandbox.EventStdout:
			_, _ = pw.Write(e.Data)
		case sandbox.EventStderr:
			_, _ = errTail.Write(e.Data)
		}
	})
	_ = pw.Close()
	scanErr := <-fed
	text, runErr := ps.result()
	switch {
	case ctx.Err() != nil:
		return "", nil, nil, ctx.Err()
	case r.stopped():
		// Stopped on request: the command was killed, and what it wrote is collected next.
		return "", nil, ps.commands, nil
	case execErr != nil:
		return "", nil, nil, fmt.Errorf("agent: starting claude: %w", execErr)
	case scanErr != nil:
		runErr = fmt.Errorf("agent: reading output: %w", scanErr)
	case runErr != nil && !errors.Is(runErr, errNoResult):
		// The CLI reported its own error.
	case code == wire.ExitKilled && r.agent.cfg.Timeout > 0 && time.Since(started) >= r.agent.cfg.Timeout:
		// The guest killed the command (SIGKILL) at its timeout. The host clock started
		// before the guest's, so the elapsed time alone is not proof: a plain failure ending
		// just before the limit has another exit code.
		runErr = timeoutError(settingKey(r.agent.name, r.agent.kind), r.agent.cfg.Timeout)
	case code != 0:
		runErr = fmt.Errorf("agent: claude exited with %d%s", code, errTail.Suffix())
	}
	if runErr != nil {
		text = ""
	}
	return text, &code, ps.commands, runErr
}

// exec runs a setup command at /work as the guest user and keeps its stdout; it fails
// on a non-zero exit, with the end of stderr.
func (r sandboxRun) exec(ctx context.Context, sb sandbox.Sandbox, argv, env []string, timeout time.Duration, stdout *bytes.Buffer) error {
	errTail := &tail.Buffer{Max: stderrTail}
	code, err := sb.Exec(ctx, sandbox.ExecRequest{Argv: argv, Env: env, UID: sandbox.GuestUser, GID: sandbox.GuestUser, Timeout: timeout},
		func(e sandbox.Event) {
			switch e.Type {
			case sandbox.EventStdout:
				if stdout.Len() < 1<<20 {
					stdout.Write(e.Data)
				}
			case sandbox.EventStderr:
				_, _ = errTail.Write(e.Data)
			}
		})
	switch {
	case err != nil:
		return err
	case code != 0:
		return fmt.Errorf("exit %d%s", code, errTail.Suffix())
	}
	return nil
}

// secrets are the values of this run that must never reach an event, an error or a list:
// the model credential, the route's and the MCP route's per-run tokens, and the run's ahto
// session. redact.Values masks each as echoed, JSON-escaped or URL-encoded.
func (r sandboxRun) secrets() []string {
	return []string{r.cred.value, r.token, r.mcpToken, r.mcpSess}
}

// scrub takes the run's secrets, and any secret secscan knows, out of text.
func (r sandboxRun) scrub(text string) string {
	return secscan.Redact(redact.Values(text, r.secrets()))
}

// scrubAll scrubs each of list in place and answers it.
func (r sandboxRun) scrubAll(list []string) []string {
	for i, s := range list {
		list[i] = r.scrub(s)
	}
	return list
}

// sizeAndSum reads the last two lines of the collect script: the diff's size, then
// sha256sum's line.
func sizeAndSum(out string) (int64, string, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return 0, "", fmt.Errorf("unexpected output %q", out)
	}
	size, err := strconv.ParseInt(strings.TrimSpace(lines[len(lines)-2]), 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("diff size: %w", err)
	}
	sum, _, _ := strings.Cut(strings.TrimSpace(lines[len(lines)-1]), " ")
	if len(sum) != sha256.Size*2 {
		return 0, "", fmt.Errorf("diff hash %q", sum)
	}
	return size, sum, nil
}

// sandboxParser is the claude parser for a sandboxed run: it scrubs every event of the
// credential and keeps the shell commands the agent ran.
type sandboxParser struct {
	claudeParser
	scrub    func(string) string
	mu       sync.Mutex
	commands []string
}

func (p *sandboxParser) line(b []byte) []Event {
	evs := p.claudeParser.line(b)
	for i := range evs {
		e := &evs[i]
		e.Text = p.scrub(e.Text)
		t := e.Tool
		if t == nil {
			continue
		}
		t.Output = p.scrub(t.Output)
		if len(t.Input) > 0 {
			if s := p.scrub(string(t.Input)); s != string(t.Input) {
				t.Input = scrubbedJSON(s)
			}
		}
		if e.Kind == EventToolCall && t.Name == "Bash" {
			var in struct {
				Command string `json:"command"`
			}
			if json.Unmarshal(t.Input, &in) == nil && in.Command != "" {
				p.mu.Lock()
				if len(p.commands) <= maxCommands { // one more says the list was cut
					p.commands = append(p.commands, words.Clip(in.Command, maxCommand))
				}
				p.mu.Unlock()
			}
		}
	}
	return evs
}

func (p *sandboxParser) result() (string, error) {
	text, err := p.claudeParser.result()
	switch {
	case errors.Is(err, errNoResult):
		return "", err // keep it, so a non-zero exit is reported with its status
	case err != nil:
		return "", errors.New(p.scrub(err.Error()))
	}
	return p.scrub(text), nil
}

// scrubbedJSON is a tool input after scrubbing, kept as JSON: the mask is plain text,
// so the input stays valid, but a redaction that broke it is sent as a JSON string.
func scrubbedJSON(s string) json.RawMessage {
	if json.Valid([]byte(s)) {
		return json.RawMessage(s)
	}
	b, _ := json.Marshal(s)
	return b
}

// Check proves a patch that came back from a peer is the diff the peer summed and starts
// from commit, the commit the run asked for, so --patch and --apply never write a diff
// that was changed on the way or made against another tree.
func (p *Patch) Check(commit string) error {
	h := sha256.Sum256(p.Diff)
	if sum := hex.EncodeToString(h[:]); !strings.EqualFold(sum, p.DiffSHA256) {
		return fmt.Errorf("the diff does not match its sha256: %s came, the diff sums to %s", p.DiffSHA256, sum)
	}
	want, _, err := git.ParseOID(commit)
	if err != nil {
		return fmt.Errorf("the commit the run asked for: %w", err)
	}
	if base, _, err := git.ParseOID(p.BaseCommit); err != nil || base != want {
		return fmt.Errorf("the patch starts from %q, not from %s, the commit the run asked for", p.BaseCommit, want)
	}
	return nil
}

// fetchMax caps the disk a dispatch fetch may use: twice the tree a run may copy, room
// for the pack, its index and git's temporary files.
const fetchMax = 2 * wire.MaxCopy

// capDisk runs fn with a context that is cancelled once the files under dir pass limit
// bytes (limit), checked every interval; over says whether that happened. A fetch from a stranger's
// URL must not fill the peer's disk, and git has no byte limit of its own.
func capDisk(ctx context.Context, dir string, limit int64, every time.Duration, fn func(context.Context) error) (over bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var hit atomic.Bool
	done := make(chan struct{})
	go func() {
		tick.Until(ctx, every, done, func(context.Context) bool {
			if git.MirrorBytes(dir) > limit {
				hit.Store(true)
				cancel()
				return false
			}
			return true
		})
	}()
	err = fn(ctx)
	close(done)
	return hit.Load() || git.MirrorBytes(dir) > limit, err
}

// fetchTree fetches commit from repo into a throwaway mirror and answers its tree as a
// tar, with no .git. Nothing of the caller's disk is used: the peer fetches by URL with
// its own logins, and local paths are refused.
func fetchTree(ctx context.Context, repo, commit string) ([]byte, error) {
	n, err := git.NormalizeURL(repo)
	if err != nil {
		return nil, err
	}
	oid, format, err := git.ParseOID(commit)
	if err != nil {
		return nil, err
	}
	var s git.Settings
	s.SetDefaults()
	s.AllowLocal, s.NoRedirects = false, true
	r, err := git.NewRunner(s, git.Target{Scheme: n.Scheme, Host: n.Host, Path: n.Path})
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "ahto-dispatch-*")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	gitDir := filepath.Join(dir, "repo.git")
	if err := r.InitMirror(ctx, gitDir, format); err != nil {
		return nil, err
	}
	over, err := capDisk(ctx, dir, fetchMax, time.Second/5, func(ctx context.Context) error {
		return r.FetchCommit(ctx, gitDir, n.FetchURL, oid, "refs/ahto/dispatch", nil, 1)
	})
	if over {
		return nil, fmt.Errorf("the fetch of %s is over %d bytes on disk", commit, fetchMax)
	}
	if err != nil {
		return nil, err
	}
	// The whole tree: no export-ignore or export-subst from the repository's attributes.
	if err := os.MkdirAll(filepath.Join(gitDir, "info"), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(gitDir, "info", "attributes"), []byte("* -export-ignore -export-subst\n"), 0o600); err != nil {
		return nil, err
	}
	cmd := r.Command(ctx, gitDir, "archive", "--format=tar", string(oid))
	out := &capbuf.Buffer{Max: wire.MaxCopy, Fail: true}
	errTail := &tail.Buffer{Max: stderrTail}
	cmd.Stdout, cmd.Stderr = out, errTail
	if err := cmd.Run(); err != nil {
		if out.Over() {
			return nil, fmt.Errorf("the tree of %s is over %d bytes", commit, wire.MaxCopy)
		}
		return nil, fmt.Errorf("git archive: %w%s", err, errTail.Suffix())
	}
	return out.Bytes(), nil
}

// mcpPrefix is where the guest finds ahto's MCP on the gate: http://127.0.0.1:3128/ahto/mcp.
const mcpPrefix = "/ahto/"

// MCPUpstream is the URL the /ahto/ route forwards to: the gateway at base, read-only on the
// one repository, pinned (?tools=core&repo=&pin=1). The history bench probes the same URL
// to prove what a run's MCP serves (RFC 0031, issue 1355), so the two cannot drift.
func MCPUpstream(base, repo string) string {
	q := url.Values{"tools": {"core"}, "repo": {repo}, "pin": {"1"}}
	return strings.TrimSuffix(base, "/") + "?" + q.Encode()
}

// mcpRoute is the route to the gateway's /mcp, read-only on the run's one repository
// (?tools=core&repo=&pin=1, chunk 1). Its token is its own, not the model route's. The
// ahto session the host sets on the way out is the per-run credential (chunk 3, mcpSess);
// with identity off there is none and the route adds none. Only the path /mcp is forwarded.
func (r sandboxRun) mcpRoute(ctx context.Context) (*egress.Handler, error) {
	route := egress.Route{
		Upstream: MCPUpstream(r.mcpBase, r.repo), Header: "Authorization", Path: "/mcp",
		Send: protocol.SessionHeader, Value: r.mcpSess, NoCredential: r.mcpSess == "",
	}
	h, err := egress.NewHandler(ctx, route)
	if err != nil {
		return nil, fmt.Errorf("the MCP route: %w", err)
	}
	return h, nil
}

// hostFullStatus is the refusal of a run whose sandbox would pass the sandbox host's total
// memory or disk cap: ResourceExhausted with an ErrorInfo whose reason is sandbox.ReasonHostFull
// or ReasonDiskFull (sandbox.RefusalReason), so
// a caller tests the reason and sees a refusal, not an out-of-memory kill.
func hostFullStatus(err error) error {
	return protocol.ReasonStatus(codes.ResourceExhausted, sandbox.RefusalReason(err), words.Printable(err.Error()), nil)
}
