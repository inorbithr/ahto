package history

// The fix family's files_git_ahto arm with a scratch gateway (RFC 0031, issue 1355). For each
// run the bench cuts the task's lake (CutLake: the base and its ancestors, never the fix), starts
// `ahto serve` on it as a child of this process with p2p off and no node key (scratchgw), proves
// with ProbeServed that its MCP holds the base and not the fix, and gives the claude run on this
// host that gateway's loopback MCP URL (ScratchMCP). After the run the child is stopped and its
// folder deleted, also when the run fails or panics.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/scratchgw"
)

// setupScratch checks -scratch-lake and clears what a bench that died left in it: a stale
// child is killed and every folder removed. It does nothing without fix tasks of the arm.
func (b *bench) setupScratch(ts []Task) error {
	root := b.f.ScratchLake
	if root == "" {
		return nil
	}
	switch {
	case b.f.FixPeer.Peer != "":
		return errors.New("-scratch-lake and -peer are two places for the same arm: use one")
	case !contains(b.f.Arms, FilesGitAhto):
		return errors.New("-scratch-lake serves the files_git_ahto arm: add that arm")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if abs == b.lakeAbs {
		return errors.New("-scratch-lake is the bench's lake, which holds the fix commits: use a new folder")
	}
	b.f.ScratchLake = abs
	if err := datadir.Private(abs); err != nil {
		return fmt.Errorf("-scratch-lake: %w", err)
	}
	if b.f.ScratchBin == "" {
		if b.f.ScratchBin, err = os.Executable(); err != nil {
			return fmt.Errorf("-scratch-lake needs the ahto binary for its gateways: %w", err)
		}
	}
	left, _ := os.ReadDir(abs)
	for _, e := range left { // a bench that was killed (SIGKILL) left these; one bench uses a folder at a time
		d := filepath.Join(abs, e.Name())
		scratchgw.KillStale(d, b.f.ScratchBin)
		_ = os.RemoveAll(d)
	}
	return nil
}

// runFixScratch is runFix for the with-ahto arm of a fix task on a scratch gateway.
func (b *bench) runFixScratch(ctx context.Context, rec Record, t Task, at agent.Task) (Record, error) {
	refuse := func(err error) (Record, error) {
		rec.Outcome, rec.Error = OutcomeRefused, err.Error()
		return rec, fmt.Errorf("%w: %w", ErrRefusedRun, err)
	}
	dir, err := os.MkdirTemp(b.f.ScratchLake, strings.NewReplacer("/", "_", " ", "_").Replace(t.ID)+"-") // mode 0700
	if err != nil {
		return rec, err
	}
	defer func() { _ = os.RemoveAll(dir) }() // runs after the gateway is stopped (last in, first out), on a panic too
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(dir, "ahto", "lake") // the gateway's own XDG_DATA_HOME is dir
	l, err := lake.Open(ctx, s, lake.Write)
	if err != nil {
		return rec, err
	}
	_, err = CutLake(ctx, l, FixTask{ID: t.ID, RepoURL: repoURL(t), Source: mirrorOf(b.f.Lake, t).dir, Base: t.Commit, Fix: t.Fix})
	_ = l.Close() // one process on a DuckDB file: the gateway opens it next
	if errors.Is(err, ErrLeak) {
		return refuse(err)
	}
	if err != nil {
		return rec, fmt.Errorf("cutting the lake for %s: %w", t.ID, err)
	}
	if err := b.recheckHome(); err != nil { // the gateway binary runs outside every view
		return rec, err
	}
	g, err := scratchgw.Start(ctx, scratchgw.Options{Bin: b.f.ScratchBin, Dir: dir})
	if err != nil {
		return rec, err
	}
	defer g.Stop()
	if err := ProbeServed(ctx, g.URL, t.RepoID, t.Commit, t.Fix); err != nil {
		if errors.Is(err, ErrNotServed) {
			return refuse(err)
		}
		return rec, err
	}
	a, err := b.newAgent(map[string]agent.MCPServer{"ahto": {URL: ScratchMCP(g.URL, t.RepoID)}})
	if err != nil {
		return rec, err
	}
	return b.runFix(ctx, rec, t, at, a)
}
