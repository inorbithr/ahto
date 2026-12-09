package history

// A fix task run through the dispatch (issue 1347, Study 0009, RFC 0030): the same call as
// `ahto agent run --on <peer> --mcp`, so the run is in the peer's sandbox with ahto's MCP
// (the pin, the route, the credential, the opt-in and the expiry of issues 1295 to 1314 are
// reached), and the diff that comes back is graded on a clean copy by the fix family's own
// grader. Nothing here grades: the caller passes the grader (runFix's gradeFix).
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

	"google.golang.org/grpc"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/workspace"
)

// ErrLeak is a lake that reaches the upstream fix commit: the MCP history could show the answer.
var ErrLeak = errors.New("the lake reaches the fix commit")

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
	Mirror    string       // the lake mirror of the run's repository, as CutLake answered it
	Clone     string       // a clean clone at Base: each grading works in a copy of it
	Work      string       // where the copies go ("" the temp folder)
	Git       git.Settings // how the patch is applied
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
	in.Remote.IdentityKey, in.Remote.Scheme, in.Remote.Host, in.Remote.Path = u.IdentityKey, u.Scheme, u.Host, u.Path
	res, err := crawl.Crawl(ctx, l, in, crawl.Options{AhtoVersion: "bench"})
	if err != nil {
		return "", err
	}
	if _, err := query.Derive(ctx, l); err != nil {
		return "", err
	}
	mirror, err := l.MirrorDir(res.RepoID)
	if err != nil {
		return "", err
	}
	if err := NoLeak(ctx, mirror, ft.Fix); err != nil {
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
	stream, err := d.Client.Run(ctx, &agentv1.RunRequest{
		Name: agent.Claude, Prompt: ft.Prompt, Model: d.Model, MaxTurns: int32(d.MaxTurns), //nolint:gosec // a small flag value
		On: d.Peer, RepoUrl: ft.RepoURL, Commit: ft.Base, EditPaths: d.EditPaths, Mcp: true,
	})
	if err != nil {
		return res, err
	}
	var patch *agent.Patch
	var failed error
	for {
		m, err := stream.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return res, err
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
			failed = errors.New(agent.Printable(e.Text))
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
	defer func() { _ = os.RemoveAll(dir) }()
	if out, err := exec.CommandContext(ctx, "git", "clone", "-q", "--no-hardlinks", d.Clone, dir).CombinedOutput(); err != nil { //nolint:gosec // git with paths the bench made
		return "", false, fmt.Errorf("copying the clone: %w: %s", err, shorten(string(out), 200))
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
