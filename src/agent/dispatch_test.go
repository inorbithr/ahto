package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/inproc"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
	"github.com/inorbithr/ahto/src/sandbox"
)

const (
	testCred   = "fake-cred-value-0123456789"
	testRepo   = "https://example.com/acme/app.git"
	testCommit = "0123456789abcdef0123456789abcdef01234567"
	testBase   = "89abcdef0123456789abcdef0123456789abcdef"
)

// fakeBox is a sandbox provider and its one sandbox. It answers the three commands a
// sandboxed run sends (unpack, the agent, collect the diff) from a script.
type fakeBox struct {
	mu        sync.Mutex
	spec      sandbox.Spec
	execs     []sandbox.ExecRequest
	in        map[string][]byte
	destroyed bool
	// agent is the agent's exec; nil prints agentLines and exits 0.
	agent func(ctx context.Context, emit func(sandbox.Event)) (int, error)
	diff  []byte
}

var agentLines = []string{
	`{"type":"system","subtype":"init","model":"m"}`,
	`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"echo ` + testCred + ` > key.txt"}}]}}`,
	`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"wrote ` + testCred + `"}]}}`,
	`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"go test ./..."}}]}}`,
	`{"type":"result","subtype":"success","result":"Done; the key is ` + testCred + `.","is_error":false,"num_turns":2,"usage":{"input_tokens":10,"output_tokens":3}}`,
}

func (f *fakeBox) Name() string { return "fake" }
func (f *fakeBox) Capabilities() sandbox.Capabilities {
	return sandbox.Capabilities{Isolation: "microvm", Network: "egress-gate", MaxCopy: 1 << 20}
}

func (f *fakeBox) Create(_ context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	f.mu.Lock()
	f.spec, f.in = spec, map[string][]byte{}
	f.mu.Unlock()
	if r := spec.Egress.Report; r != nil {
		r(ModelAPIHost, 443, true)
		r("evil.example", 443, false)
	}
	return f, nil
}

func (f *fakeBox) ID() string { return "fake-1" }

func (f *fakeBox) Exec(ctx context.Context, req sandbox.ExecRequest, emit func(sandbox.Event)) (int, error) {
	f.mu.Lock()
	f.execs = append(f.execs, req)
	f.mu.Unlock()
	out := func(s string) { emit(sandbox.Event{Type: sandbox.EventStdout, Data: []byte(s)}) }
	script := strings.Join(req.Argv, " ")
	switch {
	case strings.Contains(script, "tar -xf"):
		out(testBase + "\n")
	case strings.Contains(script, `exec "$0"`):
		if f.agent != nil {
			return f.agent(ctx, emit)
		}
		for _, l := range agentLines {
			out(l + "\n")
		}
	case strings.Contains(script, "git diff --cached"):
		sum := sha256.Sum256(f.diff)
		out("  " + strconv.Itoa(len(f.diff)) + "\n" + hex.EncodeToString(sum[:]) + "  " + guestPatch + "\n")
	default:
		return 0, errors.New("unexpected command " + script)
	}
	return 0, nil
}

func (f *fakeBox) CopyIn(_ context.Context, path string, data []byte, _ fs.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.in[path] = data
	return nil
}

func (f *fakeBox) CopyOut(_ context.Context, path string) ([]byte, error) {
	switch path {
	case guestFiles:
		return []byte("key.txt\x00main.go\x00"), nil
	case guestPatch:
		return f.diff, nil
	}
	return nil, errors.New("no file " + path)
}

func (f *fakeBox) Stop(context.Context) error { return nil }
func (f *fakeBox) Destroy(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.destroyed = true
	return nil
}

func fakeFetch(context.Context, string, string) ([]byte, error) { return []byte("a tar"), nil }

// peerSettings has claude on with an API key, and takes dispatched runs of acme's repos.
func peerSettings() Settings {
	s := testSettings("http://127.0.0.1:1")
	s.Claude = Config{Enabled: true, Auth: AuthAPIKey, APIKey: testCred, Binary: "ahto-test-no-such-claude", Timeout: DefaultTimeout}
	s.Dispatch.Accept = true
	s.Dispatch.Repos = []string{"example.com/acme/*"}
	return s
}

// newPeer is a peer that takes dispatched runs into box.
func newPeer(t *testing.T, s Settings, box *fakeBox) (*Server, *runs.Store) {
	t.Helper()
	srv := NewServer(NewRegistry(s, Options{Version: "test"}))
	st := openRuns(t)
	srv.SetRuns(Runs{Store: st, Peer: "peer-b"})
	srv.SetDispatch(DispatchOptions{Providers: map[string]sandbox.Provider{DefaultProvider: box}, Fetch: fakeFetch})
	return srv, st
}

func dispatchReq(mut func(*agentv1.RunRequest)) *agentv1.DispatchRequest {
	run := &agentv1.RunRequest{Name: Claude, Prompt: "fix it", RepoUrl: testRepo, Commit: testCommit, EgressHosts: []string{"proxy.golang.org"}}
	if mut != nil {
		mut(run)
	}
	return &agentv1.DispatchRequest{Run: run, LeaseUntil: timestamppb.New(time.Now().Add(time.Minute)), CallerRunId: "r-caller"}
}

// asPerson is ctx with the metadata the gateway sends a backend for a signed-in person.
func asPerson(ctx context.Context, person string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, protocol.MDPerson, person)
}

// drain reads a Dispatch stream to its end: the messages, then the error that ended it
// (nil for a clean end).
func drain[T any](s interface{ Recv() (T, error) }) ([]T, error) {
	var out []T
	for {
		m, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		out = append(out, m)
	}
}

func TestCheckDispatch(t *testing.T) {
	ok := func() *agentv1.RunRequest {
		return &agentv1.RunRequest{Prompt: "p", RepoUrl: testRepo, Commit: testCommit, EgressHosts: []string{"proxy.golang.org"}}
	}
	if err := checkDispatch(ok()); err != nil {
		t.Fatalf("a good run: %v", err)
	}
	ssh := ok()
	ssh.RepoUrl = "git@example.com:acme/app.git"
	if err := checkDispatch(ssh); err != nil {
		t.Errorf("an scp-like ssh URL: %v", err)
	}
	for name, mut := range map[string]func(*agentv1.RunRequest){
		"caller dir":      func(r *agentv1.RunRequest) { r.Dir = "/home/someone/app" },
		"no repo":         func(r *agentv1.RunRequest) { r.RepoUrl = "" },
		"no commit":       func(r *agentv1.RunRequest) { r.Commit = "" },
		"local path":      func(r *agentv1.RunRequest) { r.RepoUrl = "/srv/app" },
		"file URL":        func(r *agentv1.RunRequest) { r.RepoUrl = "file:///srv/app" },
		"http URL":        func(r *agentv1.RunRequest) { r.RepoUrl = "http://example.com/acme/app.git" },
		"login in URL":    func(r *agentv1.RunRequest) { r.RepoUrl = "https://user:pw@example.com/acme/app.git" },
		"short commit":    func(r *agentv1.RunRequest) { r.Commit = "0123456" },
		"branch":          func(r *agentv1.RunRequest) { r.Commit = "main" },
		"bad provider":    func(r *agentv1.RunRequest) { r.Provider = "../fc" },
		"wildcard host":   func(r *agentv1.RunRequest) { r.EgressHosts = []string{"*.example.com"} },
		"star host":       func(r *agentv1.RunRequest) { r.EgressHosts = []string{"*"} },
		"address host":    func(r *agentv1.RunRequest) { r.EgressHosts = []string{"192.0.2.1"} },
		"v6 host":         func(r *agentv1.RunRequest) { r.EgressHosts = []string{"[2001:db8::1]"} },
		"host with port":  func(r *agentv1.RunRequest) { r.EgressHosts = []string{"example.com:22"} },
		"too many hosts":  func(r *agentv1.RunRequest) { r.EgressHosts = slices.Repeat([]string{"example.com"}, MaxEgressHosts+1) },
		"negative turns":  func(r *agentv1.RunRequest) { r.MaxTurns = -1 },
		"empty host name": func(r *agentv1.RunRequest) { r.EgressHosts = []string{""} },
	} {
		r := ok()
		mut(r)
		if err := checkDispatch(r); code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v, want INVALID_ARGUMENT", name, err)
		}
	}
}

func TestRepoAllowed(t *testing.T) {
	globs := []string{"example.com/acme/*", "example.org/one/app"}
	for key, want := range map[string]bool{
		"example.com/acme/app":       true,
		"example.org/one/app":        true,
		"example.com/acme/app/extra": false, // * does not cross a slash
		"example.com/other/app":      false,
		"example.org/one/app2":       false,
	} {
		if got := repoAllowed(globs, key); got != want {
			t.Errorf("%s: %v, want %v", key, got, want)
		}
	}
	if repoAllowed(nil, "example.com/acme/app") {
		t.Error("an empty list allows a repo")
	}
}

// TestDispatchRefusals: the peer refuses every run it must not take, before it makes a
// row or a sandbox.
func TestDispatchRefusals(t *testing.T) {
	base := context.Background()
	cases := []struct {
		name     string
		settings func(*Settings)
		opts     func(*DispatchOptions)
		public   bool
		person   string
		req      *agentv1.DispatchRequest
		want     codes.Code
	}{
		{name: "public", public: true, want: codes.PermissionDenied},
		{name: "accept off", settings: func(s *Settings) { s.Dispatch.Accept = false }, want: codes.PermissionDenied},
		{name: "no provider", opts: func(o *DispatchOptions) { o.Providers = nil }, want: codes.PermissionDenied},
		{name: "no person", person: "-", want: codes.PermissionDenied},
		{name: "expired lease", req: func() *agentv1.DispatchRequest {
			r := dispatchReq(nil)
			r.LeaseUntil = timestamppb.New(time.Now().Add(-time.Second))
			return r
		}(), want: codes.FailedPrecondition},
		{name: "no lease", req: func() *agentv1.DispatchRequest { r := dispatchReq(nil); r.LeaseUntil = nil; return r }(), want: codes.FailedPrecondition},
		{name: "no run", req: &agentv1.DispatchRequest{LeaseUntil: timestamppb.New(time.Now().Add(time.Minute))}, want: codes.InvalidArgument},
		{name: "sent on", req: dispatchReq(func(r *agentv1.RunRequest) { r.On = "peer-c" }), want: codes.InvalidArgument},
		{name: "no prompt", req: dispatchReq(func(r *agentv1.RunRequest) { r.Prompt = "" }), want: codes.InvalidArgument},
		{name: "caller path", req: dispatchReq(func(r *agentv1.RunRequest) { r.Dir = "/home/someone/app" }), want: codes.InvalidArgument},
		{name: "wildcard egress", req: dispatchReq(func(r *agentv1.RunRequest) { r.EgressHosts = []string{"*.golang.org"} }), want: codes.InvalidArgument},
		{name: "repo not allowed", req: dispatchReq(func(r *agentv1.RunRequest) { r.RepoUrl = "https://example.com/other/app.git" }), want: codes.PermissionDenied},
		{name: "no repos", settings: func(s *Settings) { s.Dispatch.Repos = nil }, want: codes.PermissionDenied},
		{name: "unknown provider", req: dispatchReq(func(r *agentv1.RunRequest) { r.Provider = "docker" }), want: codes.FailedPrecondition},
		{name: "not claude", req: dispatchReq(func(r *agentv1.RunRequest) { r.Name = Ollama }), want: codes.FailedPrecondition},
		{name: "claude off", settings: func(s *Settings) { s.Claude.Enabled = false }, want: codes.FailedPrecondition},
		{name: "no key", settings: func(s *Settings) { s.Claude.APIKey = "" }, want: codes.FailedPrecondition},
		{name: "no token", settings: func(s *Settings) { s.Claude.Auth = AuthSubscription }, want: codes.FailedPrecondition},
	}
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "")
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := peerSettings()
			if c.settings != nil {
				c.settings(&s)
			}
			box := &fakeBox{}
			srv, st := newPeer(t, s, box)
			if c.opts != nil {
				c.opts(&srv.dispatch)
			}
			srv.SetPublic(c.public)
			req := c.req
			if req == nil {
				req = dispatchReq(nil)
			}
			ctx := base
			if c.person != "-" {
				ctx = asPerson(base, "p-admin")
			}
			stream, err := dial(t, srv).Dispatch(ctx, req)
			if err == nil {
				_, err = drain[*agentv1.DispatchResponse](stream)
			}
			if code(err) != c.want {
				t.Fatalf("%v, want %v", err, c.want)
			}
			if rs, _ := st.List(base, runs.Filter{}); len(rs) != 0 {
				t.Errorf("a refused run made rows %+v", rs)
			}
			if box.spec.Egress != nil {
				t.Error("a refused run made a sandbox")
			}
		})
	}
}

// TestSandboxedRun: a run in the sandbox gets a clean tree, its credential in the
// agent's exec only, egress to the model API and the hosts it named, events scrubbed of
// the credential, and a patch; the sandbox is destroyed.
func TestSandboxedRun(t *testing.T) {
	box := &fakeBox{diff: []byte("+++ b/key.txt\n+" + testCred + "\n")}
	srv := NewServer(NewRegistry(peerSettings(), Options{Version: "test"}))
	a, err := srv.reg.Get(Claude)
	if err != nil {
		t.Fatal(err)
	}
	ca := a.(*claudeAgent)
	cred, err := ca.credential()
	if err != nil {
		t.Fatal(err)
	}
	res, err := Collect(context.Background(), sandboxed(context.Background(), sandboxRun{
		prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit,
		hosts: []string{"proxy.golang.org"}, task: Task{Prompt: "fix it"},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "Done; the key is [secret]." {
		t.Errorf("answer %q", res.Text)
	}
	var patch *Patch
	for _, e := range res.Events {
		if e.Kind == EventPatch {
			patch = e.Patch
		}
		all := e.Text
		if e.Tool != nil {
			all += string(e.Tool.Input) + e.Tool.Output
		}
		if strings.Contains(all, testCred) {
			t.Errorf("event %s holds the credential: %q", e.Kind, all)
		}
	}
	if patch == nil {
		t.Fatal("no patch event")
	}
	sum := sha256.Sum256(patch.Diff)
	switch {
	case strings.Join(patch.Files, ",") != "key.txt,main.go":
		t.Errorf("files %q", patch.Files)
	case strings.Join(patch.Commands, ";") != "echo [secret] > key.txt;go test ./...":
		t.Errorf("commands %q", patch.Commands)
	case strings.Join(patch.Hosts, ",") != ModelAPIHost || strings.Join(patch.RefusedHosts, ",") != "evil.example":
		t.Errorf("hosts %q, refused %q", patch.Hosts, patch.RefusedHosts)
	case patch.BaseCommit != testCommit || patch.Truncated:
		t.Errorf("patch %+v", patch)
	case strings.Contains(string(patch.Diff), testCred) || hex.EncodeToString(sum[:]) != patch.DiffSHA256:
		t.Errorf("diff %q, sha %s", patch.Diff, patch.DiffSHA256)
	}

	if got := strings.Join(box.spec.Egress.Hosts, ","); got != ModelAPIHost+",proxy.golang.org" {
		t.Errorf("egress %s", got)
	}
	if len(box.execs) != 3 {
		t.Fatalf("%d execs", len(box.execs))
	}
	for i, x := range box.execs {
		holds := slices.ContainsFunc(x.Env, func(v string) bool { return strings.Contains(v, testCred) })
		if holds != (i == 1) {
			t.Errorf("exec %d env %q", i, x.Env)
		}
		if strings.Contains(strings.Join(x.Argv, " "), testCred) {
			t.Errorf("exec %d argv holds the credential", i)
		}
		if x.UID != sandbox.GuestUser || x.Dir != "" {
			t.Errorf("exec %d runs as %d in %q", i, x.UID, x.Dir)
		}
	}
	if !slices.Contains(box.execs[1].Env, "ANTHROPIC_API_KEY="+testCred) {
		t.Errorf("the agent has no key: %q", box.execs[1].Env)
	}
	for p, data := range box.in {
		if !strings.HasPrefix(p, "/tmp/") || strings.Contains(string(data), testCred) {
			t.Errorf("copied in %s: %q", p, data)
		}
	}
	if string(box.in[guestPrompt]) != "fix it" {
		t.Errorf("prompt %q", box.in[guestPrompt])
	}
	if !box.destroyed {
		t.Error("the sandbox is left")
	}
}

// TestSandboxedRunFails: an agent that fails still yields a patch and a destroyed
// sandbox, and its error is scrubbed of the credential.
func TestSandboxedRunFails(t *testing.T) {
	box := &fakeBox{agent: func(_ context.Context, emit func(sandbox.Event)) (int, error) {
		emit(sandbox.Event{Type: sandbox.EventStderr, Data: []byte("auth failed for " + testCred)})
		return 1, nil
	}}
	srv := NewServer(NewRegistry(peerSettings(), Options{Version: "test"}))
	a, _ := srv.reg.Get(Claude)
	ca := a.(*claudeAgent)
	cred, _ := ca.credential()
	var patch bool
	var errText string
	for e := range sandboxed(context.Background(), sandboxRun{prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"}}) {
		patch = patch || e.Kind == EventPatch
		if e.Kind == EventError {
			errText = e.Text
		}
	}
	if !patch || !box.destroyed || !strings.Contains(errText, "exited with 1") || strings.Contains(errText, testCred) {
		t.Errorf("patch %v, destroyed %v, error %q", patch, box.destroyed, errText)
	}
}

// personConn is a connection to a peer's backend that sends what the peer's gateway
// would: the signed-in person.
type personConn struct{ cc grpc.ClientConnInterface }

func (p personConn) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	return p.cc.Invoke(asPerson(ctx, "p-admin"), method, args, reply, opts...)
}

func (p personConn) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	return p.cc.NewStream(asPerson(ctx, "p-admin"), desc, method, opts...)
}

// newCaller is a peer that sends runs on to the peer named "linux", served by impl.
func newCaller(t *testing.T, impl agentv1.AgentServiceServer, lease time.Duration) (*Server, *runs.Store) {
	t.Helper()
	p, err := inproc.New()
	if err != nil {
		t.Fatal(err)
	}
	agentv1.RegisterAgentServiceServer(p.Server, impl)
	p.Serve()
	t.Cleanup(p.Close)
	s := testSettings("http://127.0.0.1:1")
	s.Dispatch.Peers = map[string]DispatchPeer{"linux": {URL: "http://127.0.0.1:1", PeerID: testPeerID}}
	srv := NewServer(NewRegistry(s, Options{Version: "test"}))
	st := openRuns(t)
	srv.SetRuns(Runs{Store: st, Peer: "peer-a", Lease: lease})
	srv.SetDispatch(DispatchOptions{Dial: func(context.Context, DispatchPeer) (grpc.ClientConnInterface, func() error, error) {
		return personConn{p.Conn}, func() error { return nil }, nil
	}})
	return srv, st
}

// TestDispatchTwoPeers: a run with on set goes to the peer, which runs it in its
// sandbox; the caller streams its events, ending with the patch, and both run tables
// hold the run, finished.
func TestDispatchTwoPeers(t *testing.T) {
	ctx := context.Background()
	box := &fakeBox{diff: []byte("+x\n")}
	peer, peerSt := newPeer(t, peerSettings(), box)
	caller, callerSt := newCaller(t, peer, 0)
	c := dial(t, caller)

	stream, err := c.Run(ctx, &agentv1.RunRequest{
		Name: Claude, Prompt: "fix it", On: "linux", RepoUrl: testRepo, Commit: testCommit, EgressHosts: []string{"proxy.golang.org"},
	})
	if err != nil {
		t.Fatal(err)
	}
	msgs, err := drain[*agentv1.RunResponse](stream)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	var patch *agentv1.Patch
	for _, m := range msgs {
		kinds = append(kinds, m.GetEvent().GetKind())
		if p := m.GetEvent().GetPatch(); p != nil {
			patch = p
		}
		if strings.Contains(m.String(), testCred) {
			t.Errorf("the caller saw the credential: %v", m)
		}
	}
	if got := strings.Join(kinds, ","); got != "tool_call,tool_result,tool_call,usage,patch,done" {
		t.Errorf("kinds %s", got)
	}
	if patch == nil || patch.GetBaseCommit() != testCommit || len(patch.GetFiles()) != 2 || string(patch.GetDiff()) != "+x\n" {
		t.Fatalf("patch %v", patch)
	}
	id := msgs[0].GetRunId()
	r, err := callerSt.Get(ctx, id)
	if err != nil || r.State != runs.Finished || r.Peer != "linux" || r.BaseCommit != testCommit {
		t.Fatalf("caller row %+v %v", r, err)
	}
	k, evs := eventKinds(t, c, id)
	if k != "state:queued,state:assigned,state:running,prompt,tool_call,tool_result,tool_call,usage,answer,patch,state:finished" {
		t.Errorf("caller log %s", k)
	}
	if last := evs[len(evs)-2]; !strings.HasPrefix(last.GetText(), "files: key.txt, main.go\ncommands: echo [secret] > key.txt; go test ./...\nhosts: api.anthropic.com\nrefused hosts: evil.example\nbase: "+testCommit) {
		t.Errorf("patch summary %q", last.GetText())
	}
	pr, err := peerSt.List(ctx, runs.Filter{})
	if err != nil || len(pr) != 1 || pr[0].State != runs.Finished || pr[0].Peer != "peer-b" {
		t.Fatalf("peer rows %+v %v", pr, err)
	}
}

// TestDispatchDeclined: a peer that refuses the run ends the caller's row failed with
// the peer's reason, after the refusal put it back in the queue.
func TestDispatchDeclined(t *testing.T) {
	ctx := context.Background()
	s := peerSettings()
	s.Dispatch.Repos = []string{"example.com/other/*"}
	peer, _ := newPeer(t, s, &fakeBox{})
	caller, callerSt := newCaller(t, peer, 0)
	_, _, err := caller.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit})
	if code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "peer linux") {
		t.Fatalf("%v", err)
	}
	rs, _ := callerSt.List(ctx, runs.Filter{})
	if len(rs) != 1 || rs[0].State != runs.Failed || !strings.Contains(rs[0].Error, "agents.dispatch.repos") {
		t.Fatalf("rows %+v", rs)
	}
	evs, _ := callerSt.Events(ctx, rs[0].ID, 0, 0)
	var states []string
	for _, e := range evs {
		states = append(states, string(e.To))
	}
	if got := strings.Join(states, ","); got != "queued,assigned,queued,failed" {
		t.Errorf("states %s", got)
	}

	// A peer the caller does not know, or a run with a caller path, is refused before a row.
	for _, req := range []*agentv1.RunRequest{
		{Name: Claude, Prompt: "x", On: "nowhere", RepoUrl: testRepo, Commit: testCommit},
		{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit, Dir: "/home/someone/app"},
		{Name: Claude, Prompt: "x", RepoUrl: testRepo, Commit: testCommit},
	} {
		if _, _, err := caller.start(ctx, req); err == nil {
			t.Errorf("%v was taken", req)
		}
	}
	if rs, _ := callerSt.List(ctx, runs.Filter{}); len(rs) != 1 {
		t.Errorf("%d rows", len(rs))
	}
}

// deadPeer takes a run, then never sends another message, as a peer that died or lost
// its network does.
type deadPeer struct {
	agentv1.UnimplementedAgentServiceServer
}

func (deadPeer) Dispatch(_ *agentv1.DispatchRequest, s grpc.ServerStreamingServer[agentv1.DispatchResponse]) error {
	if err := s.Send(&agentv1.DispatchResponse{Accepted: true, RunId: "r-peer", Peer: "peer-b"}); err != nil {
		return err
	}
	<-s.Context().Done()
	return s.Context().Err()
}

// TestDispatchPeerDies: a peer that stops answering ends the caller's stream, and the
// caller's row, no longer renewed, runs out its lease and ends lost.
func TestDispatchPeerDies(t *testing.T) {
	ctx := context.Background()
	const lease = 600 * time.Millisecond
	caller, st := newCaller(t, deadPeer{}, lease)
	start := time.Now()
	ch, id, err := caller.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit})
	if err != nil {
		t.Fatal(err)
	}
	res, err := Collect(ctx, ch)
	if err == nil || !strings.Contains(err.Error(), "peer linux stopped answering") {
		t.Fatalf("%+v %v", res, err)
	}
	if d := time.Since(start); d < lease {
		t.Errorf("gave up after %v, before the lease", d)
	}
	r, _ := st.Get(ctx, id)
	if r.State != runs.Running {
		t.Fatalf("the row of a run the peer may still hold is %s", r.State)
	}
	time.Sleep(time.Until(r.LeaseUntil) + 50*time.Millisecond)
	lost, err := st.Expire(ctx, time.Now())
	if err != nil || len(lost) != 1 || lost[0].ID != id {
		t.Fatalf("expired %+v %v", lost, err)
	}
	if r, _ := st.Get(ctx, id); r.State != runs.Lost {
		t.Errorf("state %s", r.State)
	}
}

// testPeerID is the node id of the peer named "linux" in these tests.
const testPeerID = "12D3KooWPjceQrSwdWXPyLLeABRXmuqt69Rg3sBYbU1Nft9HyQ6X"

// TestDispatchSettings: a peer URL is https, or plain http to a loopback host only, with
// no login or path; a peer has a node id; a peer name is a plain name; a repo glob is
// host/path, never a URL.
func TestDispatchSettings(t *testing.T) {
	good := Dispatch{
		Peers: map[string]DispatchPeer{"linux": {URL: "https://peer.example.com:8443", PeerID: testPeerID}, "here": {URL: "http://127.0.0.1:9090", PeerID: testPeerID}},
		Repos: []string{"github.com/acme/*"},
	}
	if errs := good.validate(); len(errs) > 0 {
		t.Fatalf("good settings: %v", errs)
	}
	for name, d := range map[string]Dispatch{
		"plain http":    {Peers: map[string]DispatchPeer{"p": {URL: "http://peer.example.com:9090", PeerID: testPeerID}}},
		"login":         {Peers: map[string]DispatchPeer{"p": {URL: "https://u:pw@peer.example.com", PeerID: testPeerID}}},
		"path":          {Peers: map[string]DispatchPeer{"p": {URL: "https://peer.example.com/api", PeerID: testPeerID}}},
		"other scheme":  {Peers: map[string]DispatchPeer{"p": {URL: "ftp://peer.example.com", PeerID: testPeerID}}},
		"no URL":        {Peers: map[string]DispatchPeer{"p": {PeerID: testPeerID}}},
		"bad peer name": {Peers: map[string]DispatchPeer{"a/b": {URL: "https://peer.example.com", PeerID: testPeerID}}},
		"no peer id":    {Peers: map[string]DispatchPeer{"p": {URL: "https://peer.example.com"}}},
		"bad peer id":   {Peers: map[string]DispatchPeer{"p": {URL: "https://peer.example.com", PeerID: "peer.example.com"}}},
		"dotted name":   {Peers: map[string]DispatchPeer{"a.b": {URL: "https://peer.example.com", PeerID: testPeerID}}},
		"URL as repo":   {Repos: []string{"https://github.com/acme/*"}},
		"bad glob":      {Repos: []string{"github.com/acme/["}},
		"empty glob":    {Repos: []string{""}},
	} {
		if errs := d.validate(); len(errs) == 0 {
			t.Errorf("%s: no error", name)
		}
	}
}
