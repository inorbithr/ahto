package history

// The fix family asks an agent to repair a real bug of a public repository and grades the
// result by running the tests the upstream fix commit added (Study 0009, issue 1220). The
// plain and ahto git arms run it unchanged except for two things: the agent also has Edit and
// Write, and each run works in its own copy of the clone, because the run changes it.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
)

// fixTestTimeout bounds the grading run of a task's tests.
const fixTestTimeout = 10 * time.Minute

// runFix is run for a fix task: a private copy of the clone, the agent in it, the tests, and
// the copy removed. There is no clone check: the run is meant to change the files.
func (b *bench) runFix(ctx context.Context, rec Record, t Task, at agent.Task, a agent.Agent) (Record, error) {
	dir, err := os.MkdirTemp(b.f.Work, "fix-")
	if err != nil {
		return rec, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if out, err := exec.CommandContext(ctx, "git", "clone", "-q", "--no-hardlinks", b.clones[t.RepoID], dir).CombinedOutput(); err != nil { //nolint:gosec // git with paths the bench made
		return rec, fmt.Errorf("copying the clone: %w: %s", err, shorten(string(out), 200))
	}
	at.Dir = dir
	return b.execute(ctx, rec, t, at, a, nil)
}

// gradeFix puts the fix commit's test files over the run's copy and runs the task's test
// command there. It passes when the command exits zero; the answer is what it printed last.
func (b *bench) gradeFix(ctx context.Context, t Task, dir string) (string, bool) {
	mirror := mirrorOf(b.f.Lake, t).dir
	for _, p := range t.Tests {
		blob, err := exec.CommandContext(ctx, "git", "-C", mirror, "show", t.Fix+":"+p).Output() //nolint:gosec // git with the task's own paths
		if err != nil {
			return "no test file " + p + " at the fix: " + err.Error(), false
		}
		dst := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return err.Error(), false
		}
		if err := os.WriteFile(dst, blob, 0o644); err != nil { //nolint:gosec // a source file of a clone
			return err.Error(), false
		}
	}
	ctx, cancel := context.WithTimeout(ctx, fixTestTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "-c", t.TestCmd) //nolint:gosec // the task's own command
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return tail(strings.TrimSpace(out.String()), 600), err == nil
}

// FixPeer sends the with-ahto arm (files_git_ahto) of the fix family to a peer's sandbox
// through DispatchFix (RFC 0031, issue 1347) instead of running claude on this host. The
// without-ahto arm (files_git) keeps runFix. Zero Peer is the host path for both arms.
type FixPeer struct {
	Peer    string // a peer of agents.dispatch.peers: the choice of the arm's place
	LakeDir string // a new folder: one lake per task inside it, each cut at that task's base; never the bench's own
	// The scratch peer (RFC 0031, issue 1355): for each run the bench starts `Bin serve` on a free
	// loopback port with its own data folder, whose lake is the task's cut and nothing else, proves
	// it with ProbeServed, sends the run to it, and kills it and waits for it afterwards. Config is
	// a config file of the real peer's agents settings (sandbox_mcp on, firecracker); PeerID is the
	// node id the scratch gateway answers to, and P2PDir holds its node keys and membership, copied
	// into the scratch data folder. Bin empty is this very binary; without a launcher -peer is refused.
	Bin    string
	Config string
	P2PDir string
	PeerID string
	Dial   func(addr string) (RunStreamer, func(), error)                     // tests set it; empty dials the scratch gateway's gRPC
	Launch func(ctx context.Context, dir string, t Task) (*servedPeer, error) // tests set it; empty is startScratch
	// OpenLake gives the lake of a task; tests set it, empty opens LakeDir/<task id>.
	OpenLake func(ctx context.Context, taskID string) (*lake.Lake, error)
}

// fixCut is the peer's lake of one task: cut at the task's base, so the base is in it and the
// fix and everything after it is not (a shared lake cut at a newer base would hold an older
// task's fix). err is why the cut was refused, as a leak: the task is then recorded as refused.
type fixCut struct {
	lake   *lake.Lake
	mirror string
	err    error
	dir    string      // the scratch peer's data folder for this cut
	mu     *sync.Mutex // one scratch gateway per cut at a time: it holds the lake
}

// fixPeerRun is FixPeer once set up: one cut per task.
type fixPeerRun struct {
	FixPeer
	cuts  map[string]*fixCut // task id to its cut
	close func()
}

// ErrRefusedRun marks a run the bench refused to start: the lake leaks the fix or holds no
// base. It is recorded with outcome "refused", is neither a pass nor a fail, and does not
// count toward the stop after three failures.
var ErrRefusedRun = errors.New("run refused")

// setupFixPeer cuts one lake per fix task, each with CutLake at the task's own base commit, so
// every task has its base in the peer's lake and none has its fix. It does nothing when no peer
// is set or no fix task is selected. A leak found while cutting is kept and refuses that task's
// runs (a refused row); any other failure stops the setup.
func (b *bench) setupFixPeer(ctx context.Context, ts []Task) error {
	fp := b.f.FixPeer
	if fp.Peer == "" {
		return nil
	}
	var fixes []Task
	for _, t := range ts {
		if t.Family == Fix {
			fixes = append(fixes, t)
		}
	}
	if len(fixes) == 0 {
		return nil
	}
	if fp.Launch == nil && fp.Bin == "" {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("-peer needs a scratch gateway to serve the per-task cut (issue 1355): %w", err)
		}
		fp.Bin = exe
		b.f.FixPeer.Bin = exe
	}
	if fp.Launch == nil && fp.PeerID == "" {
		return errors.New("-peer needs -peer-id: the node id the scratch gateway answers to, as `ahto p2p id` prints it on the peer")
	}
	if !contains(b.f.Arms, FilesGitAhto) {
		return errors.New("-peer sends the files_git_ahto arm of the fix family to the peer: add that arm")
	}
	r := &fixPeerRun{FixPeer: fp, cuts: map[string]*fixCut{}, close: func() {}}
	open := fp.OpenLake
	if open == nil {
		if fp.LakeDir == "" {
			return errors.New("-peer needs -peer-lake: a new folder for the peer's lakes, cut before the fixes")
		}
		if abs, _ := filepath.Abs(fp.LakeDir); abs == b.lakeAbs {
			return errors.New("-peer-lake is the bench's lake, which holds the fix commits: use a new one")
		}
		open = func(ctx context.Context, id string) (*lake.Lake, error) {
			var s lake.Settings
			s.SetDefaults()
			s.Dir = filepath.Join(fp.LakeDir, id, "ahto", "lake") // the scratch gateway's own XDG_DATA_HOME is LakeDir/<id>
			return lake.Open(ctx, s, lake.Write)
		}
	}
	r.close = func() {
		for _, c := range r.cuts {
			if c.lake != nil {
				_ = c.lake.Close()
			}
			if c.dir != "" {
				_ = os.RemoveAll(c.dir)
			}
		}
	}
	closeAll := r.close
	for _, t := range fixes {
		l, err := open(ctx, t.ID)
		if err != nil {
			closeAll()
			return err
		}
		m, err := CutLake(ctx, l, FixTask{ID: t.ID, RepoURL: repoURL(t), Source: mirrorOf(b.f.Lake, t).dir, Base: t.Commit, Fix: t.Fix})
		if err != nil && !errors.Is(err, ErrLeak) {
			_ = l.Close()
			closeAll()
			return fmt.Errorf("cutting the peer's lake for %s: %w", t.ID, err)
		}
		c := &fixCut{lake: l, mirror: m, err: err, mu: &sync.Mutex{}}
		if fp.OpenLake == nil {
			c.dir = filepath.Join(fp.LakeDir, t.ID)
		}
		// The scratch gateway holds the lake while it runs (one process on a DuckDB file), so the
		// bench lets go of it: CutLake has already refused a lake that holds the fix, and
		// ProbeServed checks what the gateway serves before every run.
		_ = l.Close()
		c.lake = nil
		r.cuts[t.ID] = c
	}
	b.peer = r
	return nil
}

// repoURL is the https URL the peer's lake and sandbox know a task's repository by.
func repoURL(t Task) string { return "https://github.com/" + t.Repo + ".git" }

// runStreamer is the gateway connection as a RunStreamer.
type runStreamer struct{ conn grpc.ClientConnInterface }

func (s runStreamer) Run(ctx context.Context, in *agentv1.RunRequest, opts ...grpc.CallOption) (grpc.ServerStreamingClient[agentv1.RunResponse], error) {
	return agentv1.NewAgentServiceClient(s.conn).Run(ctx, in, opts...)
}

// dispatchFix is runFix for the with-ahto arm on a peer: DispatchFix with the fix family's own
// gradeFix as the grader, and rec filled from what came back. An error is infra (not recorded),
// a leak and a peer without sandbox_mcp included.
func (b *bench) dispatchFix(ctx context.Context, rec Record, t Task) (Record, error) {
	refuse := func(err error) (Record, error) {
		rec.Outcome, rec.Error = OutcomeRefused, err.Error()
		return rec, fmt.Errorf("%w: %w", ErrRefusedRun, err)
	}
	cut, ok := b.peer.cuts[t.ID]
	if !ok {
		return refuse(fmt.Errorf("%s has no cut of the peer's lake", t.ID))
	}
	if cut.err != nil {
		return refuse(cut.err)
	}
	if b.f.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, b.f.Timeout)
		defer cancel()
	}
	cut.mu.Lock()
	defer cut.mu.Unlock()
	launch := b.peer.Launch
	if launch == nil {
		launch = func(ctx context.Context, dir string, t Task) (*servedPeer, error) {
			return startScratch(ctx, b.peer.FixPeer, dir, t)
		}
	}
	// The probe runs inside launch, before any run, on the address the run's route is built from.
	sp, err := launch(ctx, cut.dir, t)
	if errors.Is(err, ErrNotServed) {
		return refuse(err)
	}
	if err != nil {
		return rec, err
	}
	defer sp.stop()
	if tok := writeToken(b.f); tok != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, protocol.WriteHeader, tok)
	}
	start := time.Now()
	res, err := DispatchFix(ctx, FixDispatch{
		Client: sp.client, Peer: b.peer.Peer, Model: b.f.Model, MaxTurns: b.f.MaxTurns,
		Served: true, Mirror: cut.mirror, Clone: b.clones[t.RepoID], Work: b.f.Work, Git: b.gitSettings(),
	}, FixTask{ID: t.ID, RepoURL: repoURL(t), Source: cut.mirror, Base: t.Commit, Fix: t.Fix, Prompt: t.Prompt()},
		func(ctx context.Context, dir string) (string, bool) { return b.gradeFix(ctx, t, dir) })
	rec.Seconds, rec.Usage, rec.Reply = time.Since(start).Seconds(), res.Usage, tail(res.Summary, 600)
	if errors.Is(err, ErrLeak) {
		return refuse(err)
	}
	if err != nil {
		return rec, err
	}
	rec.Answer, rec.Pass = res.Answer, res.Pass
	return rec, nil
}

// gitSettings is how the cut's patch is applied: the lake defaults, as the cut lake had.
func (b *bench) gitSettings() git.Settings {
	var s lake.Settings
	s.SetDefaults()
	return s.Git
}
