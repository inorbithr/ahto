package history

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// fakeLocal is a LocalRunner's place: the events of a run and the phases it measured.
type fakeLocal struct {
	fakeRuns
	phases agent.Phases
}

func (f *fakeLocal) Phases() agent.Phases { return f.phases }

// TestRunFixLocal: the identity-free local run goes through DispatchFix and its gradePatch:
// the run asks for no peer, no MCP and needs no lake; only the patch comes back and is graded
// on a clean copy; the phases of the run and the grade are recorded.
func TestRunFixLocal(t *testing.T) {
	r, base, fix := fixRepo(t)
	clone := filepath.Join(t.TempDir(), "clone")
	gittest.Git(t, "", "clone", "-q", "--", r.Dir, clone)
	gittest.Git(t, clone, "checkout", "-q", "--detach", base)
	good := "diff --git a/f.txt b/f.txt\n--- a/f.txt\n+++ b/f.txt\n@@ -1 +1 @@\n-bug\n+fixed\n"
	ft := FixTask{RepoURL: "https://example.com/acme/f.git", Base: base, Fix: fix, Prompt: "fix f.txt"}
	run := &fakeLocal{
		fakeRuns: fakeRuns{events: []*agentv1.Event{patchEvent(t, good, base), {Kind: agent.EventDone, Text: "done"}}},
		phases: agent.Phases{
			Fetch: time.Second, Boot: 2 * time.Second, CopyIn: 3 * time.Second, Agent: 4 * time.Second, PatchOut: 5 * time.Second,
			Done: time.Now().Add(-time.Second),
		},
	}
	var s lake.Settings
	s.SetDefaults()
	graded := false
	res, ph, err := RunFixLocal(t.Context(), FixLocalRun{Runner: run, Model: "m", MaxTurns: 7, Clone: clone, Git: s.Git}, ft,
		func(ctx context.Context, dir string) (string, bool) { graded = true; return gradeF(ctx, dir) })
	if err != nil {
		t.Fatal(err)
	}
	if !graded || !res.Pass || res.Answer != "fixed" || string(res.Diff) != good {
		t.Errorf("graded %v pass %v answer %q diff %q", graded, res.Pass, res.Answer, res.Diff)
	}
	q := run.got[0]
	if q.GetMcp() || q.GetOn() != "local" || q.GetRepoUrl() != ft.RepoURL || q.GetCommit() != base || q.GetPrompt() != ft.Prompt || q.GetMaxTurns() != 7 {
		t.Errorf("the run asked for %v", q)
	}
	if ph.Fetch != 1 || ph.Boot != 2 || ph.CopyIn != 3 || ph.Agent != 4 || ph.PatchOut != 5 || ph.Grade < 1 {
		t.Errorf("phases %+v", ph)
	}

	// A run that fails is an error, graded nowhere.
	run = &fakeLocal{fakeRuns: fakeRuns{events: []*agentv1.Event{{Kind: agent.EventError, Text: "boot failed"}}}}
	graded = false
	if _, _, err := RunFixLocal(t.Context(), FixLocalRun{Runner: run, Clone: clone, Git: s.Git}, ft,
		func(context.Context, string) (string, bool) { graded = true; return "", true }); err == nil || graded {
		t.Errorf("a failed run: err %v graded %v", err, graded)
	}
}

// TestOpenLocalRunnerRefusesWithoutKVM: where the sandbox cannot run, the entry says what it needs.
func TestOpenLocalRunnerRefusesWithoutKVM(t *testing.T) {
	var s agent.Settings
	s.SetDefaults()
	_, err := OpenLocalRunner(t.Context(), s, filepath.Join(t.TempDir(), "host.sock"), nil)
	if !errors.Is(err, agent.ErrNoSandbox) || !strings.Contains(err.Error(), "KVM") {
		t.Errorf("err %v, want ErrNoSandbox naming KVM", err)
	}
}
