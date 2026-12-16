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
	_, _, err := srv.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x", Model: "claude-opus-9-9"}, JobRun, nil)
	if code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "claude-opus-9-9") {
		t.Fatalf("run: %v", err)
	}
	_, _, err = srv.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x", Model: "sonnet"}, JobAsk, nil)
	if code(err) != codes.InvalidArgument {
		t.Fatalf("alias: %v", err)
	}
	if rs, _ := st.List(ctx, runs.Filter{}); len(rs) != 0 {
		t.Errorf("%d rows for refused runs", len(rs))
	}
	// No model named: the row records the default of the kind, never "".
	for _, job := range []string{JobRun, JobAsk} {
		_, _, _ = srv.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x"}, job, nil)
	}
	var got []string
	rs, _ := st.List(ctx, runs.Filter{})
	for _, r := range rs {
		got = append(got, r.Model)
	}
	slices.Sort(got)
	if want := []string{ClaudeHaiku, ClaudeSonnet}; !slices.Equal(got, want) {
		t.Errorf("row models %v, want %v", got, want)
	}
}

// TestCodexPinned: codex ships a pinned default and list like claude, and a codex with
// no model is refused by Validate.
func TestCodexPinned(t *testing.T) {
	s := peerSettings()
	if s.Codex.Model != CodexDefault || !slices.Contains(s.Codex.Models, CodexDefault) {
		t.Fatalf("codex defaults %q %v", s.Codex.Model, s.Codex.Models)
	}
	if m, ok := s.Codex.ResolveModel(JobRun, ""); !ok || m != CodexDefault {
		t.Errorf("resolves %q %v", m, ok)
	}
	if _, ok := s.Codex.ResolveModel(JobRun, "gpt-0"); ok {
		t.Error("unlisted model allowed")
	}
	s.Codex.Model, s.Codex.Models = "", nil
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "agents.codex.model") {
		t.Errorf("no-model codex: %v", err)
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
		Model: "claude-opus-9-9"}, JobRun, nil)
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

// TestDispatchRecordsPeerModel: a dispatch that names no model leaves the caller's row
// with the model the peer resolved, not "": the peer says which it took.
func TestDispatchRecordsPeerModel(t *testing.T) {
	ctx := context.Background()
	peer, peerSt := newPeer(t, peerSettings(), &fakeBox{})
	caller, callerSt := newCaller(t, peer, 0)
	for _, tc := range []struct{ asked, want string }{{"", ClaudeSonnet}, {ClaudeHaiku, ClaudeHaiku}} {
		ch, id, err := caller.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit,
			Model: tc.asked}, JobRun, nil)
		if err != nil {
			t.Fatal(err)
		}
		for range ch {
		}
		r, err := callerSt.Get(ctx, id)
		if err != nil || r.Model != tc.want {
			t.Errorf("asked %q: caller row model %q (%v), want %q", tc.asked, r.Model, err, tc.want)
		}
	}
	if rs, _ := peerSt.List(ctx, runs.Filter{}); len(rs) != 2 || rs[0].Model == "" || rs[1].Model == "" {
		t.Errorf("peer rows %+v", rs)
	}
}

// TestConfigLocal: an agent is local when its base URL's host is loopback, which Ollama's
// default is; a remote API, an empty URL and a non-HTTP scheme are not.
func TestConfigLocal(t *testing.T) {
	for url, want := range map[string]bool{
		defaults[Ollama].BaseURL:      true,
		"http://localhost:8080/v1":    true,
		"https://[::1]:8443":          true,
		defaults[Grok].BaseURL:        false,
		defaults[DeepSeek].BaseURL:    false,
		"":                            false,
		"unix:///tmp/x.sock":          false,
		"http://127.0.0.1.example/v1": false,
	} {
		if got := (Config{BaseURL: url}).Local(); got != want {
			t.Errorf("Local(%q) = %v, want %v", url, got, want)
		}
	}
}
