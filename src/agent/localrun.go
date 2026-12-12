package agent

// A run in a sandbox of this machine, with no peer and no identity (RFC 0031, "Why not the
// microVM"). It is the sandbox half of Server.Dispatch (sandboxed, the same code) without
// the p2p half: no signed-in caller, no lease, no share list, no gateway. The caller's
// settings give the model credential, which stays on the host and reaches the guest only
// through the gate's route, as in a dispatched run. DispatchFix (src/bench/history) sends its
// RunRequest to a LocalRunner as it sends it to a peer's gateway, so the dispatch and the
// grading are one copy.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/sandbox"
)

// ErrNoSandbox is a local sandbox run on a machine that cannot run one.
var ErrNoSandbox = errors.New("a local sandbox run needs a Linux host with KVM (/dev/kvm) and a running sandbox host (ahto sandbox host)")

// LocalSandbox is the sandbox a LocalRunner runs in.
type LocalSandbox struct {
	Provider sandbox.Provider
	// Ready says whether the provider can run here, such as firecracker.Preflight's
	// PreflightError; nil is ready.
	Ready func() error
	// Fetch answers the tree of repo at commit as a tar, with no .git.
	Fetch func(ctx context.Context, repo, commit string) ([]byte, error)
}

// LocalRunner runs claude in a LocalSandbox for a RunRequest. It is a RunStreamer of the
// bench: the events a peer's Run would stream, from this machine's sandbox.
type LocalRunner struct {
	sb   LocalSandbox
	ca   *claudeAgent
	cred secret

	mu   sync.Mutex
	last Phases
}

// NewLocalRunner checks that the sandbox can run here and that s has claude on with a
// credential, and returns the runner. It starts nothing.
func NewLocalRunner(s Settings, sb LocalSandbox) (*LocalRunner, error) {
	if sb.Provider == nil {
		return nil, ErrNoSandbox
	}
	if sb.Ready != nil {
		if err := sb.Ready(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNoSandbox, err)
		}
	}
	if sb.Fetch == nil {
		return nil, errors.New("a local sandbox run needs a Fetch of the tree")
	}
	s.Enabled = true
	a, err := NewRegistry(s, Options{}).Get(Claude)
	if err != nil {
		return nil, err
	}
	ca, ok := a.(*claudeAgent)
	if !ok || !ca.on {
		return nil, fmt.Errorf("agent %s is disabled in the settings", Claude)
	}
	cred, err := ca.credential()
	if err != nil {
		return nil, err
	}
	return &LocalRunner{sb: sb, ca: ca, cred: cred}, nil
}

// Phases is the time of the last run's steps.
func (l *LocalRunner) Phases() Phases {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

// Run starts the run in the sandbox and streams its events. req.On, Mcp and the peer's
// other fields mean nothing here: no gateway is served to the guest, so a run has the tree
// and the model only.
func (l *LocalRunner) Run(ctx context.Context, req *agentv1.RunRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[agentv1.RunResponse], error) {
	l.mu.Lock()
	l.last = Phases{} // a run that fails must not report the one before it
	l.mu.Unlock()
	if req.GetPrompt() == "" {
		return nil, status.Error(codes.InvalidArgument, "give a prompt")
	}
	if err := checkDispatch(req); err != nil {
		return nil, err
	}
	model, ok := l.ca.Info().ResolveModel(JobRun, req.GetModel())
	if !ok || model == "" {
		return nil, status.Errorf(codes.InvalidArgument, "model %q is not one of agents.claude.models", req.GetModel())
	}
	for _, h := range req.GetEgressHosts() {
		if !(Dispatch{}).egressAllowed(h) {
			return nil, status.Errorf(codes.PermissionDenied, "egress host %s: a local run reaches the model API only", h)
		}
	}
	ph := new(Phases)
	ch := sandboxed(ctx, sandboxRun{
		prov: l.sb.Provider, fetch: l.sb.Fetch, agent: l.ca, cred: l.cred,
		repo: req.GetRepoUrl(), commit: req.GetCommit(),
		task:   Task{Prompt: req.GetPrompt(), Model: model, Job: JobRun, MaxTurns: int(req.GetMaxTurns()), EditPaths: req.GetEditPaths()},
		phases: ph,
	})
	return &localStream{ctx: ctx, ch: ch, done: func() {
		l.mu.Lock()
		l.last = *ph
		l.mu.Unlock()
	}}, nil
}

// localStream is a run's events as a stream a client reads with Recv.
type localStream struct {
	grpc.ClientStream // nil: the methods below are all a RunStreamer's reader calls
	ctx               context.Context
	ch                <-chan Event
	done              func()
	once              sync.Once
}

func (s *localStream) Context() context.Context { return s.ctx }

func (s *localStream) Recv() (*agentv1.RunResponse, error) {
	select {
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	case e, ok := <-s.ch:
		if !ok {
			s.once.Do(s.done)
			return nil, io.EOF
		}
		return &agentv1.RunResponse{Event: eventPB(e), RunId: "local"}, nil
	}
}
