package history

// One fix task run in a sandbox of this machine, with no p2p peer identity (RFC 0031, "Why
// not the microVM"). It is DispatchFix with a LocalRunner in place of the peer's gateway: the
// same dispatch, the same patch check and the same grading (gradePatch), and only the patch
// crosses back. It also records the wall time of each phase, which is what a first real
// measurement of the microVM arm needs.
//
// The measurement needs a Linux host with KVM and the sandbox host running; it runs only
// where the coordinator allows host runs (scripts/scratch-run.sh).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"time"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/sandbox/firecracker"
)

// FixLocal asks the bench to run the with-ahto arm of the fix family in this machine's
// sandbox, without ahto's MCP (the guest holds the base tree only). Zero keeps the host.
type FixLocal struct {
	// HostSocket is the socket of the sandbox host (`ahto sandbox host`), the provider.
	HostSocket string
	// Runner is the runner; tests set it, empty opens HostSocket.
	Runner LocalStreamer
}

// Phases is the wall time of each phase of one local run, in seconds.
type Phases struct {
	Fetch    float64 `json:"fetch"`     // the tree's making on the host
	Boot     float64 `json:"boot"`      // the sandbox's creation
	CopyIn   float64 `json:"copy_in"`   // the tree and prompt in, and the unpack
	Agent    float64 `json:"agent"`     // the claude CLI
	PatchOut float64 `json:"patch_out"` // the diff collected and copied out
	Grade    float64 `json:"grade"`     // the copy of the clone, the patch applied, the tests
}

func secs(d time.Duration) float64 { return d.Seconds() }

// OpenLocalRunner opens the sandbox host at socket and returns the runner for s. It refuses,
// naming the requirement, where the sandbox cannot run (agent.ErrNoSandbox): no KVM, not Linux,
// no sandbox host.
func OpenLocalRunner(ctx context.Context, s agent.Settings, socket string, fetch func(ctx context.Context, repo, commit string) ([]byte, error)) (*agent.LocalRunner, error) {
	ready := func() error { return firecracker.PreflightError(firecracker.Preflight(s.Dispatch.Firecracker)) }
	if err := ready(); err != nil {
		return nil, fmt.Errorf("%w: %w", agent.ErrNoSandbox, err)
	}
	if err := checkHostSocket(socket); err != nil {
		return nil, err
	}
	p, err := firecracker.NewRemote(ctx, socket)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", agent.ErrNoSandbox, err)
	}
	return agent.NewLocalRunner(s, agent.LocalSandbox{Provider: p, Fetch: fetch})
}

// checkHostSocket requires the sandbox host's socket to be a Unix socket owned by root: the
// host runs VMs for whoever reaches it, so a path anyone could have made is refused. A
// symlink is refused too (Lstat does not follow it).
func checkHostSocket(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("%w: sandbox host socket: %w", agent.ErrNoSandbox, err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("sandbox host socket %s is a symlink: refused", path)
	}
	if fi.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("sandbox host socket %s is not a Unix socket: refused", path)
	}
	if !ownedByRoot(fi) {
		return fmt.Errorf("sandbox host socket %s is not owned by root: refused", path)
	}
	return nil
}

// archiveFrom is a Fetch of the tree of commit in the git directory src, as a tar with no
// .git. src holds the base and the fix; only the base's tree leaves it.
func archiveFrom(src string) func(ctx context.Context, repo, commit string) ([]byte, error) {
	return func(ctx context.Context, _, commit string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, "git", "-C", src, "archive", "--format=tar", commit) //nolint:gosec // git with a path and a hash the bench made
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git archive %s: %w", shorten(commit, 12), err)
		}
		return out, nil
	}
}

// LocalStreamer is a *agent.LocalRunner: the runs and the time of the last one.
type LocalStreamer interface {
	RunStreamer
	Phases() agent.Phases
}

// FixLocalRun is what RunFixLocal needs besides the task.
type FixLocalRun struct {
	Runner   LocalStreamer
	Model    string
	MaxTurns int
	Clone    string // a clean clone at the task's base, as FixDispatch.Clone
	Work     string
	Git      git.Settings // how the patch is applied
}

// RunFixLocal runs ft once in the local sandbox through DispatchFix and grades the patch with
// it. The phases are the runner's, plus Grade: from the end of the run to DispatchFix's return.
func RunFixLocal(ctx context.Context, r FixLocalRun, ft FixTask, grade FixGrader) (FixResult, Phases, error) {
	res, err := DispatchFix(ctx, FixDispatch{
		Client: r.Runner, Peer: "local", Model: r.Model, MaxTurns: r.MaxTurns,
		Clone: r.Clone, Work: r.Work, Git: r.Git, Local: true,
	}, ft, grade)
	back := time.Now()
	p := r.Runner.Phases()
	ph := Phases{Fetch: secs(p.Fetch), Boot: secs(p.Boot), CopyIn: secs(p.CopyIn), Agent: secs(p.Agent), PatchOut: secs(p.PatchOut)}
	if !p.Done.IsZero() {
		ph.Grade = back.Sub(p.Done).Seconds()
	}
	return res, ph, err
}

// setupFixLocal opens the local runner once when -local-sandbox is set and a fix task is
// selected. It refuses first where the sandbox cannot run.
func (b *bench) setupFixLocal(ctx context.Context, ts []Task) error {
	fl := b.f.FixLocal
	if fl.HostSocket == "" && fl.Runner == nil {
		return nil
	}
	if !slices.ContainsFunc(ts, func(t Task) bool { return t.Family == Fix }) {
		return nil
	}
	if b.f.FixPeer.Peer != "" {
		return errors.New("-local-sandbox and -peer both place the files_git_ahto arm: use one")
	}
	if !contains(b.f.Arms, FilesGitAhto) {
		return errors.New("-local-sandbox runs the files_git_ahto arm of the fix family: add that arm")
	}
	if fl.Runner == nil {
		s := agent.Settings{Enabled: true, Default: agent.Claude, Claude: b.f.Claude}
		s.SetDefaults()
		// A task's source is its own lake mirror, so the fetch is by commit in a mirror.
		src := map[string]string{}
		for _, t := range ts {
			src[t.Commit] = mirrorOf(b.f.Lake, t).dir
		}
		fetch := func(ctx context.Context, repo, commit string) ([]byte, error) {
			dir, ok := src[commit]
			if !ok {
				return nil, fmt.Errorf("no task starts at %s", commit)
			}
			return archiveFrom(dir)(ctx, repo, commit)
		}
		r, err := OpenLocalRunner(ctx, s, fl.HostSocket, fetch)
		if err != nil {
			return err
		}
		fl.Runner = r
	}
	b.local = &fl
	return nil
}

// localFix is runFix for the with-ahto arm in this machine's sandbox: RunFixLocal with the
// fix family's own gradeFix, and rec filled from what came back, phases included. An error is
// infra (not recorded).
func (b *bench) localFix(ctx context.Context, rec Record, t Task) (Record, error) {
	// Always cancelable: the cancel on return stops the run's goroutine and destroys the VM,
	// even when Timeout is 0 and the reader stopped early.
	var cancel context.CancelFunc
	if b.f.Timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, b.f.Timeout)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	start := time.Now()
	mir := mirrorOf(b.f.Lake, t).dir
	res, ph, err := RunFixLocal(ctx, FixLocalRun{
		Runner: b.local.Runner, Model: b.f.Model, MaxTurns: b.f.MaxTurns,
		Clone: b.clones[t.RepoID], Work: b.f.Work, Git: b.localGit(),
	}, FixTask{ID: t.ID, RepoURL: repoURL(t), Source: mir, Base: t.Commit, Fix: t.Fix, Prompt: t.Prompt()},
		func(ctx context.Context, dir string) (string, bool) { return b.gradeFix(ctx, t, dir) })
	rec.Seconds, rec.Usage, rec.Reply, rec.Phases = time.Since(start).Seconds(), res.Usage, tail(res.Summary, 600), &ph
	if err != nil {
		return rec, err
	}
	rec.Answer, rec.Pass = res.Answer, res.Pass
	return rec, nil
}

// localGit is how the patch is applied: the defaults, as the lake's settings give them.
func (b *bench) localGit() git.Settings {
	var s git.Settings
	s.SetDefaults()
	return s
}
