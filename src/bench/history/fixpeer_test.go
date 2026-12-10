package history

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/bench/history/historytest"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

const peerDiff = "diff --git a/f.txt b/f.txt\n--- a/f.txt\n+++ b/f.txt\n@@ -1 +1 @@\n-bug\n+fixed\n"

// peerBench is a bench over a tiny fix repository: the bench's lake holds all of it (the
// grader reads the fix's tests there), and a clean clone sits at the base.
func peerBench(t *testing.T, fp FixPeer, arms ...string) (*bench, Task, *historytest.Agent) {
	t.Helper()
	r := historytest.New(t)
	r.Write("f.txt", "bug\n")
	base := r.Commit("Ada|ada@example.com", "add f", "f.txt")
	r.Write("f.txt", "fixed\n")
	r.Write("check.sh", "grep -q fixed f.txt\n")
	fix := r.Commit("Bob|bob@example.com", "fix f", "f.txt", "check.sh")
	lakeDir, id := t.TempDir(), "0a0b0c0d-0000-7000-8000-0000000000f1"
	r.Mirror(lakeDir, id)
	clone := filepath.Join(t.TempDir(), "clone")
	gittest.Git(t, "", "clone", "-q", "--", r.Dir, clone)
	gittest.Git(t, clone, "checkout", "-q", "--detach", base)
	task := Task{ID: "fix-f-1", Family: Fix, Repo: "acme/f", RepoID: id, Commit: base, Date: "2020-01-01T00:00:00Z", Fix: fix,
		Text: "Make f.txt say fixed.", Tests: []string{"check.sh"}, TestCmd: "sh check.sh"}
	plain := &historytest.Agent{Answer: func(string) string { return "done" }}
	abs, _ := filepath.Abs(lakeDir)
	b := &bench{f: RunOptions{GraderNetworkOpen: true, Lake: lakeDir, Arms: arms, Model: "m", MaxTurns: 5, Work: t.TempDir(), FixPeer: fp}, stderr: os.Stderr,
		clones: map[string]string{id: clone}, lakeAbs: abs, plain: plain, withAhto: plain}
	return b, task, plain
}

func TestFixPeerWithAhtoArmDispatchesAndGrades(t *testing.T) {
	unconfinedForTest(t) // a flow test: the confinement has its own tests
	peer := &fakeRuns{}
	fp := FixPeer{Peer: "box", LakeServed: true, Client: peer, OpenLake: tempLakes(t)}
	b, task, plain := peerBench(t, fp, FilesGit, FilesGitAhto)
	peer.events = []*agentv1.Event{patchEvent(t, peerDiff, task.Commit), {Kind: agent.EventDone, Text: "fixed it"}}
	if err := b.setupFixPeer(context.Background(), []Task{task}); err != nil {
		t.Fatal(err)
	}
	rec, err := b.run(context.Background(), task, FilesGitAhto, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Pass || rec.Reply != "fixed it" || len(plain.Tasks) != 0 {
		t.Errorf("record %+v, host agent runs %d; want a pass from the peer and no host run", rec, len(plain.Tasks))
	}
	if !rec.GraderNetworkOpen {
		t.Error("the record does not say the grader's network was open")
	}
	q := peer.got[0]
	if !q.GetMcp() || q.GetOn() != "box" || q.GetRepoUrl() != "https://github.com/acme/f.git" || q.GetCommit() != task.Commit || q.GetPrompt() != task.Text {
		t.Errorf("the run asked for %v", q)
	}
	// The grader is gradeFix: a patch that does not fix fails the fix's own test file.
	peer.events = []*agentv1.Event{patchEvent(t, strings.Replace(peerDiff, "+fixed", "+other", 1), task.Commit)}
	if rec, err = b.run(context.Background(), task, FilesGitAhto, 2); err != nil || rec.Pass {
		t.Errorf("a wrong patch: pass %v err %v", rec.Pass, err)
	}
}

func TestFixPeerLeakRefusesBeforeAnyPeerCall(t *testing.T) {
	peer := &fakeRuns{}
	lk := laketest.TempLake(t)
	b, task, _ := peerBench(t, FixPeer{Peer: "box", LakeServed: true, Client: peer, OpenLake: func(context.Context, string) (*lake.Lake, error) { return lk, nil }}, FilesGitAhto)
	// The peer's lake already holds the repository in full, fix included.
	if _, err := CutLake(context.Background(), lk, FixTask{RepoURL: repoURL(task), Source: mirrorOf(b.f.Lake, task).dir, Base: task.Fix, Fix: strings.Repeat("0", 40)}); err != nil {
		t.Fatal(err)
	}
	if err := b.setupFixPeer(context.Background(), []Task{task}); err != nil {
		t.Fatal(err)
	}
	rec, err := b.run(context.Background(), task, FilesGitAhto, 1)
	if !errors.Is(err, ErrRefusedRun) || !errors.Is(err, ErrLeak) || rec.Outcome != OutcomeRefused || rec.Pass {
		t.Fatalf("run: %v, record %+v; want a refused row from the leak", err, rec)
	}
	if len(peer.got) != 0 {
		t.Errorf("%d peer calls after a leak", len(peer.got))
	}
}

func TestFixPeerWithoutAhtoArmStaysOnTheHost(t *testing.T) {
	unconfinedForTest(t) // a flow test: the confinement has its own tests
	peer := &fakeRuns{}
	b, task, plain := peerBench(t, FixPeer{Peer: "box", LakeServed: true, Client: peer, OpenLake: tempLakes(t)}, FilesGit, FilesGitAhto)
	if err := b.setupFixPeer(context.Background(), []Task{task}); err != nil {
		t.Fatal(err)
	}
	rec, err := b.run(context.Background(), task, FilesGit, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(peer.got) != 0 || len(plain.Tasks) != 1 || plain.Tasks[0].Dir == b.clones[task.RepoID] || rec.Pass {
		t.Errorf("peer calls %d, host runs %d, pass %v; want the host agent in its own copy and no peer call", len(peer.got), len(plain.Tasks), rec.Pass)
	}
	// With no peer set, both arms take the host path as before.
	b.peer, b.f.FixPeer = nil, FixPeer{}
	if _, err := b.run(context.Background(), task, FilesGitAhto, 1); err != nil || len(plain.Tasks) != 2 || len(peer.got) != 0 {
		t.Errorf("no peer: err %v, host runs %d", err, len(plain.Tasks))
	}
}

func TestFixPeerSetupRefusals(t *testing.T) {
	b, task, _ := peerBench(t, FixPeer{Peer: "box", LakeServed: true, Client: &fakeRuns{}, OpenLake: tempLakes(t)}, FilesGit)
	if err := b.setupFixPeer(context.Background(), []Task{task}); err == nil || !strings.Contains(err.Error(), "files_git_ahto") {
		t.Errorf("no with-ahto arm: %v", err)
	}
	b, task, _ = peerBench(t, FixPeer{Peer: "box", LakeServed: true, Client: &fakeRuns{}}, FilesGitAhto)
	if err := b.setupFixPeer(context.Background(), []Task{task}); err == nil || !strings.Contains(err.Error(), "-peer-lake") {
		t.Errorf("no peer lake: %v", err)
	}
	b.f.FixPeer.LakeDir = b.f.Lake
	if err := b.setupFixPeer(context.Background(), []Task{task}); err == nil || !strings.Contains(err.Error(), "bench's lake") {
		t.Errorf("the bench's lake as the peer's: %v", err)
	}
}

// tempLakes gives each task its own new lake.
func tempLakes(t *testing.T) func(context.Context, string) (*lake.Lake, error) {
	return func(context.Context, string) (*lake.Lake, error) { return laketest.TempLake(t), nil }
}

// A task whose base is newer than another's runs on its own cut: its base is in its lake, and
// neither task's lake holds its own fix.
func TestFixPeerCutPerBase(t *testing.T) {
	unconfinedForTest(t) // a flow test: the confinement has its own tests
	r := historytest.New(t)
	r.Write("f.txt", "bug\n")
	base1 := r.Commit("Ada|ada@example.com", "add f", "f.txt")
	r.Write("f.txt", "fixed\n")
	r.Write("check.sh", "grep -q fixed f.txt\n")
	fix1 := r.Commit("Bob|bob@example.com", "fix f", "f.txt", "check.sh")
	r.Write("g.txt", "bug\n")
	base2 := r.Commit("Ada|ada@example.com", "add g", "g.txt")
	r.Write("g.txt", "fixed\n")
	r.Write("check2.sh", "grep -q fixed g.txt\n")
	fix2 := r.Commit("Bob|bob@example.com", "fix g", "g.txt", "check2.sh")
	lakeDir, id := t.TempDir(), "0a0b0c0d-0000-7000-8000-0000000000f2"
	r.Mirror(lakeDir, id)
	clone := filepath.Join(t.TempDir(), "clone")
	gittest.Git(t, "", "clone", "-q", "--", r.Dir, clone)
	t1 := Task{ID: "fix-1", Family: Fix, Repo: "acme/f", RepoID: id, Commit: base1, Date: "2020-01-01T00:00:00Z", Fix: fix1, Text: "fix f", Tests: []string{"check.sh"}, TestCmd: "sh check.sh"}
	t2 := Task{ID: "fix-2", Family: Fix, Repo: "acme/f", RepoID: id, Commit: base2, Date: "2020-01-02T00:00:00Z", Fix: fix2, Text: "fix g", Tests: []string{"check2.sh"}, TestCmd: "sh check2.sh"}
	peer := &fakeRuns{}
	abs, _ := filepath.Abs(lakeDir)
	b := &bench{f: RunOptions{GraderNetworkOpen: true, Lake: lakeDir, Arms: []string{FilesGitAhto}, Model: "m", Work: t.TempDir(), FixPeer: FixPeer{Peer: "box", LakeServed: true, Client: peer, OpenLake: tempLakes(t)}},
		stderr: os.Stderr, clones: map[string]string{id: clone}, lakeAbs: abs}
	gittest.Git(t, clone, "checkout", "-q", "--detach", base1)
	if err := b.setupFixPeer(context.Background(), []Task{t1, t2}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ task Task }{{t1}, {t2}} {
		if err := NoLeak(context.Background(), b.peer.cuts[c.task.ID].mirror, c.task.Fix); err != nil {
			t.Errorf("%s: %v", c.task.ID, err)
		}
	}
	gittest.Git(t, b.peer.cuts["fix-2"].mirror, "cat-file", "-e", base2) // the newer base is in its own cut
	if out, err := exec.CommandContext(t.Context(), "git", "-C", b.peer.cuts["fix-1"].mirror, "cat-file", "-e", base2).CombinedOutput(); err == nil {
		t.Errorf("the older cut holds the newer base: %s", out)
	}
	gittest.Git(t, clone, "checkout", "-q", "--detach", base2)
	diff := "diff --git a/g.txt b/g.txt\n--- a/g.txt\n+++ b/g.txt\n@@ -1 +1 @@\n-bug\n+fixed\n"
	peer.events = []*agentv1.Event{patchEvent(t, diff, base2)}
	rec, err := b.run(context.Background(), t2, FilesGitAhto, 1)
	if err != nil || !rec.Pass || peer.got[0].GetCommit() != base2 {
		t.Errorf("the newer task: err %v, record %+v", err, rec)
	}
}

// Refusals are rows and not failures: four refused tasks write four rows and the bench ends
// without error, while three real failures in a row still stop it.
func TestFixPeerRefusalsAreRowsNotFailures(t *testing.T) {
	unconfinedForTest(t) // a flow test: the confinement has its own tests
	var ts []Task
	var peer *fakeRuns
	lakes := 0
	run := func(t *testing.T, leak bool, peerErr error) (string, string, error) {
		peer = &fakeRuns{err: peerErr}
		b, task, plain := peerBench(t, FixPeer{Peer: "box", LakeServed: true, Client: peer}, FilesGitAhto)
		b.f.FixPeer.OpenLake = func(ctx context.Context, id string) (*lake.Lake, error) {
			l := laketest.TempLake(t)
			if leak { // the lake already holds the repository in full, fix included
				_, err := CutLake(ctx, l, FixTask{RepoURL: repoURL(task), Source: mirrorOf(b.f.Lake, task).dir, Base: task.Fix, Fix: strings.Repeat("0", 40)})
				if err != nil {
					t.Fatal(err)
				}
			}
			lakes++
			return l, nil
		}
		ts = nil
		for _, id := range []string{"fix-a", "fix-b", "fix-c", "fix-d"} {
			c := task
			c.ID = id
			ts = append(ts, c)
		}
		o := b.f
		o.Seeds, o.Parallel, o.Quiet = 1, 1, true
		o.Out = filepath.Join(t.TempDir(), "runs.jsonl")
		o.MCPURL = historytest.MCP(t, profile...)
		o.NewAgent = func(map[string]agent.MCPServer) (agent.Agent, error) { return plain, nil }
		var stderr bytes.Buffer
		err := Run(context.Background(), o, ts, &bytes.Buffer{}, &stderr)
		out, _ := os.ReadFile(o.Out)
		return string(out), stderr.String(), err
	}
	t.Run("refused", func(t *testing.T) {
		out, _, err := run(t, true, nil)
		if err != nil || strings.Count(out, `"outcome":"refused"`) != 4 || len(peer.got) != 0 {
			t.Errorf("err %v, rows %q, peer calls %d; want 4 refused rows and no call", err, out, len(peer.got))
		}
	})
	t.Run("failures", func(t *testing.T) {
		_, _, err := run(t, false, errors.New("boom"))
		if err == nil || !strings.Contains(err.Error(), "three runs in a row failed") {
			t.Errorf("err %v, want the three-failure stop", err)
		}
	})
}

// Until #1355 the bench cannot see what the peer serves: -peer is refused unless the operator
// promises that it serves the per-task cut.
func TestFixPeerRefusedWithoutThePromise(t *testing.T) {
	peer := &fakeRuns{}
	b, task, _ := peerBench(t, FixPeer{Peer: "box", Client: peer, OpenLake: tempLakes(t)}, FilesGitAhto)
	err := b.setupFixPeer(context.Background(), []Task{task})
	if err == nil || !strings.Contains(err.Error(), "#1355") || b.peer != nil || len(peer.got) != 0 {
		t.Fatalf("without the promise: %v", err)
	}
	b.f.FixPeer.LakeServed = true
	if err := b.setupFixPeer(context.Background(), []Task{task}); err != nil {
		t.Errorf("with the promise: %v", err)
	}
}
