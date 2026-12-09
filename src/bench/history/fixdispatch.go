package history

// A fix task run through the dispatch (issue 1347, Study 0009, RFC 0030): the same call as
// `ahto agent run --on <peer> --mcp`, so the run is in the peer's sandbox with ahto's MCP
// (the pin, the route, the credential, the opt-in and the expiry of issues 1295 to 1314 are
// reached), and the diff that comes back is graded on a clean copy by the fix family's own
// grader. Nothing here grades: the caller passes the grader (runFix's gradeFix).
//
// The peer must allow ahto's MCP for sandboxed runs: Mcp true here is only half of the AND of
// issue 1313, and a peer with agents.claude.sandbox_mcp off refuses the run with
// FAILED_PRECONDITION; DispatchFix turns that into ErrPeerMCP.
//
// The peer's lake must not hold the fix. CutLake builds the run's repository from a copy of
// the source cut at the task's base commit, and DispatchFix refuses a lake whose mirror
// still reaches the fix commit.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/syncer"
	"github.com/inorbithr/ahto/src/workspace"
)

// ErrLeak is a lake that reaches the upstream fix commit: the MCP history could show the answer.
var ErrLeak = errors.New("the lake reaches the fix commit")

// ErrPeerMCP is a peer that refused the run's MCP: set agents.claude.sandbox_mcp on that peer.
var ErrPeerMCP = errors.New("the peer refused ahto's MCP for the run: turn agents.claude.sandbox_mcp on at that peer")

// peerErr names the peer setting when err is the peer's refusal of the run's MCP.
func peerErr(peer string, err error) error {
	if st, ok := status.FromError(err); (ok && st.Code() == codes.FailedPrecondition || !ok) && strings.Contains(err.Error(), "sandbox_mcp") {
		return fmt.Errorf("peer %s: %w", peer, ErrPeerMCP)
	}
	return err
}

// FixTask is what the dispatch of a fix task needs. The fix family's Task maps onto it: its
// repository's URL, its Commit as Base, its Fix, its Text as Prompt.
type FixTask struct {
	ID      string
	RepoURL string // an https or ssh URL: the identity the peer's lake and sandbox know the repository by
	Source  string // a git directory (clone or lake mirror) that holds Base and Fix
	Base    string // the full hash the run starts from: the fix's parent, or the oldest task commit of a batch
	Fix     string // the upstream fix commit, which no lake the run can read may reach
	Prompt  string
}

// FixGrader grades a folder holding the run's result: the answer it prints and whether the
// task passes. It is the fix family's gradeFix over a task, so there is one grader.
type FixGrader func(ctx context.Context, dir string) (answer string, pass bool)

// RunStreamer is the part of agentv1.AgentServiceClient a dispatch uses.
type RunStreamer interface {
	Run(ctx context.Context, in *agentv1.RunRequest, opts ...grpc.CallOption) (grpc.ServerStreamingClient[agentv1.RunResponse], error)
}

// FixDispatch is how the runs go out.
type FixDispatch struct {
	Client    RunStreamer
	Peer      string // a peer of agents.dispatch.peers
	Model     string
	MaxTurns  int
	EditPaths []string
	Lake      *lake.Lake   // the lake the peer serves the run's repository from (its commits table is checked)
	Mirror    string       // the lake mirror of the run's repository, as CutLake answered it
	Clone     string       // a clean clone at Base: each grading works in a copy of it
	Work      string       // where the copies go ("" the temp folder)
	Git       git.Settings // how the patch is applied
	// Prefetch, when set, runs in the clean copy before the patch is applied: what the grader
	// needs from the network is fetched there, never on code the agent wrote.
	Prefetch func(ctx context.Context, dir string) error
	// Drop, when set, is called with the copy's folder after grading, to remove what Prefetch
	// and the grader made for it (their HOME).
	Drop func(dir string)
}

// drop calls Drop, if set.
func (d FixDispatch) drop(dir string) {
	if d.Drop != nil {
		d.Drop(dir)
	}
}

// FixResult is one dispatched run, graded.
type FixResult struct {
	RunID   string
	Answer  string
	Pass    bool
	Diff    []byte
	Usage   agent.Usage
	Summary string // the agent's closing text
}

// gitDir runs git in dir.
func gitDir(ctx context.Context, dir string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...).CombinedOutput() //nolint:gosec // git with arguments the bench builds
	return strings.TrimSpace(string(out)), err
}

// NoLeak answers ErrLeak when the mirror holds the fix commit at all, reachable or not: a
// mirror a full crawl made once keeps the commit though a later crawl moved its refs.
func NoLeak(ctx context.Context, mirror, fix string) error {
	if _, err := os.Stat(mirror); err != nil {
		return fmt.Errorf("no lake mirror to check for the fix commit: %w", err)
	}
	if _, _, err := git.ParseOID(fix); err != nil {
		return fmt.Errorf("the fix commit: %w", err)
	}
	if _, err := gitDir(ctx, mirror, "cat-file", "-e", fix+"^{commit}"); err == nil {
		return fmt.Errorf("%w: %s holds %s", ErrLeak, filepath.Base(mirror), fix)
	}
	return nil
}

// NoLeakLake answers ErrLeak when any repository of the lake has the fix commit in its
// commits rows, whatever its mirror holds: a pruned mirror can sit under rows that name it.
func NoLeakLake(ctx context.Context, l *lake.Lake, fix string) error {
	e, err := query.Open(ctx, l)
	if err != nil {
		return err
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(ctx, "SELECT 1 FROM repo_commits WHERE commit_oid = ? LIMIT 1", strings.ToLower(fix))
	if err != nil {
		return err
	}
	if len(res.Rows) > 0 {
		return fmt.Errorf("%w: the commits of the lake hold %s", ErrLeak, fix)
	}
	return nil
}

// CutLake crawls ft.Source cut at ft.Base into l as the repository ft.RepoURL names, derives
// the read models, and checks the result with NoLeak. It answers the mirror to pass as
// FixDispatch.Mirror. The cut is a bare copy with Base and its ancestors only, made in a
// temp folder and removed. A repository the lake already holds in full stays full, and then
// the check refuses it: remove it or use a new lake.
func CutLake(ctx context.Context, l *lake.Lake, ft FixTask) (string, error) {
	tmp, err := os.MkdirTemp("", "cut-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	cut := filepath.Join(tmp, "cut.git")
	for _, a := range [][]string{
		{"init", "-q", "--bare", "-b", "main", cut},
		{"-C", ft.Source, "push", "-q", "--no-tags", cut, ft.Base + ":refs/heads/main"},
	} {
		if out, err := exec.CommandContext(ctx, "git", a...).CombinedOutput(); err != nil { //nolint:gosec // git with arguments the bench builds
			return "", fmt.Errorf("cutting the mirror at %s: git %s: %w: %s", ft.Base, a[0], err, shorten(string(out), 200))
		}
	}
	if err := NoLeak(ctx, cut, ft.Fix); err != nil {
		return "", fmt.Errorf("the cut at %s: %w", ft.Base, err)
	}
	in, err := crawl.ResolveInput(l.Settings(), cut)
	if err != nil {
		return "", err
	}
	// The cut is fetched from its folder but filed under the URL, the identity the run names.
	u, err := git.NormalizeURL(ft.RepoURL)
	if err != nil {
		return "", fmt.Errorf("repo_url: %w", err)
	}
	res, _, err := syncer.RunRow(ctx, l, in.WithIdentity(u), crawl.Options{AhtoVersion: "bench"}, syncer.RefreshOptions{}, zerolog.Nop())
	if err != nil {
		return "", err
	}
	mirror, err := l.MirrorDir(res.RepoID)
	if err != nil {
		return "", err
	}
	if err := NoLeak(ctx, mirror, ft.Fix); err != nil {
		return "", err
	}
	if err := NoLeakLake(ctx, l, ft.Fix); err != nil {
		return "", err
	}
	return mirror, nil
}

// DispatchFix runs ft on the peer with ahto's MCP, takes the patch the run returns and
// grades it on a clean copy of d.Clone. It refuses first when the lake leaks the fix.
func DispatchFix(ctx context.Context, d FixDispatch, ft FixTask, grade FixGrader) (FixResult, error) {
	var res FixResult
	if err := NoLeak(ctx, d.Mirror, ft.Fix); err != nil {
		return res, err
	}
	if d.Lake == nil {
		return res, errors.New("no lake to check for the fix commit")
	}
	if err := NoLeakLake(ctx, d.Lake, ft.Fix); err != nil {
		return res, err
	}
	stream, err := d.Client.Run(ctx, &agentv1.RunRequest{
		Name: agent.Claude, Prompt: ft.Prompt, Model: d.Model, MaxTurns: int32(d.MaxTurns), //nolint:gosec // a small flag value
		On: d.Peer, RepoUrl: ft.RepoURL, Commit: ft.Base, EditPaths: d.EditPaths, Mcp: true,
	})
	if err != nil {
		return res, peerErr(d.Peer, err)
	}
	var patch *agent.Patch
	var failed error
	for {
		m, err := stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return res, peerErr(d.Peer, err)
		}
		if res.RunID == "" {
			res.RunID = m.GetRunId()
		}
		e := agent.EventFromPB(m.GetEvent())
		switch e.Kind {
		case agent.EventPatch:
			patch = e.Patch
		case agent.EventUsage:
			if e.Usage != nil {
				res.Usage = *e.Usage
			}
		case agent.EventError:
			failed = peerErr(d.Peer, errors.New(agent.Printable(e.Text)))
		case agent.EventDone:
			res.Summary = e.Text
		}
	}
	if failed != nil {
		return res, fmt.Errorf("run %s: %w", res.RunID, failed)
	}
	if patch == nil {
		res.Answer = "the run returned no patch"
		return res, nil
	}
	if patch.Truncated {
		res.Answer = "the diff was too large to send"
		return res, nil
	}
	if err := patch.Check(ft.Base); err != nil {
		return res, fmt.Errorf("run %s: %w", res.RunID, err)
	}
	res.Diff = patch.Diff
	if len(patch.Diff) == 0 {
		res.Answer = "the run changed nothing"
		return res, nil
	}
	res.Answer, res.Pass, err = d.gradePatch(ctx, ft, patch, grade)
	return res, err
}

// gradePatch applies the patch to a copy of the clean clone, as runFix's copy, and grades it.
func (d FixDispatch) gradePatch(ctx context.Context, ft FixTask, p *agent.Patch, grade FixGrader) (string, bool, error) {
	dir, err := os.MkdirTemp(d.Work, "fixpatch-")
	if err != nil {
		return "", false, err
	}
	defer func() { _ = os.RemoveAll(dir); d.drop(dir) }()
	if out, err := exec.CommandContext(ctx, "git", "clone", "-q", "--no-hardlinks", d.Clone, dir).CombinedOutput(); err != nil { //nolint:gosec // git with paths the bench made
		return "", false, fmt.Errorf("copying the clone: %w: %s", err, shorten(string(out), 200))
	}
	if d.Prefetch != nil {
		if err := d.Prefetch(ctx, dir); err != nil {
			return "", false, err
		}
	}
	base, _, err := git.ParseOID(ft.Base)
	if err != nil {
		return "", false, err
	}
	r, err := git.NewRunner(d.Git, git.Target{})
	if err != nil {
		return "", false, err
	}
	if err := workspace.New(r, agent.MaxDiff).ApplyIn(ctx, dir, base, p.Diff, workspace.Scope{}); err != nil {
		return "the patch does not apply: " + shorten(err.Error(), 300), false, nil
	}
	answer, pass := grade(ctx, dir)
	return answer, pass, nil
}
