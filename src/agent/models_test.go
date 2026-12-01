package agent

import (
	"context"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/runs"
)

// TestModelsValidate: a default outside the list, an empty claude model and a bad
// ask_model are refused; the shipped defaults pass.
func TestModelsValidate(t *testing.T) {
	good := func() Settings {
		var s Settings
		s.Enabled = true
		s.SetDefaults()
		return s
	}
	s := good()
	if err := s.Validate(); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	if s.Claude.Model != ClaudeSonnet || s.Claude.AskModel != ClaudeHaiku {
		t.Fatalf("claude defaults %q %q", s.Claude.Model, s.Claude.AskModel)
	}
	for name, mut := range map[string]func(*Settings){
		"default outside the list": func(s *Settings) { s.Claude.Model = "claude-other-1" },
		"ask model outside":        func(s *Settings) { s.Claude.AskModel = "claude-other-1" },
		"empty claude model":       func(s *Settings) { s.Claude.Model = "" },
		"blank entry":              func(s *Settings) { s.Claude.Models = append(s.Claude.Models, " ") },
	} {
		s := good()
		mut(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestModelsLocalRefusal: a model outside the agent's list is InvalidArgument before
// any run row; an empty one resolves to the job kind's default.
func TestModelsLocalRefusal(t *testing.T) {
	ctx := context.Background()
	srv := NewServer(NewRegistry(peerSettings(), Options{Version: "test"}))
	st := openRuns(t)
	srv.SetRuns(Runs{Store: st, Peer: "peer-a"})
	_, _, err := srv.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x", Model: "claude-opus-9-9"}, JobRun)
	if code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "claude-opus-9-9") {
		t.Fatalf("run: %v", err)
	}
	_, _, err = srv.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x", Model: "sonnet"}, JobAsk)
	if code(err) != codes.InvalidArgument {
		t.Fatalf("alias: %v", err)
	}
	if rs, _ := st.List(ctx, runs.Filter{}); len(rs) != 0 {
		t.Errorf("%d rows for refused runs", len(rs))
	}
}

// TestModelsResolveAndArgv: an empty model is the job kind's default and claude gets
// --model with it; a claude with no model at all is an error.
func TestModelsResolveAndArgv(t *testing.T) {
	cfg := testSettings("http://127.0.0.1:1").Claude
	for job, want := range map[string]string{JobAsk: ClaudeHaiku, JobRun: ClaudeSonnet} {
		got, ok := cfg.ResolveModel(job, "")
		if !ok || got != want {
			t.Errorf("%s resolves %q %v, want %q", job, got, ok, want)
		}
		a := newClaude(cfg, nil, true)
		args := a.args(Task{Job: job}, false)
		if i := slices.Index(args, "--model"); i < 0 || args[i+1] != want {
			t.Errorf("%s argv %v", job, args)
		}
	}
	if m, ok := cfg.ResolveModel(JobRun, ClaudeOpus); !ok || m != ClaudeOpus {
		t.Errorf("opus on request: %q %v", m, ok)
	}
	if _, ok := cfg.ResolveModel(JobRun, "claude-opus-9-9"); ok {
		t.Error("unlisted model allowed")
	}
}

// TestDispatchModelRefused: a dispatched run asking for a model the peer does not list
// is PermissionDenied naming the model and never starts.
func TestDispatchModelRefused(t *testing.T) {
	ctx := context.Background()
	box := &fakeBox{}
	peer, peerSt := newPeer(t, peerSettings(), box)
	caller, _ := newCaller(t, peer, 0)
	_, _, err := caller.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit,
		Model: "claude-opus-9-9"}, JobRun)
	if code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "claude-opus-9-9") {
		t.Fatalf("%v", err)
	}
	if rs, _ := peerSt.List(ctx, runs.Filter{}); len(rs) != 0 {
		t.Errorf("peer rows %+v", rs)
	}
	box.mu.Lock()
	defer box.mu.Unlock()
	if len(box.execs) != 0 || box.in != nil {
		t.Errorf("the sandbox was used: %+v", box.execs)
	}
}
