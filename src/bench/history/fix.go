package history

// The fix family asks an agent to repair a real bug of a public repository and grades the
// result by running the tests the upstream fix commit added (Study 0009, issue 1220). The
// plain and ahto git arms run it unchanged except for two things: the agent also has Edit and
// Write, and each run works in its own copy of the clone, because the run changes it.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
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
	defer func() { _ = os.RemoveAll(dir); b.dropHome(dir) }()
	if out, err := exec.CommandContext(ctx, "git", "clone", "-q", "--no-hardlinks", b.clones[t.RepoID], dir).CombinedOutput(); err != nil { //nolint:gosec // git with paths the bench made
		return rec, fmt.Errorf("copying the clone: %w: %s", err, shorten(string(out), 200))
	}
	if err := b.prefetchFix(ctx, t, dir); err != nil { // before the agent: the grader has no network
		return rec, err
	}
	at.Dir = dir
	b.sealToolchains() // from here the clone holds the agent's code: nothing is resolved in it any more
	return b.execute(ctx, rec, t, at, a, nil)
}

// gradeFix puts the fix commit's test files over the run's copy (writeUnder: the agent made
// that folder, so no link in it is followed) and runs the task's test command there. It passes when the command exits zero; the answer is what it printed last.
func (b *bench) gradeFix(ctx context.Context, t Task, dir string) (string, bool) {
	// First that no process of the account is left (a setsid leftover of the agent could plant
	// after the walks), then the account again, then the walks of everything the grader binds
	// read-write: the clone and the run's HOME folders.
	if err := refuseOtherProcesses(); err != nil {
		return err.Error(), false
	}
	if err := b.recheckHome(); err != nil {
		return err.Error(), false
	}
	if err := refuseHardLinks(dir); err != nil {
		return err.Error(), false
	}
	b.homeMu.Lock()
	root := b.homes[dir]
	b.homeMu.Unlock()
	if root != "" {
		if err := refuseHardLinks(root); err != nil {
			return err.Error(), false
		}
	}
	mirror := mirrorOf(b.f.Lake, t).dir
	for _, p := range t.Tests {
		blob, err := exec.CommandContext(ctx, "git", "-C", mirror, "show", t.Fix+":"+p).Output() //nolint:gosec // git with the task's own paths
		if err != nil {
			return "no test file " + p + " at the fix: " + err.Error(), false
		}
		if err := writeUnder(dir, p, blob); err != nil {
			return "test file " + p + ": " + err.Error(), false
		}
	}
	return b.runGrader(ctx, t, dir)
}

// FixPeer sends the with-ahto arm (files_git_ahto) of the fix family to a peer's sandbox
// through DispatchFix (RFC 0031, issue 1347) instead of running claude on this host. The
// without-ahto arm (files_git) keeps runFix. Zero Peer is the host path for both arms.
type FixPeer struct {
	Peer    string      // a peer of agents.dispatch.peers: the choice of the arm's place
	Gateway string      // the gateway that dispatches to the peer (gRPC address)
	LakeDir string      // a new folder: one lake per task inside it, each cut at that task's base; never the bench's own
	Client  RunStreamer // tests set it; empty dials Gateway
	// LakeServed is the operator's promise that the peer's MCP reads the per-task cut and
	// nothing else. RunRequest names no lake and no query goes through the peer's route, so
	// the bench cannot check it (issue 1355); without the promise -peer is refused.
	LakeServed bool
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
}

// fixPeerRun is FixPeer once set up: one cut per task.
type fixPeerRun struct {
	FixPeer
	cuts  map[string]fixCut // task id to its cut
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
	if !fp.LakeServed {
		return errors.New("-peer is refused: the peer must serve the per-task cut, or its MCP could read the fix commit, and the bench cannot check what the peer serves (see #1355); set -peer-lake-served only when the peer serves the cut of each task")
	}
	if !contains(b.f.Arms, FilesGitAhto) {
		return errors.New("-peer sends the files_git_ahto arm of the fix family to the peer: add that arm")
	}
	r := &fixPeerRun{FixPeer: fp, cuts: map[string]fixCut{}, close: func() {}}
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
			s.Dir = filepath.Join(fp.LakeDir, id)
			return lake.Open(ctx, s, lake.Write)
		}
	}
	if r.Client == nil {
		conn, err := protocol.Dial(fp.Gateway, nil)
		if err != nil {
			return err
		}
		r.Client = runStreamer{conn}
		r.close = func() { _ = conn.Close() }
	}
	conn := r.close
	r.close = func() {
		for _, c := range r.cuts {
			if c.lake != nil {
				_ = c.lake.Close()
			}
		}
		conn()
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
		r.cuts[t.ID] = fixCut{lake: l, mirror: m, err: err}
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
	if tok := writeToken(b.f); tok != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, protocol.WriteHeader, tok)
	}
	start := time.Now()
	res, err := DispatchFix(ctx, FixDispatch{
		Client: b.peer.Client, Peer: b.peer.Peer, Model: b.f.Model, MaxTurns: b.f.MaxTurns,
		Lake: cut.lake, Mirror: cut.mirror, Clone: b.clones[t.RepoID], Work: b.f.Work, Git: cut.lake.Settings().Git,
		Prefetch: func(ctx context.Context, dir string) error { return b.prefetchFix(ctx, t, dir) },
		Drop:     b.dropHome,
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

// writeUnder writes data to the file rel under root as the bench's own user, which owns more
// than the agent does. The agent made what is under root, so no part of the path may be a
// symbolic link (Lstat of every component, and the file is opened with O_NOFOLLOW), the folders
// are made one at a time, and an existing file must be a regular file with one name.
func writeUnder(root, rel string, data []byte) error {
	rel = filepath.Clean(filepath.FromSlash(rel))
	if rel == "." || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%q is not a path under the clone", rel)
	}
	if fi, err := os.Lstat(root); err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("%s is not a plain folder (a link, or missing); the agent could have replaced it", root)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	cur := root
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		last := i == len(parts)-1
		fi, err := os.Lstat(cur)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if !last {
				if err := os.Mkdir(cur, 0o750); err != nil {
					return err
				}
			}
		case err != nil:
			return err
		case fi.Mode()&os.ModeSymlink != 0:
			return fmt.Errorf("%s is a symbolic link; the agent made it, so it is not followed", cur)
		case !last && !fi.IsDir():
			return fmt.Errorf("%s is not a folder", cur)
		case last && (!fi.Mode().IsRegular() || hardLinked(fi)):
			return fmt.Errorf("%s is not a plain file with one name", cur)
		}
	}
	f, err := os.OpenFile(cur, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|noFollow, 0o644) //nolint:gosec // a source file of a clone, opened without following a link
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// refuseHardLinks walks dir and refuses any regular file with more than one name, and anything
// that is not a regular file, a folder or a symbolic link (a socket, a FIFO, a device). The
// agent's Bash can hard-link a file of the account into the clone (link(2) needs no write access
// to the file), and the grader binds the clone read-write, so the file could then be changed
// through its second name; a socket or FIFO in it could be a way back to a process of the agent.
// Symbolic links are not followed (the walk does not enter them).
func refuseHardLinks(dir string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch t := d.Type(); {
		case t.IsRegular():
			fi, err := d.Info()
			if err != nil {
				return err
			}
			if hardLinked(fi) {
				return fmt.Errorf("%s has more than one name (a hard link): the clone is not graded", p)
			}
		case t.IsDir(), t&fs.ModeSymlink != 0:
		default:
			return fmt.Errorf("%s is a socket, pipe or device (%s): the clone is not graded", p, t.Type())
		}
		return nil
	})
}
