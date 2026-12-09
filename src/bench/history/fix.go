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
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/agent"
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
	Peer    string      // a peer of agents.dispatch.peers: the choice of the arm's place
	Gateway string      // the gateway that dispatches to the peer (gRPC address)
	LakeDir string      // the new lake the peer's run reads: cut at each repository's base, never the bench's own
	Client  RunStreamer // tests set it; empty dials Gateway
	Lake    *lake.Lake  // tests set it; empty opens LakeDir
}

// fixPeerRun is FixPeer once set up: the lake cut once per repository.
type fixPeerRun struct {
	FixPeer
	mirrors map[string]string // repo id to the mirror CutLake answered
	close   func()
}

// setupFixPeer cuts the peer's lake once per repository of the fix tasks, at the oldest task
// commit of the repository (RFC 0031): a task newer than that cut has no base in the lake and
// is refused by dispatchFix. It does nothing when no peer is set or no fix task is selected.
func (b *bench) setupFixPeer(ctx context.Context, ts []Task) error {
	fp := b.f.FixPeer
	if fp.Peer == "" {
		return nil
	}
	oldest := map[string]Task{}
	for _, t := range ts {
		if t.Family != Fix {
			continue
		}
		if o, ok := oldest[t.RepoID]; !ok || t.Date < o.Date {
			oldest[t.RepoID] = t
		}
	}
	if len(oldest) == 0 {
		return nil
	}
	if !contains(b.f.Arms, FilesGitAhto) {
		return errors.New("-peer sends the files_git_ahto arm of the fix family to the peer: add that arm")
	}
	r := &fixPeerRun{FixPeer: fp, mirrors: map[string]string{}, close: func() {}}
	if r.Lake == nil {
		if fp.LakeDir == "" {
			return errors.New("-peer needs -peer-lake: a new lake for the peer's runs, cut before the fixes")
		}
		if abs, _ := filepath.Abs(fp.LakeDir); abs == b.lakeAbs {
			return errors.New("-peer-lake is the bench's lake, which holds the fix commits: use a new one")
		}
		var s lake.Settings
		s.SetDefaults()
		s.Dir = fp.LakeDir
		l, err := lake.Open(ctx, s, lake.Write)
		if err != nil {
			return err
		}
		r.Lake, r.close = l, func() { _ = l.Close() }
	}
	if r.Client == nil {
		conn, err := protocol.Dial(fp.Gateway, nil)
		if err != nil {
			r.close()
			return err
		}
		r.Client = runStreamer{conn}
		c := r.close
		r.close = func() { _ = conn.Close(); c() }
	}
	for id, t := range oldest {
		m, err := CutLake(ctx, r.Lake, FixTask{ID: t.ID, RepoURL: repoURL(t), Source: mirrorOf(b.f.Lake, t).dir, Base: t.Commit, Fix: t.Fix})
		if err != nil {
			r.close()
			return fmt.Errorf("cutting the peer's lake for %s: %w", t.Repo, err)
		}
		r.mirrors[id] = m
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
	mirror := b.peer.mirrors[t.RepoID]
	if out, err := exec.CommandContext(ctx, "git", "-C", mirror, "cat-file", "-e", t.Commit+"^{commit}").CombinedOutput(); err != nil { //nolint:gosec // git with the bench's own paths
		return rec, fmt.Errorf("%s: its base %s is newer than the cut of the peer's lake: %s", t.ID, t.Commit, shorten(string(out), 120))
	}
	if b.f.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, b.f.Timeout)
		defer cancel()
	}
	if tok := writeToken(b.f); tok != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, protocol.WriteHeader, tok)
	}
	start := time.Now()
	res, err := DispatchFix(ctx, FixDispatch{
		Client: b.peer.Client, Peer: b.peer.Peer, Model: b.f.Model, MaxTurns: b.f.MaxTurns,
		Lake: b.peer.Lake, Mirror: mirror, Clone: b.clones[t.RepoID], Work: b.f.Work, Git: b.peer.Lake.Settings().Git,
	}, FixTask{ID: t.ID, RepoURL: repoURL(t), Source: mirror, Base: t.Commit, Fix: t.Fix, Prompt: t.Prompt()},
		func(ctx context.Context, dir string) (string, bool) { return b.gradeFix(ctx, t, dir) })
	rec.Seconds, rec.Usage, rec.Reply = time.Since(start).Seconds(), res.Usage, tail(res.Summary, 600)
	if err != nil {
		return rec, err
	}
	rec.Answer, rec.Pass = res.Answer, res.Pass
	return rec, nil
}
