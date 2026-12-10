package agent

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
)

func localReq() *agentv1.RunRequest {
	return &agentv1.RunRequest{Name: Claude, Prompt: "fix it", Model: ClaudeSonnet, RepoUrl: testRepo, Commit: testCommit}
}

// TestLocalRunnerRunsTheSandboxedRun: no peer, no identity and no gateway: the same sandboxed run
// as a dispatched one starts in the provider, the credential stays out of the guest, only
// the patch event carries the work back, and the phases are filled.
func TestLocalRunnerRunsTheSandboxedRun(t *testing.T) {
	box := &fakeBox{diff: []byte("+++ b/main.go\n+fixed\n")}
	l, err := NewLocalRunner(peerSettings(), LocalSandbox{Provider: box, Fetch: fakeFetch})
	if err != nil {
		t.Fatal(err)
	}
	st, err := l.Run(context.Background(), localReq())
	if err != nil {
		t.Fatal(err)
	}
	var patch *Patch
	for {
		m, err := st.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if e := EventFromPB(m.GetEvent()); e.Kind == EventPatch {
			patch = e.Patch
		}
		if strings.Contains(m.String(), testCred) {
			t.Errorf("an event holds the credential: %s", m)
		}
	}
	if patch == nil || string(patch.Diff) != string(box.diff) {
		t.Fatalf("patch %+v", patch)
	}
	if !box.destroyed {
		t.Error("the sandbox was not destroyed")
	}
	if string(box.in[guestPrompt]) != "fix it" || string(box.in[guestTree]) != "a tar" {
		t.Errorf("copied in %v", box.in)
	}
	if got := box.spec.Egress.Hosts; len(got) != 1 || got[0] != ModelAPIHost {
		t.Errorf("egress hosts %v, want only the model API", got)
	}
	p := l.Phases()
	if p.Done.IsZero() || p.Boot <= 0 || p.CopyIn <= 0 || p.Agent <= 0 || p.PatchOut <= 0 {
		t.Errorf("phases not filled: %+v", p)
	}
}

// TestLocalRunnerRefusesWhereTheSandboxCannotRun: no provider, or a provider that is not ready (no
// KVM), is refused with the requirement named, before anything starts.
func TestLocalRunnerRefusesWhereTheSandboxCannotRun(t *testing.T) {
	for name, sb := range map[string]LocalSandbox{
		"no provider": {Fetch: fakeFetch},
		"no kvm":      {Provider: &fakeBox{}, Fetch: fakeFetch, Ready: func() error { return errors.New("/dev/kvm is missing") }},
	} {
		_, err := NewLocalRunner(peerSettings(), sb)
		if !errors.Is(err, ErrNoSandbox) || !strings.Contains(err.Error(), "KVM") {
			t.Errorf("%s: %v, want ErrNoSandbox naming KVM", name, err)
		}
	}
	box := &fakeBox{}
	if _, err := NewLocalRunner(peerSettings(), LocalSandbox{Provider: box, Fetch: fakeFetch, Ready: func() error { return errors.New("x") }}); err == nil || box.in != nil {
		t.Errorf("a refused runner touched the provider: %v", err)
	}
}

// TestLocalRunnerChecksTheRequest: the checks a peer applies to a run apply here, and a
// host beyond the model API is refused.
func TestLocalRunnerChecksTheRequest(t *testing.T) {
	l, err := NewLocalRunner(peerSettings(), LocalSandbox{Provider: &fakeBox{}, Fetch: fakeFetch})
	if err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(*agentv1.RunRequest){
		"no prompt":  func(r *agentv1.RunRequest) { r.Prompt = "" },
		"bad commit": func(r *agentv1.RunRequest) { r.Commit = "main" },
		"a path":     func(r *agentv1.RunRequest) { r.RepoUrl = "/tmp/repo" },
		"egress":     func(r *agentv1.RunRequest) { r.EgressHosts = []string{"evil.example"} },
		"model":      func(r *agentv1.RunRequest) { r.Model = "gpt-9" },
	} {
		r := localReq()
		mod(r)
		if _, err := l.Run(context.Background(), r); status.Code(err) == codes.OK {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestLocalRunnerResetsLast: a run that fails must not leave the phases of the run before it.
func TestLocalRunnerResetsLast(t *testing.T) {
	l, err := NewLocalRunner(peerSettings(), LocalSandbox{Provider: &fakeBox{diff: []byte("+++ b/m\n+x\n")}, Fetch: fakeFetch})
	if err != nil {
		t.Fatal(err)
	}
	st, err := l.Run(context.Background(), localReq())
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := st.Recv(); err != nil {
			break
		}
	}
	if l.Phases().Done.IsZero() {
		t.Fatal("the first run left no phases")
	}
	bad := localReq()
	bad.Prompt = "x"
	bad.Model = "gpt-9"
	if _, err := l.Run(context.Background(), bad); err == nil {
		t.Fatal("want a refusal")
	}
	if p := l.Phases(); !p.Done.IsZero() || p.Boot != 0 {
		t.Errorf("the second run shares the first's phases: %+v", p)
	}
}
