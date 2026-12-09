package history

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/bench/history/historytest"
	"github.com/inorbithr/ahto/src/git/gittest"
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
	b := &bench{f: RunOptions{Lake: lakeDir, Arms: arms, Model: "m", MaxTurns: 5, Work: t.TempDir(), FixPeer: fp}, stderr: os.Stderr,
		clones: map[string]string{id: clone}, lakeAbs: abs, plain: plain, withAhto: plain}
	return b, task, plain
}

func TestFixPeerWithAhtoArmDispatchesAndGrades(t *testing.T) {
	peer := &fakeRuns{}
	fp := FixPeer{Peer: "box", Client: peer, Lake: laketest.TempLake(t)}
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
	b, task, _ := peerBench(t, FixPeer{Peer: "box", Client: peer, Lake: lk}, FilesGitAhto)
	// The peer's lake already holds the repository in full, fix included.
	if _, err := CutLake(context.Background(), lk, FixTask{RepoURL: repoURL(task), Source: mirrorOf(b.f.Lake, task).dir, Base: task.Fix, Fix: strings.Repeat("0", 40)}); err != nil {
		t.Fatal(err)
	}
	if err := b.setupFixPeer(context.Background(), []Task{task}); !errors.Is(err, ErrLeak) {
		t.Fatalf("setup: %v, want ErrLeak", err)
	}
	if len(peer.got) != 0 || b.peer != nil {
		t.Errorf("%d peer calls after a leak", len(peer.got))
	}
}

func TestFixPeerWithoutAhtoArmStaysOnTheHost(t *testing.T) {
	peer := &fakeRuns{}
	b, task, plain := peerBench(t, FixPeer{Peer: "box", Client: peer, Lake: laketest.TempLake(t)}, FilesGit, FilesGitAhto)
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
	b, task, _ := peerBench(t, FixPeer{Peer: "box", Client: &fakeRuns{}, Lake: laketest.TempLake(t)}, FilesGit)
	if err := b.setupFixPeer(context.Background(), []Task{task}); err == nil || !strings.Contains(err.Error(), "files_git_ahto") {
		t.Errorf("no with-ahto arm: %v", err)
	}
	b, task, _ = peerBench(t, FixPeer{Peer: "box", Client: &fakeRuns{}}, FilesGitAhto)
	if err := b.setupFixPeer(context.Background(), []Task{task}); err == nil || !strings.Contains(err.Error(), "-peer-lake") {
		t.Errorf("no peer lake: %v", err)
	}
	b.f.FixPeer.LakeDir = b.f.Lake
	if err := b.setupFixPeer(context.Background(), []Task{task}); err == nil || !strings.Contains(err.Error(), "bench's lake") {
		t.Errorf("the bench's lake as the peer's: %v", err)
	}
}
