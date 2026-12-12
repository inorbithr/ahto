package cli

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/sandbox"
)

// execProvider is a provider whose one sandbox prints a line on each stream and exits
// with code, or whose Create is refused with err.
type execProvider struct {
	code      int
	createErr error
	spec      sandbox.Spec
	req       sandbox.ExecRequest
	destroyed atomic.Int32
}

func (p *execProvider) Name() string                       { return "fake" }
func (p *execProvider) Capabilities() sandbox.Capabilities { return sandbox.Capabilities{} }
func (p *execProvider) Create(_ context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	p.spec = spec
	if p.createErr != nil {
		return nil, p.createErr
	}
	return &execSandbox{p: p}, nil
}

type execSandbox struct{ p *execProvider }

func (s *execSandbox) ID() string { return "fake-1" }
func (s *execSandbox) Exec(_ context.Context, req sandbox.ExecRequest, emit func(sandbox.Event)) (int, error) {
	s.p.req = req
	emit(sandbox.Event{Type: sandbox.EventStdout, Data: []byte("out\n")})
	emit(sandbox.Event{Type: sandbox.EventStderr, Data: []byte("err\n")})
	return s.p.code, nil
}
func (s *execSandbox) CopyIn(context.Context, string, []byte, fs.FileMode) error { return nil }
func (s *execSandbox) CopyOut(context.Context, string) ([]byte, error)           { return nil, nil }
func (s *execSandbox) Stop(context.Context) error                                { return nil }
func (s *execSandbox) Destroy(context.Context) error                             { s.p.destroyed.Add(1); return nil }

// The command's output reaches the two writers, its exit code is returned, the guest is
// made with the memory asked for and destroyed afterwards, even for a failing command.
func TestRunSandboxExecPrintsOutputAndReturnsTheCode(t *testing.T) {
	for _, code := range []int{0, 7} {
		p := &execProvider{code: code}
		var out, errb bytes.Buffer
		got, err := runSandboxExec(t.Context(), p, sandbox.Spec{MemMiB: 640}, time.Second,
			sandbox.ExecRequest{Argv: []string{"uname", "-r"}, Env: sandbox.Env(nil, nil, guestPathEnv)}, &out, &errb)
		if err != nil || got != code {
			t.Fatalf("code %d: got %d, %v", code, got, err)
		}
		if out.String() != "out\n" || errb.String() != "err\n" {
			t.Errorf("output %q, error output %q", out.String(), errb.String())
		}
		if p.spec.MemMiB != 640 || p.destroyed.Load() != 1 || p.req.Argv[0] != "uname" {
			t.Errorf("spec %+v, destroyed %d, request %+v", p.spec, p.destroyed.Load(), p.req)
		}
	}
}

// A refusal over a cap is an error that says the reason and the text, and nothing is run.
func TestRunSandboxExecSaysWhyAHostRefused(t *testing.T) {
	for reason, err := range map[string]error{
		"sandbox_host_full": &sandbox.FullError{Msg: "the host is full: --parent-memory-mib"},
		"sandbox_disk_full": &sandbox.FullError{Msg: "the host's disk is full: --max-disk-mib", Disk: true},
	} {
		p := &execProvider{createErr: err}
		_, got := runSandboxExec(t.Context(), p, sandbox.Spec{}, time.Second, sandbox.ExecRequest{Argv: []string{"true"}}, &bytes.Buffer{}, &bytes.Buffer{})
		if got == nil || !strings.Contains(got.Error(), reason) || !strings.Contains(got.Error(), err.Error()) || !errors.Is(got, sandbox.ErrHostFull) {
			t.Errorf("%s: %v", reason, got)
		}
		if p.destroyed.Load() != 0 {
			t.Errorf("%s: destroyed a sandbox that was never made", reason)
		}
	}
}
