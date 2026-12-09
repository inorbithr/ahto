package history

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/bench/history/historytest"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/lake/laketest"
)

// fakeRuns is a peer that answers Run with the events it was given.
type fakeRuns struct {
	got    []*agentv1.RunRequest
	events []*agentv1.Event
	err    error
}

func (f *fakeRuns) Run(_ context.Context, in *agentv1.RunRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[agentv1.RunResponse], error) {
	f.got = append(f.got, proto.Clone(in).(*agentv1.RunRequest))
	if f.err != nil {
		return nil, f.err
	}
	return &fakeStream{events: f.events}, nil
}

type fakeStream struct {
	grpc.ClientStream
	events []*agentv1.Event
}

func (s *fakeStream) Recv() (*agentv1.RunResponse, error) {
	if len(s.events) == 0 {
		return nil, io.EOF
	}
	e := s.events[0]
	s.events = s.events[1:]
	return &agentv1.RunResponse{Event: e, RunId: "run_1"}, nil
}

// fixRepo is a repository whose second commit fixes the first: base has the bug, fix the cure.
func fixRepo(t *testing.T) (r *historytest.Repo, base, fix string) {
	t.Helper()
	r = historytest.New(t)
	r.Write("f.txt", "bug\n")
	base = r.Commit("Ada|ada@example.com", "add f", "f.txt")
	r.Write("f.txt", "fixed\n")
	fix = r.Commit("Bob|bob@example.com", "fix f", "f.txt")
	return r, base, fix
}

func gradeF(_ context.Context, dir string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(dir, "f.txt"))
	if err != nil {
		return err.Error(), false
	}
	return strings.TrimSpace(string(b)), strings.TrimSpace(string(b)) == "fixed"
}

func TestCutLakeHoldsNoFix(t *testing.T) {
	r, base, fix := fixRepo(t)
	l := laketest.TempLake(t)
	ft := FixTask{ID: "t1", RepoURL: "https://example.com/acme/f.git", Source: r.Dir, Base: base, Fix: fix}
	mirror, err := CutLake(t.Context(), l, ft)
	if err != nil {
		t.Fatal(err)
	}
	if out := gittest.Git(t, mirror, "cat-file", "-t", base); out != "commit" {
		t.Errorf("the cut lost the base: %s", out)
	}
	if _, err := exec.CommandContext(t.Context(), "git", "-C", mirror, "cat-file", "-e", fix).CombinedOutput(); err == nil {
		t.Error("the lake mirror holds the fix commit")
	}
	if err := NoLeak(t.Context(), mirror, fix); err != nil {
		t.Error(err)
	}
}

func TestLeakRefused(t *testing.T) {
	r, base, fix := fixRepo(t)
	// A mirror of the whole repository, as a plain crawl makes it.
	full := filepath.Join(t.TempDir(), "full.git")
	gittest.Git(t, "", "clone", "-q", "--bare", "--", r.Dir, full)
	if err := NoLeak(t.Context(), full, fix); !errors.Is(err, ErrLeak) {
		t.Fatalf("a full mirror: %v, want ErrLeak", err)
	}
	if err := NoLeak(t.Context(), filepath.Join(t.TempDir(), "none.git"), fix); err == nil {
		t.Error("a missing mirror passed")
	}
	// The dispatch stops before it calls the peer.
	peer := &fakeRuns{}
	_, err := DispatchFix(t.Context(), FixDispatch{Client: peer, Peer: "p", Mirror: full},
		FixTask{RepoURL: "https://example.com/acme/f.git", Base: base, Fix: fix, Prompt: "fix it"}, gradeF)
	if !errors.Is(err, ErrLeak) || len(peer.got) != 0 {
		t.Errorf("dispatch: err %v, %d calls; want ErrLeak and no call", err, len(peer.got))
	}
}

// A lake that already holds the repository in full stays full: the cut then fails the check.
func TestCutLakeRefusesFullLake(t *testing.T) {
	r, base, fix := fixRepo(t)
	l := laketest.TempLake(t)
	url := "https://example.com/acme/f.git"
	if _, err := CutLake(t.Context(), l, FixTask{RepoURL: url, Source: r.Dir, Base: fix, Fix: "0000000000000000000000000000000000000000"}); err != nil {
		t.Fatal(err) // the whole history in: base is not the fix here
	}
	_, err := CutLake(t.Context(), l, FixTask{RepoURL: url, Source: r.Dir, Base: base, Fix: fix})
	if !errors.Is(err, ErrLeak) {
		t.Fatalf("a lake that has the fix: %v, want ErrLeak", err)
	}
}

func patchEvent(t *testing.T, diff, base string) *agentv1.Event {
	t.Helper()
	sum := sha256.Sum256([]byte(diff))
	return &agentv1.Event{Kind: agent.EventPatch, Patch: &agentv1.Patch{Diff: []byte(diff), BaseCommit: base, DiffSha256: hex.EncodeToString(sum[:])}}
}

func TestDispatchFixGradesThePatch(t *testing.T) {
	r, base, fix := fixRepo(t)
	clone := filepath.Join(t.TempDir(), "clone")
	gittest.Git(t, "", "clone", "-q", "--", r.Dir, clone)
	gittest.Git(t, clone, "checkout", "-q", "--detach", base)
	good := "diff --git a/f.txt b/f.txt\n--- a/f.txt\n+++ b/f.txt\n@@ -1 +1 @@\n-bug\n+fixed\n"
	wrong := strings.Replace(good, "+fixed", "+other", 1)
	ft := FixTask{RepoURL: "https://example.com/acme/f.git", Base: base, Fix: fix, Prompt: "fix f.txt"}
	mirror := filepath.Join(t.TempDir(), "m.git")
	gittest.Git(t, "", "init", "-q", "--bare", mirror) // a lake mirror without the fix

	for _, c := range []struct {
		name   string
		events []*agentv1.Event
		pass   bool
		answer string
	}{
		{"fixed", []*agentv1.Event{patchEvent(t, good, base), {Kind: agent.EventDone, Text: "done"}}, true, "fixed"},
		{"wrong", []*agentv1.Event{patchEvent(t, wrong, base)}, false, "other"},
		{"no patch", []*agentv1.Event{{Kind: agent.EventDone, Text: "done"}}, false, "the run returned no patch"},
		{"empty", []*agentv1.Event{patchEvent(t, "", base)}, false, "the run changed nothing"},
		{"does not apply", []*agentv1.Event{patchEvent(t, strings.Replace(good, "-bug", "-nothing", 1), base)}, false, "the patch does not apply"},
	} {
		t.Run(c.name, func(t *testing.T) {
			peer := &fakeRuns{events: c.events}
			var s lake.Settings
			s.SetDefaults()
			res, err := DispatchFix(t.Context(), FixDispatch{Client: peer, Peer: "box", Model: "m", MaxTurns: 7, Mirror: mirror, Clone: clone, Git: s.Git}, ft, gradeF)
			if err != nil {
				t.Fatal(err)
			}
			if res.Pass != c.pass || !strings.HasPrefix(res.Answer, c.answer) {
				t.Errorf("pass %v answer %q, want %v %q", res.Pass, res.Answer, c.pass, c.answer)
			}
			q := peer.got[0]
			if !q.GetMcp() || q.GetOn() != "box" || q.GetRepoUrl() != ft.RepoURL || q.GetCommit() != base || q.GetPrompt() != ft.Prompt || q.GetMaxTurns() != 7 {
				t.Errorf("the run asked for %v", q)
			}
		})
	}

	t.Run("the patch of another base", func(t *testing.T) {
		peer := &fakeRuns{events: []*agentv1.Event{patchEvent(t, good, fix)}}
		if _, err := DispatchFix(t.Context(), FixDispatch{Client: peer, Peer: "box", Mirror: mirror, Clone: clone}, ft, gradeF); err == nil {
			t.Error("a patch against the fix commit was graded")
		}
	})
	t.Run("the run fails", func(t *testing.T) {
		peer := &fakeRuns{events: []*agentv1.Event{{Kind: agent.EventError, Text: "peer refused"}}}
		if _, err := DispatchFix(t.Context(), FixDispatch{Client: peer, Peer: "box", Mirror: mirror, Clone: clone}, ft, gradeF); err == nil {
			t.Error("a failed run was graded")
		}
	})
}
