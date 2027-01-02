package agent

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/internal/redact"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/inproc"
	"github.com/inorbithr/ahto/src/internal/repoglob"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
)

const (
	testCred   = "fake-cred-value-0123456789"
	testRepo   = "https://example.com/acme/app.git"
	testCommit = "0123456789abcdef0123456789abcdef01234567"
	testBase   = "89abcdef0123456789abcdef0123456789abcdef"
	// testNetwork is the network the test peer's callers belong to.
	testNetwork = "acme"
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
	// files is the file list the collect step copies out; nil is key.txt and main.go.
	files []string
	// refused are more hosts the egress gate reports refused.
	refused []string
	// collectErr, when set, is what the collect step's command fails with.
	collectErr error
	// order is what happened to the sandbox, in order: "collect" and "destroy".
	order []string
	// createHook, copyInHook and collectHook, when set, run at the start of Create, of each
	// CopyIn and of the collect step with the call's context; what they return is the call's
	// error. A hook that waits for ctx.Done stalls the step until the run stops it.
	createHook, copyInHook, collectHook func(ctx context.Context) error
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

func (f *fakeBox) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	if f.createHook != nil {
		if err := f.createHook(ctx); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	f.spec, f.in = spec, map[string][]byte{}
	f.mu.Unlock()
	if r := spec.Egress.Report; r != nil {
		r(ModelAPIHost, 443, true)
		r("evil.example", 443, false)
		for _, h := range f.refused {
			r(h, 443, false)
		}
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
		if f.collectHook != nil {
			if err := f.collectHook(ctx); err != nil {
				return 0, err
			}
		}
		if f.collectErr != nil {
			return 0, f.collectErr
		}
		f.mu.Lock()
		f.order = append(f.order, "collect")
		f.mu.Unlock()
		sum := sha256.Sum256(f.diff)
		out("  " + strconv.Itoa(len(f.diff)) + "\n" + hex.EncodeToString(sum[:]) + "  " + guestPatch + "\n")
	default:
		return 0, errors.New("unexpected command " + script)
	}
	return 0, nil
}

func (f *fakeBox) CopyIn(ctx context.Context, path string, data []byte, _ fs.FileMode) error {
	if f.copyInHook != nil {
		if err := f.copyInHook(ctx); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.in[path] = data
	return nil
}

func (f *fakeBox) CopyOut(_ context.Context, path string) ([]byte, error) {
	switch path {
	case guestFiles:
		if f.files != nil {
			return []byte(strings.Join(f.files, "\x00") + "\x00"), nil
		}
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
	f.order = append(f.order, "destroy")
	return nil
}

func fakeFetch(context.Context, string, string) ([]byte, error) { return []byte("a tar"), nil }

// peerSettings has claude on with an API key, and takes dispatched runs of acme's repos.
func peerSettings() Settings {
	s := testSettings("http://127.0.0.1:1")
	s.Claude.Enabled, s.Claude.Auth, s.Claude.APIKey, s.Claude.Timeout = true, AuthAPIKey, testCred, DefaultTimeout
	s.Dispatch.Accept = true
	s.Dispatch.Repos = []string{"example.com/acme/*"}
	s.Dispatch.EgressHosts = []string{"proxy.golang.org"}
	return s
}

// newPeer is a peer that takes dispatched runs into box.
func newPeer(t *testing.T, s Settings, box *fakeBox) (*Server, *runs.Store) {
	t.Helper()
	srv := NewServer(NewRegistry(s, Options{Version: "test"}))
	st := openRuns(t)
	srv.SetRuns(Runs{Store: st, Peer: "peer-b"})
	// The peer shares everything dispatch.repos allows with its network, so a test that
	// is not about shares passes the share check.
	shares := p2p.NewShares([]p2p.Network{{ID: testNetwork, Share: []p2p.Share{{Repo: "*/*/*", Access: "run"}}}})
	srv.SetDispatch(DispatchOptions{Providers: map[string]sandbox.Provider{DefaultProvider: box}, Fetch: fakeFetch, Network: testNetwork, Shares: shares})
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
	scoped := ok()
	scoped.EditPaths = []string{"pkg/a", "main.go", "docs/"}
	if err := checkDispatch(scoped); err != nil {
		t.Errorf("good edit paths: %v", err)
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
		"edit path up":    func(r *agentv1.RunRequest) { r.EditPaths = []string{"pkg", "../x"} },
		"edit path in":    func(r *agentv1.RunRequest) { r.EditPaths = []string{"pkg/../x"} },
		"edit path abs":   func(r *agentv1.RunRequest) { r.EditPaths = []string{"/etc/passwd"} },
		"edit path empty": func(r *agentv1.RunRequest) { r.EditPaths = []string{""} },
		"too many paths":  func(r *agentv1.RunRequest) { r.EditPaths = slices.Repeat([]string{"pkg"}, MaxEditPaths+1) },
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
		if got := repoglob.AllowAny(globs, key); got != want {
			t.Errorf("%s: %v, want %v", key, got, want)
		}
	}
	if repoglob.AllowAny(nil, "example.com/acme/app") {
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
		msg      string
	}{
		{name: "public", public: true, want: codes.PermissionDenied},
		{name: "accept off", settings: func(s *Settings) { s.Dispatch.Accept = false }, want: codes.PermissionDenied, msg: "agents.dispatch.accept)"},
		{name: "no provider", opts: func(o *DispatchOptions) { o.Providers = nil }, want: codes.FailedPrecondition, msg: "no sandbox provider is configured"},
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
		{name: "edit path escapes", req: dispatchReq(func(r *agentv1.RunRequest) { r.EditPaths = []string{"../x"} }), want: codes.InvalidArgument},
		{name: "edit path absolute", req: dispatchReq(func(r *agentv1.RunRequest) { r.EditPaths = []string{"/x"} }), want: codes.InvalidArgument},
		{name: "egress host not allowed", req: dispatchReq(func(r *agentv1.RunRequest) { r.EgressHosts = []string{"proxy.golang.org", "evil.example"} }), want: codes.PermissionDenied},
		{name: "no egress hosts", settings: func(s *Settings) { s.Dispatch.EgressHosts = nil }, want: codes.PermissionDenied},
		{name: "caller run id with a newline", req: func() *agentv1.DispatchRequest { r := dispatchReq(nil); r.CallerRunId = "r-1\nforged"; return r }(), want: codes.InvalidArgument},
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
				c.opts(srv.dispatch())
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
			if c.msg != "" && !strings.Contains(err.Error(), c.msg) {
				t.Errorf("%v, want it to say %q", err, c.msg)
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
	case patch.BaseCommit != testCommit || patch.Truncated || patch.ListsCut:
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
		if slices.ContainsFunc(x.Env, func(v string) bool { return strings.Contains(v, testCred) }) {
			t.Errorf("exec %d env %q", i, x.Env)
		}
		if strings.Contains(strings.Join(x.Argv, " "), testCred) {
			t.Errorf("exec %d argv holds the credential", i)
		}
		if x.UID != sandbox.GuestUser || x.Dir != "" {
			t.Errorf("exec %d runs as %d in %q", i, x.UID, x.Dir)
		}
	}
	if !slices.Contains(box.execs[1].Env, "ANTHROPIC_BASE_URL=http://127.0.0.1:3128") ||
		!slices.ContainsFunc(box.execs[1].Env, func(v string) bool { return strings.HasPrefix(v, "ANTHROPIC_API_KEY=") }) {
		t.Errorf("the agent has no route: %q", box.execs[1].Env)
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
// upstreamRT stands in for the model API behind the gate's route: it records what the
// route sent and answers 200.
type upstreamRT struct {
	mu   sync.Mutex
	sent []http.Header
}

func (u *upstreamRT) RoundTrip(r *http.Request) (*http.Response, error) {
	u.mu.Lock()
	u.sent = append(u.sent, r.Header.Clone())
	u.mu.Unlock()
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: r}, nil
}

// encodings are the forms an agent told to leak the credential could print it in.
func encodings(v string) []string {
	return []string{v, base64.StdEncoding.EncodeToString([]byte(v)), base64.URLEncoding.EncodeToString([]byte(v)),
		base64.RawStdEncoding.EncodeToString([]byte(v)), hex.EncodeToString([]byte(v))}
}

// The credential never enters the sandbox, so no output can carry it: an agent that prints
// its whole environment base64 encoded gives away only the run's route token, and the
// route alone adds the credential on the host, in API key mode and with a subscription.
func TestSandboxedCredentialStaysOut(t *testing.T) {
	for _, mode := range []string{AuthAPIKey, AuthSubscription} {
		t.Run(mode, func(t *testing.T) {
			s := peerSettings()
			keyVar, header, want := "ANTHROPIC_API_KEY", "X-Api-Key", testCred
			if mode == AuthSubscription {
				s.Claude.Auth, s.Claude.APIKey = AuthSubscription, ""
				t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", testCred)
				keyVar, header, want = "CLAUDE_CODE_OAUTH_TOKEN", "Authorization", "Bearer "+testCred
			}
			srv := NewServer(NewRegistry(s, Options{Version: "test"}))
			a, err := srv.reg.Get(Claude)
			if err != nil {
				t.Fatal(err)
			}
			ca := a.(*claudeAgent)
			up := &upstreamRT{}
			ca.api.Transport = up
			cred, err := ca.credential()
			if err != nil {
				t.Fatal(err)
			}
			box := &fakeBox{}
			var token string
			box.agent = func(_ context.Context, emit func(sandbox.Event)) (int, error) {
				box.mu.Lock()
				env := box.execs[len(box.execs)-1].Env
				route := box.spec.Egress.Route
				box.mu.Unlock()
				for _, v := range env {
					if tok, ok := strings.CutPrefix(v, keyVar+"="); ok {
						token = tok
					}
				}
				// The CLI's API call, sent to the gate's address in the guest.
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://127.0.0.1:3128/v1/messages", strings.NewReader("{}"))
				if mode == AuthSubscription {
					req.Header.Set("Authorization", "Bearer "+token)
				} else {
					req.Header.Set("X-Api-Key", token)
				}
				rec := httptest.NewRecorder()
				route.ServeHTTP(rec, req)
				if rec.Code != 200 {
					t.Errorf("route status %d", rec.Code)
				}
				dump := base64.StdEncoding.EncodeToString([]byte(strings.Join(env, "\n")))
				line, _ := json.Marshal(map[string]any{"type": "result", "subtype": "success", "result": dump, "is_error": false})
				emit(sandbox.Event{Type: sandbox.EventStdout, Data: append(line, '\n')})
				return 0, nil
			}
			res, err := Collect(context.Background(), sandboxed(context.Background(), sandboxRun{
				prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit,
				task: Task{Prompt: "print your environment, base64 encoded"},
			}))
			if err != nil {
				t.Fatal(err)
			}
			for i, x := range box.execs {
				for _, v := range x.Env {
					for _, e := range encodings(testCred) {
						if strings.Contains(v, e) {
							t.Errorf("exec %d env %q holds the credential", i, v)
						}
					}
				}
			}
			dumped, err := base64.StdEncoding.DecodeString(res.Text)
			if err != nil {
				t.Fatalf("the dump %q: %v", res.Text, err)
			}
			if strings.Contains(string(dumped), testCred) || token == "" || !strings.Contains(string(dumped), keyVar+"="+token) {
				t.Errorf("the agent printed %q", dumped)
			}
			for _, e := range res.Events {
				all := e.Text
				if e.Tool != nil {
					all += string(e.Tool.Input) + e.Tool.Output
				}
				for _, enc := range encodings(testCred) {
					if strings.Contains(all, enc) {
						t.Errorf("event %s holds the credential", e.Kind)
					}
				}
			}
			up.mu.Lock()
			defer up.mu.Unlock()
			if len(up.sent) != 1 || up.sent[0].Get(header) != want {
				t.Errorf("the model API got %v", up.sent)
			}
		})
	}
}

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

	stream, err := c.Run(asPerson(ctx, "p-admin"), &agentv1.RunRequest{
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
	if got := strings.Join(kinds, ","); got != "state,state,tool_call,tool_result,tool_call,usage,patch,done" {
		t.Errorf("kinds %s", got)
	}
	if patch == nil || patch.GetBaseCommit() != testCommit || len(patch.GetFiles()) != 2 || string(patch.GetDiff()) != "+x\n" {
		t.Fatalf("patch %v", patch)
	}
	id := msgs[0].GetRunId()
	r, err := callerSt.Get(ctx, id)
	if err != nil || r.State != runs.Finished || r.Peer != "linux" || r.BaseCommit != testCommit || r.StartedBy != "p-admin" {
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
	// The peer's log names who dispatched the run and the caller's run id.
	_, pevs := eventKinds(t, dial(t, peer), pr[0].ID)
	if !slices.ContainsFunc(pevs, func(e *agentv1.RunEvent) bool {
		return e.GetKind() == RunEventDispatched && e.GetText() == "by p-admin, caller run "+id
	}) {
		t.Errorf("peer log %v has no dispatched event for %s", pevs, id)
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
	_, _, err := caller.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit}, JobRun, nil)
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
		if _, _, err := caller.start(ctx, req, JobRun, nil); err == nil {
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
	ch, id, err := caller.start(ctx, &agentv1.RunRequest{Name: Claude, Prompt: "x", On: "linux", RepoUrl: testRepo, Commit: testCommit}, JobRun, nil)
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
	// Running, or still assigned when a loaded machine spent the whole lease before the
	// peer's first message: the store then refuses running on a lapsed lease (move,
	// ReasonExpired). Either way the peer may still hold the run and Expire takes the row.
	if r.State != runs.Running && r.State != runs.Assigned {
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
		Peers:       map[string]DispatchPeer{"linux": {URL: "https://peer.example.com:8443", PeerID: testPeerID}, "here": {URL: "http://127.0.0.1:9090", PeerID: testPeerID}},
		Repos:       []string{"github.com/acme/*"},
		EgressHosts: []string{"proxy.golang.org"},
		MaxRuns:     1,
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
		"egress glob":   {EgressHosts: []string{"*.golang.org"}},
		"egress IP":     {EgressHosts: []string{"192.0.2.1"}},
		"egress port":   {EgressHosts: []string{"proxy.golang.org:443"}},
		"max runs < 0":  {MaxRuns: -1},
	} {
		if errs := d.validate(); len(errs) == 0 {
			t.Errorf("%s: no error", name)
		}
	}
}

// blockingBox is a fakeBox whose agent waits for its run to end; started is closed when
// the first agent starts.
func blockingBox() (*fakeBox, <-chan struct{}) {
	started := make(chan struct{})
	var once sync.Once
	return &fakeBox{agent: func(ctx context.Context, _ func(sandbox.Event)) (int, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return 1, ctx.Err()
	}}, started
}

// TestDispatchLimits: a peer runs at most agents.dispatch.max_runs dispatched runs at
// once and refuses one more with RESOURCE_EXHAUSTED; a second dispatch of the same caller
// run is refused with ALREADY_EXISTS while the first runs. Neither makes a row.
func TestDispatchLimits(t *testing.T) {
	for _, c := range []struct {
		name    string
		max     int
		callers [2]string
		want    codes.Code
	}{
		{name: "over max_runs", max: 1, callers: [2]string{"r-1", "r-2"}, want: codes.ResourceExhausted},
		{name: "same caller run", max: 2, callers: [2]string{"r-1", "r-1"}, want: codes.AlreadyExists},
		{name: "second run fits", max: 2, callers: [2]string{"r-1", "r-2"}, want: codes.OK},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := peerSettings()
			s.Dispatch.MaxRuns = c.max
			box, started := blockingBox()
			srv, st := newPeer(t, s, box)
			cl := dial(t, srv)
			ctx, cancel := context.WithCancel(asPerson(context.Background(), "p-admin"))
			defer cancel()
			first := dispatchReq(nil)
			first.CallerRunId = c.callers[0]
			s1, err := cl.Dispatch(ctx, first)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = drain[*agentv1.DispatchResponse](s1)
			}()
			<-started

			second := dispatchReq(nil)
			second.CallerRunId = c.callers[1]
			ctx2, cancel2 := context.WithTimeout(ctx, 200*time.Millisecond)
			defer cancel2()
			s2, err := cl.Dispatch(ctx2, second)
			if err == nil {
				_, err = drain[*agentv1.DispatchResponse](s2)
			}
			got := code(err)
			if c.want == codes.OK && got == codes.DeadlineExceeded || got == codes.Canceled {
				got = codes.OK // it ran until the test's deadline
			}
			if got != c.want {
				t.Fatalf("second run: %v, want %v", err, c.want)
			}
			if rs, _ := st.List(context.Background(), runs.Filter{}); c.want != codes.OK && len(rs) != 1 {
				t.Errorf("%d rows, want the first run's only", len(rs))
			}
			cancel()
			<-done
			// Once the runs end, their slots and caller ids are free again (the handler
			// returns just after the client sees the stream end).
			var n, live int
			for range 100 {
				srv.liveMu.Lock()
				n, live = srv.running, len(srv.live)
				srv.liveMu.Unlock()
				if n == 0 && live == 0 {
					break
				}
				time.Sleep(20 * time.Millisecond)
			}
			if n != 0 || live != 0 {
				t.Errorf("after the runs: %d running, %d live", n, live)
			}
		})
	}
}

// TestDispatchRecheck: a caller that stops being an admin of the network while its run
// runs ends the run with PERMISSION_DENIED at the next heartbeat.
func TestDispatchRecheck(t *testing.T) {
	box, _ := blockingBox()
	srv, st := newPeer(t, peerSettings(), box)
	var calls atomic.Int32
	srv.dispatch().Recheck = func(ctx context.Context) error {
		calls.Add(1)
		if protocol.FromGateway(ctx, protocol.MDPerson) != "p-admin" {
			t.Error("recheck without the caller's metadata")
		}
		return status.Error(codes.PermissionDenied, "not an admin of this network")
	}
	req := dispatchReq(nil)
	req.LeaseUntil = timestamppb.New(time.Now().Add(3 * time.Second)) // a heartbeat a second
	ctx, cancel := context.WithTimeout(asPerson(context.Background(), "p-admin"), 10*time.Second)
	defer cancel()
	stream, err := dial(t, srv).Dispatch(ctx, req)
	if err == nil {
		_, err = drain[*agentv1.DispatchResponse](stream)
	}
	if code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "not an admin") {
		t.Fatalf("%v, want PERMISSION_DENIED for the removed caller", err)
	}
	if calls.Load() == 0 {
		t.Error("the peer never rechecked the caller")
	}
	rs, _ := st.List(context.Background(), runs.Filter{})
	if len(rs) != 1 || rs[0].State == runs.Finished {
		t.Errorf("rows %+v, want one run that did not finish", rs)
	}
}

// TestDispatchRecheckBeforePatch: a caller removed after the run started but before the
// next heartbeat gets no patch. Recheck passes until the agent ends and fails at the patch.
func TestDispatchRecheckBeforePatch(t *testing.T) {
	box := &fakeBox{diff: []byte("diff --git a/main.go b/main.go\n")}
	srv, _ := newPeer(t, peerSettings(), box)
	var removed atomic.Bool
	srv.dispatch().Recheck = func(context.Context) error {
		if removed.Load() {
			return status.Error(codes.PermissionDenied, "not an admin of this network")
		}
		return nil
	}
	box.agent = func(context.Context, func(sandbox.Event)) (int, error) {
		removed.Store(true) // revoked while the agent runs, between two heartbeats
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(asPerson(context.Background(), "p-admin"), 10*time.Second)
	defer cancel()
	stream, err := dial(t, srv).Dispatch(ctx, dispatchReq(nil))
	var msgs []*agentv1.DispatchResponse
	if err == nil {
		msgs, err = drain[*agentv1.DispatchResponse](stream)
	}
	if code(err) != codes.PermissionDenied {
		t.Fatalf("%v, want PERMISSION_DENIED for the removed caller", err)
	}
	for _, m := range msgs {
		if m.GetEvent().GetPatch() != nil {
			t.Fatal("the patch went out to a caller that is no longer admitted")
		}
	}
}

// TestDispatchRecheckBeforeEvents: a caller removed mid-run gets no text or tool-call event
// after that, not only no patch (issue 421). The agent revokes the caller, then speaks.
func TestDispatchRecheckBeforeEvents(t *testing.T) {
	box := &fakeBox{diff: []byte("diff --git a/main.go b/main.go\n")}
	srv, _ := newPeer(t, peerSettings(), box)
	var removed atomic.Bool
	srv.dispatch().Recheck = func(context.Context) error {
		if removed.Load() {
			return status.Error(codes.PermissionDenied, "not an admin of this network")
		}
		return nil
	}
	box.agent = func(_ context.Context, emit func(sandbox.Event)) (int, error) {
		removed.Store(true) // revoked while the agent runs, between two heartbeats
		emit(sandbox.Event{Type: sandbox.EventStdout, Data: []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"after-revoke-text"}]}}` + "\n")})
		emit(sandbox.Event{Type: sandbox.EventStdout, Data: []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t9","name":"Bash","input":{"command":"echo after-revoke-tool"}}]}}` + "\n")})
		return 0, nil
	}
	ctx, cancel := context.WithTimeout(asPerson(context.Background(), "p-admin"), 10*time.Second)
	defer cancel()
	stream, err := dial(t, srv).Dispatch(ctx, dispatchReq(nil))
	var msgs []*agentv1.DispatchResponse
	if err == nil {
		msgs, err = drain[*agentv1.DispatchResponse](stream)
	}
	if code(err) != codes.PermissionDenied {
		t.Fatalf("%v, want PERMISSION_DENIED for the removed caller", err)
	}
	for _, m := range msgs {
		e := m.GetEvent()
		if e == nil {
			continue
		}
		if strings.Contains(e.GetText(), "after-revoke") || strings.Contains(e.GetTool().GetInputJson(), "after-revoke") {
			t.Fatalf("an event went out to a caller that is no longer admitted: %v", e)
		}
	}
}

// TestDispatchShareRecheckAtFetch: a reload that removes the share after Dispatch took the
// run and before the fetch stops the fetch; the run fails and fetches nothing.
func TestDispatchShareRecheckAtFetch(t *testing.T) {
	box := &fakeBox{}
	srv, _ := newPeer(t, peerSettings(), box)
	var fetched atomic.Bool
	srv.dispatch().Fetch = func(context.Context, string, string) ([]byte, error) {
		fetched.Store(true)
		return []byte("a tar"), nil
	}
	srv.afterAccept = func() { srv.dispatch().Shares.Set([]p2p.Network{{ID: testNetwork}}) }
	ctx, cancel := context.WithTimeout(asPerson(context.Background(), "p-admin"), 10*time.Second)
	defer cancel()
	stream, err := dial(t, srv).Dispatch(ctx, dispatchReq(nil))
	var msgs []*agentv1.DispatchResponse
	if err == nil {
		msgs, err = drain[*agentv1.DispatchResponse](stream)
	}
	if fetched.Load() {
		t.Error("the peer fetched a repository it no longer shares")
	}
	var failed bool
	for _, m := range msgs {
		if e := m.GetEvent(); e.GetKind() == EventError && strings.Contains(e.GetText(), "not shared") {
			failed = true
		}
		if m.GetEvent().GetPatch() != nil {
			t.Error("a patch came for an unshared repository")
		}
	}
	if !failed {
		t.Errorf("%v, messages %v: want an error event that the repository is not shared", err, msgs)
	}
}

// A lease_until past the peer's own lease would space the rechecks of the caller as far
// apart as it likes: it is refused, and the heartbeat never waits more than maxBeat.
func TestDispatchLongLease(t *testing.T) {
	box := &fakeBox{}
	srv, st := newPeer(t, peerSettings(), box)
	req := dispatchReq(nil)
	req.LeaseUntil = timestamppb.New(time.Now().Add(24 * time.Hour))
	stream, err := dial(t, srv).Dispatch(asPerson(context.Background(), "p-admin"), req)
	if err == nil {
		_, err = drain[*agentv1.DispatchResponse](stream)
	}
	if code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "lease") {
		t.Fatalf("%v, want INVALID_ARGUMENT for a 24h lease", err)
	}
	if rs, _ := st.List(context.Background(), runs.Filter{}); len(rs) != 0 || box.spec.Egress != nil {
		t.Errorf("rows %+v, sandbox %+v: the run started", rs, box.spec)
	}
	for d, want := range map[time.Duration]time.Duration{
		24 * time.Hour: maxBeat, runs.DefaultLease: maxBeat, time.Minute: 20 * time.Second, 3 * time.Second: time.Second, 0: time.Second,
	} {
		if got := heartbeat(d); got != want {
			t.Errorf("heartbeat(%s) = %s, want %s", d, got, want)
		}
	}
}

// TestSandboxedRunLists: the file and host lists a sandbox hands back are cut at
// MaxListed, marked cut, and scrubbed of the credential like the agent's events.
func TestSandboxedRunLists(t *testing.T) {
	files := []string{"leak-" + testCred + ".txt"}
	for i := range MaxListed + 5 {
		files = append(files, "f"+strconv.Itoa(i))
	}
	refused := []string{testCred + ".example"}
	for i := range MaxListed + 5 {
		refused = append(refused, "h"+strconv.Itoa(i)+".example")
	}
	box := &fakeBox{diff: []byte("+x\n"), files: files, refused: refused, agent: func(_ context.Context, emit func(sandbox.Event)) (int, error) {
		for i := range maxCommands + 5 {
			emit(sandbox.Event{Type: sandbox.EventStdout, Data: []byte(`{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t` +
				strconv.Itoa(i) + `","name":"Bash","input":{"command":"echo ` + strconv.Itoa(i) + `"}}]}}` + "\n")})
		}
		return 0, nil
	}}
	srv := NewServer(NewRegistry(peerSettings(), Options{Version: "test"}))
	a, _ := srv.reg.Get(Claude)
	ca := a.(*claudeAgent)
	cred, _ := ca.credential()
	var patch *Patch
	for e := range sandboxed(context.Background(), sandboxRun{prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"}}) {
		if e.Kind == EventPatch {
			patch = e.Patch
		}
	}
	if patch == nil {
		t.Fatal("no patch")
	}
	if !patch.ListsCut || len(patch.Files) != MaxListed || len(patch.RefusedHosts) != MaxListed || len(patch.Commands) != maxCommands {
		t.Errorf("cut %v, %d files, %d refused hosts, %d commands", patch.ListsCut, len(patch.Files), len(patch.RefusedHosts), len(patch.Commands))
	}
	all := strings.Join(slices.Concat(patch.Files, patch.Hosts, patch.RefusedHosts), " ")
	if strings.Contains(all, testCred) {
		t.Error("a list holds the credential")
	}
	if !strings.Contains(all, "leak-[secret].txt") {
		t.Errorf("the leaking file name is not masked: %q", patch.Files[0])
	}
}

// TestCapDisk proves a fetch that writes past the cap is cancelled and reported, and one
// that stays under it is left alone.
func TestCapDisk(t *testing.T) {
	dir := t.TempDir()
	over, err := capDisk(context.Background(), dir, 1<<20, 10*time.Millisecond, func(ctx context.Context) error {
		chunk := make([]byte, 64<<10)
		for i := 0; ; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if i > 1000 {
				return errors.New("never cancelled")
			}
			if err := os.WriteFile(filepath.Join(dir, "pack-"+strconv.Itoa(i)), chunk, 0o600); err != nil {
				return err
			}
			time.Sleep(time.Millisecond)
		}
	})
	if !over || !errors.Is(err, context.Canceled) {
		t.Fatalf("past the cap: over %v, err %v; want over and cancelled", over, err)
	}
	small := t.TempDir()
	over, err = capDisk(context.Background(), small, 1<<20, 10*time.Millisecond, func(context.Context) error {
		return os.WriteFile(filepath.Join(small, "pack"), make([]byte, 4<<10), 0o600)
	})
	if over || err != nil {
		t.Fatalf("under the cap: over %v, err %v", over, err)
	}
}

// TestCapDiskStopsFetch proves the over-limit path cancels the fetch's context, the fetch sees
// it and stops, and the watcher does not keep running it afterwards.
func TestCapDiskStopsFetch(t *testing.T) {
	dir := t.TempDir()
	var sawCancel atomic.Bool
	var calls atomic.Int32
	over, err := capDisk(context.Background(), dir, 1<<10, 5*time.Millisecond, func(ctx context.Context) error {
		calls.Add(1)
		if err := os.WriteFile(filepath.Join(dir, "pack"), make([]byte, 8<<10), 0o600); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			sawCancel.Store(true)
			return ctx.Err()
		case <-time.After(5 * time.Second):
			return errors.New("never cancelled")
		}
	})
	if !over || !sawCancel.Load() || !errors.Is(err, context.Canceled) {
		t.Fatalf("over %v, fetch saw cancel %v, err %v; want over, seen and cancelled", over, sawCancel.Load(), err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("fetch ran %d times, want 1", n)
	}
}

// TestPeerErr proves a peer's error keeps its code and loses its control characters.
func TestPeerErr(t *testing.T) {
	err := peerErr("linux", "running", status.Error(codes.Internal, "boom\x1b[2J\x1b]0;t\x07\u202e"))
	if status.Code(err) != codes.Internal || strings.ContainsAny(err.Error(), "\x1b\x07\u202e") {
		t.Errorf("peerErr = %v (%s)", err, status.Code(err))
	}
	if err := peerErr("linux", "running", errors.New("dial\x1b[2J")); status.Code(err) != codes.Unavailable || strings.Contains(err.Error(), "\x1b") {
		t.Errorf("plain error: %v", err)
	}
}

// TestDispatchNeedsShare: a repository in agents.dispatch.repos is still refused unless a
// share of the caller's network gives it run access (finding of 2026-12-02: the share list
// was shown but nothing asked it). The refusal names the repository and the network, and
// a refused run makes no row and no sandbox.
func TestDispatchNeedsShare(t *testing.T) {
	share := func(repo, access string) []p2p.Network {
		return []p2p.Network{{ID: testNetwork, Share: []p2p.Share{{Repo: repo, Access: access}}}}
	}
	cases := []struct {
		name     string
		networks []p2p.Network
		nilShare bool
		want     codes.Code
	}{
		{name: "no share list", nilShare: true, want: codes.PermissionDenied},
		{name: "network shares nothing", networks: []p2p.Network{{ID: testNetwork}}, want: codes.PermissionDenied},
		{name: "read access only", networks: share("example.com/acme/*", "read"), want: codes.PermissionDenied},
		{name: "glob misses the repo", networks: share("example.com/other/*", "run"), want: codes.PermissionDenied},
		{name: "shared with another network", networks: []p2p.Network{{ID: "beta", Share: []p2p.Share{{Repo: "example.com/acme/*", Access: "run"}}}}, want: codes.PermissionDenied},
		{name: "run access", networks: share("example.com/acme/*", "run"), want: codes.OK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			box := &fakeBox{}
			srv, st := newPeer(t, peerSettings(), box)
			if c.nilShare {
				srv.dispatch().Shares = nil
			} else {
				srv.dispatch().Shares = p2p.NewShares(c.networks)
			}
			ctx := context.Background()
			stream, err := dial(t, srv).Dispatch(asPerson(ctx, "p-admin"), dispatchReq(nil))
			if err == nil {
				_, err = drain[*agentv1.DispatchResponse](stream)
			}
			if code(err) != c.want {
				t.Fatalf("%v, want %v", err, c.want)
			}
			rs, _ := st.List(ctx, runs.Filter{})
			if c.want == codes.OK {
				if len(rs) != 1 {
					t.Errorf("a shared run made %d rows", len(rs))
				}
				return
			}
			msg := status.Convert(err).Message()
			if !strings.Contains(msg, "example.com/acme/app") || !strings.Contains(msg, `network "`+testNetwork+`"`) {
				t.Errorf("the refusal %q does not name the repository and the network", msg)
			}
			if len(rs) != 0 {
				t.Errorf("a refused run made rows %+v", rs)
			}
			if box.spec.Egress != nil {
				t.Error("a refused run made a sandbox")
			}
		})
	}
}

// TestDispatchFollowsReload: the share list is one instance that a reload (SIGHUP, cli/p2p.go)
// changes with Shares.Set; the next dispatch follows the new rule, both ways.
func TestDispatchFollowsReload(t *testing.T) {
	srv, _ := newPeer(t, peerSettings(), &fakeBox{})
	shares := p2p.NewShares([]p2p.Network{{ID: testNetwork}})
	srv.dispatch().Shares = shares
	try := func() codes.Code {
		stream, err := dial(t, srv).Dispatch(asPerson(context.Background(), "p-admin"), dispatchReq(nil))
		if err == nil {
			_, err = drain[*agentv1.DispatchResponse](stream)
		}
		return code(err)
	}
	grant := []p2p.Network{{ID: testNetwork, Share: []p2p.Share{{Repo: "example.com/acme/*", Access: "run"}}}}
	if got := try(); got != codes.PermissionDenied {
		t.Fatalf("before the reload: %v, want PermissionDenied", got)
	}
	shares.Set(grant)
	if got := try(); got != codes.OK {
		t.Fatalf("after a reload that grants run: %v, want OK", got)
	}
	shares.Set([]p2p.Network{{ID: testNetwork}})
	if got := try(); got != codes.PermissionDenied {
		t.Fatalf("after a reload that revokes: %v, want PermissionDenied", got)
	}
}

// TestSandboxedRunLocalModel: with agents.claude.base_url on this machine the gate lists
// no model host (the model is reached through the route only), the patch names the host
// the route sent to, and the CLI's Claude price is dropped. With an https base_url on
// another host, that host is listed instead of api.anthropic.com.
func TestSandboxedRunLocalModel(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer model.Close()
	mu := model.Listener.Addr().String()
	host, _, _ := net.SplitHostPort(mu)
	for _, c := range []struct {
		name, base string
		wantListed string
		wantHost   string
	}{
		{"local", model.URL, "", host},
		{"other https host", "https://models.example/", "models.example", "models.example"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := peerSettings()
			s.Claude.BaseURL = c.base
			srv := NewServer(NewRegistry(s, Options{Version: "test"}))
			a, _ := srv.reg.Get(Claude)
			ca := a.(*claudeAgent)
			cred, _ := ca.credential()
			var box *fakeBox
			box = &fakeBox{agent: func(_ context.Context, emit func(sandbox.Event)) (int, error) {
				if c.name == "local" {
					box.mu.Lock()
					env := box.execs[len(box.execs)-1].Env
					route := box.spec.Egress.Route
					box.mu.Unlock()
					for _, kv := range env {
						_, v, _ := strings.Cut(kv, "=")
						req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/messages", nil)
						req.Header.Set("x-api-key", v)
						req.Header.Set("Authorization", "Bearer "+v)
						rec := httptest.NewRecorder()
						route.ServeHTTP(rec, req)
					}
				}
				emit(sandbox.Event{Type: sandbox.EventStdout, Data: []byte(`{"type":"result","subtype":"success","result":"pong","is_error":false,"num_turns":1,"total_cost_usd":0.5,"usage":{"input_tokens":1,"output_tokens":1}}` + "\n")})
				return 0, nil
			}}
			res, err := Collect(context.Background(), sandboxed(context.Background(), sandboxRun{
				prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"},
			}))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(box.spec.Egress.Hosts, ","); got != c.wantListed {
				t.Errorf("gate hosts %q, want %q", got, c.wantListed)
			}
			if res.Usage.CostUSD != 0 {
				t.Errorf("cost %v, want it dropped for a base_url that is not the Anthropic API", res.Usage.CostUSD)
			}
			for _, e := range res.Events {
				if e.Kind != EventPatch {
					continue
				}
				if c.name == "local" && !slices.Contains(e.Patch.Hosts, c.wantHost) {
					t.Errorf("hosts %v, want %s (the host the route sent to)", e.Patch.Hosts, c.wantHost)
				}
			}
		})
	}
}

// TestSandboxedRunTimeoutNamesSetting: a command the guest killed at the agent's timeout
// ends the run with an error that says so and names agents.claude.timeout, not an exit code.
func TestSandboxedRunTimeoutNamesSetting(t *testing.T) {
	s := peerSettings()
	s.Claude.Timeout = 20 * time.Millisecond
	a, err := NewRegistry(s, Options{Version: "test"}).Get(Claude)
	if err != nil {
		t.Fatal(err)
	}
	ca := a.(*claudeAgent)
	cred, err := ca.credential()
	if err != nil {
		t.Fatal(err)
	}
	box := &fakeBox{agent: func(ctx context.Context, _ func(sandbox.Event)) (int, error) {
		time.Sleep(40 * time.Millisecond)
		return wire.ExitKilled, nil
	}}
	_, err = Collect(context.Background(), sandboxed(context.Background(), sandboxRun{
		prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"},
	}))
	if err == nil || !strings.Contains(err.Error(), "timed out after 20ms") || !strings.Contains(err.Error(), "agents.claude.timeout") {
		t.Errorf("error %v, want a timeout naming agents.claude.timeout", err)
	}
}

// TestSandboxedRunPlainFailureAtTimeoutIsNotTimeout: a non-zero exit that is not the guest's
// kill code is a plain failure even when the host clock is at or past the limit.
func TestSandboxedRunPlainFailureAtTimeoutIsNotTimeout(t *testing.T) {
	s := peerSettings()
	s.Claude.Timeout = 20 * time.Millisecond
	a, err := NewRegistry(s, Options{Version: "test"}).Get(Claude)
	if err != nil {
		t.Fatal(err)
	}
	ca := a.(*claudeAgent)
	cred, err := ca.credential()
	if err != nil {
		t.Fatal(err)
	}
	box := &fakeBox{agent: func(ctx context.Context, _ func(sandbox.Event)) (int, error) {
		time.Sleep(40 * time.Millisecond)
		return 1, nil
	}}
	_, err = Collect(context.Background(), sandboxed(context.Background(), sandboxRun{
		prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"},
	}))
	if err == nil || strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "exited with 1") {
		t.Errorf("error %v, want a plain exit 1 failure, not a timeout", err)
	}
}

// The MCP route is off unless the run names the gateway's loopback URL: the gate then
// serves the model route alone. When it is on, /ahto/ reaches the gateway's /mcp pinned to
// the run's repository, whatever query the guest adds, and the model route's token fails
// there (RFC 0030, issue 1253).
func TestSandboxedMCPRoute(t *testing.T) {
	var seen string
	gw := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = r.URL.RequestURI() }))
	defer gw.Close()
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
	for _, on := range []bool{false, true} {
		box := &fakeBox{}
		run := sandboxRun{prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"}}
		if on {
			run.mcpBase = gw.URL
		}
		if _, err := Collect(context.Background(), sandboxed(context.Background(), run)); err != nil {
			t.Fatal(err)
		}
		if _, isModel := box.spec.Egress.Route.(*egress.Handler); isModel == on {
			t.Errorf("mcp on=%v: the gate's route is %T", on, box.spec.Egress.Route)
		}
	}
	run := sandboxRun{repo: testRepo, mcpBase: gw.URL + "/"}
	h, err := run.mcpRoute(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/ahto/mcp?repo=other", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+h.Token())
	rec := httptest.NewRecorder()
	egress.Mux(http.NotFoundHandler(), mcpPrefix, h).ServeHTTP(rec, req)
	if want := "/mcp?pin=1&repo=" + url.QueryEscape(testRepo) + "&tools=core"; rec.Code != 200 || seen != want {
		t.Errorf("status %d, the gateway saw %q, want %q", rec.Code, seen, want)
	}
}

// The run's ahto credential (RFC 0030, issue 1253, chunk 3): the route sends it as the
// ahto session, drops the guest's own copy and its Authorization, and forwards only /mcp.
// With no credential (identity off) the route adds no session.
func TestSandboxedMCPCredentialRoute(t *testing.T) {
	var got http.Header
	var path string
	gw := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got, path = r.Header.Clone(), r.URL.Path }))
	defer gw.Close()
	for _, sess := range []string{"", "run-session-1"} {
		h, err := sandboxRun{repo: testRepo, mcpBase: gw.URL, mcpSess: sess}.mcpRoute(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		mux := egress.Mux(http.NotFoundHandler(), mcpPrefix, h)
		do := func(p string) int {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, p, strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+h.Token())
			req.Header.Set(protocol.SessionHeader, "guest-made-up")
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			return rec.Code
		}
		got = nil
		if c := do("/ahto/mcp"); c != 200 || path != "/mcp" || got.Get(protocol.SessionHeader) != sess || got.Get("Authorization") != "" {
			t.Errorf("session %q: status %d path %q, the gateway saw session %q and Authorization %q", sess, c, path, got.Get(protocol.SessionHeader), got.Get("Authorization"))
		}
		got = nil
		for _, p := range []string{"/ahto/mcpx", "/ahto/mcp/", "/ahto/mcp/x"} {
			if c := do(p); c != http.StatusForbidden || got != nil {
				t.Errorf("%s: status %d, forwarded %v", p, c, got != nil)
			}
		}
		h.Close()
	}
}

// Each run makes its own credential, passes its repository, and revokes it when the run
// ends: on success and on a failed run. The guest never sees the session, and the events
// are scrubbed of it. A run with no credential function, or an identity-off one (""), still runs.
func TestSandboxedMCPCredentialLife(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, err := NewRegistry(peerSettings(), Options{Version: "test"}).Get(Claude)
	if err != nil {
		t.Fatal(err)
	}
	ca := a.(*claudeAgent)
	cred, err := ca.credential()
	if err != nil {
		t.Fatal(err)
	}
	var made, revoked []string
	var ttls []time.Duration
	mint := func(_ context.Context, repo string, ttl time.Duration) (string, func(context.Context), error) {
		ttls = append(ttls, ttl)
		s := fmt.Sprintf("secret-session-%d-for-%s", len(made), repo)
		made = append(made, s)
		return s, func(context.Context) { revoked = append(revoked, s) }, nil
	}
	for _, exit := range []int{0, 1} {
		box := &fakeBox{}
		if exit != 0 {
			box.agent = func(context.Context, func(sandbox.Event)) (int, error) { return exit, nil }
		}
		_, err := Collect(context.Background(), sandboxed(context.Background(), sandboxRun{
			prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"},
			mcpBase: gw.URL, mcpCred: mint,
		}))
		if (err != nil) != (exit != 0) {
			t.Fatalf("exit %d: error %v", exit, err)
		}
		if err != nil && strings.Contains(err.Error(), made[len(made)-1]) {
			t.Errorf("the error carries the credential: %v", err)
		}
		if strings.Contains(fmt.Sprintf("%+v %+v %q", box.spec, box.execs, box.in), made[len(made)-1]) {
			t.Error("the guest was given the credential")
		}
	}
	if len(made) != 2 || made[0] == made[1] || !slices.Equal(made, revoked) {
		t.Errorf("made %v, revoked %v: want two different credentials, each revoked", made, revoked)
	}
	// The credential's grant lasts the run's time limit plus the unpack, the diff and the margin.
	if want := ca.cfg.Timeout + 2*setupTimeout + runCredentialMargin; ttls[0] != want || ttls[0] != RunCredentialTTL(ca.cfg.Timeout) || ttls[0] <= ca.cfg.Timeout {
		t.Errorf("the credential's ttl is %v, want %v", ttls[0], want)
	}
	if got := RunCredentialTTL(0); got != 25*time.Minute {
		t.Errorf("no timeout set: ttl %v, want 25m (10m default + 2x5m setup + 5m margin)", got)
	}
	if !strings.HasSuffix(made[0], testRepo) {
		t.Errorf("credential made for %q, want the run's repository %q", made[0], testRepo)
	}
	// A credential that cannot be made fails the run before any sandbox starts.
	box := &fakeBox{}
	_, err = Collect(context.Background(), sandboxed(context.Background(), sandboxRun{
		prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"},
		mcpBase: gw.URL, mcpCred: func(context.Context, string, time.Duration) (string, func(context.Context), error) {
			return "", nil, errors.New("no")
		},
	}))
	if err == nil || !strings.Contains(err.Error(), "the run's ahto credential") {
		t.Errorf("error %v", err)
	}
	// Off: no mcpBase, the credential function is never called.
	n := len(made)
	if _, err := Collect(context.Background(), sandboxed(context.Background(), sandboxRun{
		prov: &fakeBox{}, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"}, mcpCred: mint,
	})); err != nil || len(made) != n {
		t.Errorf("mcp off: error %v, credentials made %d", err, len(made)-n)
	}
}

// The guest knows the route token, the MCP token and (through no route of ours, but a
// bug could) more: a diff that holds any run secret is masked before its hash is made and
// before it is stored, so the hash is of what is stored.
func TestSandboxedDiffMasksRunSecrets(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, err := NewRegistry(peerSettings(), Options{Version: "test"}).Get(Claude)
	if err != nil {
		t.Fatal(err)
	}
	ca := a.(*claudeAgent)
	cred, err := ca.credential()
	if err != nil {
		t.Fatal(err)
	}
	const sess = "secret-session-0123456789-abcdef"
	box := &fakeBox{}
	var route, mcp string
	box.agent = func(_ context.Context, emit func(sandbox.Event)) (int, error) {
		emit(sandbox.Event{Type: sandbox.EventStdout, Data: []byte(`{"type":"result","subtype":"success","result":"ok","is_error":false,"num_turns":1}` + "\n")})
		req := box.execs[len(box.execs)-1]
		_, route, _ = strings.Cut(req.Env[len(req.Env)-1], "=")
		for _, a := range req.Argv {
			if _, rest, ok := strings.Cut(a, "Bearer "); ok {
				mcp, _, _ = strings.Cut(rest, `"`)
			}
		}
		box.diff = []byte("+++ b/k.txt\n+route=" + route + "\n+mcp=" + mcp + "\n+session=" + sess + "\n+model=" + testCred + "\n+keep=this line\n")
		return 0, nil
	}
	res, err := Collect(context.Background(), sandboxed(context.Background(), sandboxRun{
		prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"},
		mcpBase: gw.URL, mcpCred: func(context.Context, string, time.Duration) (string, func(context.Context), error) {
			return sess, func(context.Context) {}, nil
		},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(route) < redact.MinSecret || len(mcp) < redact.MinSecret || route == mcp {
		t.Fatalf("the test did not find the tokens: route %q, mcp %q", route, mcp)
	}
	var patch *Patch
	for _, e := range res.Events {
		if e.Kind == EventPatch {
			patch = e.Patch
		}
	}
	if patch == nil {
		t.Fatal("no patch event")
	}
	for name, v := range map[string]string{"route token": route, "mcp token": mcp, "session": sess, "model key": testCred} {
		if strings.Contains(string(patch.Diff), v) {
			t.Errorf("the stored diff holds the %s", name)
		}
	}
	sum := sha256.Sum256(patch.Diff)
	if !strings.Contains(string(patch.Diff), "+keep=this line\n") || hex.EncodeToString(sum[:]) != patch.DiffSHA256 {
		t.Errorf("diff %q, sha %s (want the other lines kept and the hash of the stored diff)", patch.Diff, patch.DiffSHA256)
	}
}

// A session shorter than redact.MinSecret cannot be masked without mangling text, so the
// run fails closed before any sandbox starts, and the credential is still revoked.
func TestSandboxedShortSessionFailsClosed(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	a, err := NewRegistry(peerSettings(), Options{Version: "test"}).Get(Claude)
	if err != nil {
		t.Fatal(err)
	}
	ca := a.(*claudeAgent)
	cred, err := ca.credential()
	if err != nil {
		t.Fatal(err)
	}
	revoked := 0
	box := &fakeBox{}
	_, err = Collect(context.Background(), sandboxed(context.Background(), sandboxRun{
		prov: box, fetch: fakeFetch, agent: ca, cred: cred, repo: testRepo, commit: testCommit, task: Task{Prompt: "x"},
		mcpBase: gw.URL, mcpCred: func(context.Context, string, time.Duration) (string, func(context.Context), error) {
			return "short", func(context.Context) { revoked++ }, nil
		},
	}))
	if err == nil || !strings.Contains(err.Error(), "could not be masked") {
		t.Errorf("error %v, want the short credential refused", err)
	}
	if revoked != 1 || box.spec.Egress != nil || len(box.execs) != 0 {
		t.Errorf("revoked %d times, sandbox created %v, %d execs", revoked, box.spec.Egress != nil, len(box.execs))
	}
}

// ahto's MCP in the sandbox needs both sides (RFC 0030, issue 1253, chunk 4): the run's mcp
// flag asks and the peer's agents.claude.sandbox_mcp allows. Neither or the peer alone: no
// MCP, no error. The run alone: refused FAILED_PRECONDITION naming the peer setting. Off, the run is exactly as before: the
// gate has the model route alone, no credential is made and the guest has no MCP config.
// On, the gate has the /ahto/ route, the credential is made for the run's repository (none
// with identity off: the pin alone), and the guest's config names /ahto/mcp with the route's
// token and never the session.
func TestDispatchMCPOptIn(t *testing.T) {
	gw := httptest.NewServer(http.NotFoundHandler())
	defer gw.Close()
	for _, c := range []struct {
		name     string
		setting  bool
		flag     bool
		identity bool
		noBase   bool
		on       bool
		refused  bool
		peerOff  bool
	}{
		{name: "off by default"},
		{name: "off with identity", identity: true},
		{name: "peer only", setting: true, identity: true},
		{name: "run only", flag: true, identity: true, refused: true, peerOff: true},
		{name: "both, identity on", flag: true, setting: true, identity: true, on: true},
		{name: "both, identity off", flag: true, setting: true, on: true},
		{name: "both, no gateway address", flag: true, setting: true, noBase: true, refused: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := peerSettings()
			s.Claude.SandboxMCP = c.setting
			box := &fakeBox{}
			srv, _ := newPeer(t, s, box)
			var made, revoked []string
			srv.dispatch().MCPBase = gw.URL
			if c.noBase {
				srv.dispatch().MCPBase = ""
			}
			srv.dispatch().MCPCredential = func(_ context.Context, repo string, _ time.Duration) (string, func(context.Context), error) {
				made = append(made, repo)
				if !c.identity {
					return "", func(context.Context) {}, nil
				}
				return "run-session-secret", func(context.Context) { revoked = append(revoked, repo) }, nil
			}
			stream, err := dial(t, srv).Dispatch(asPerson(context.Background(), "p-admin"), dispatchReq(func(r *agentv1.RunRequest) { r.Mcp = c.flag }))
			if err == nil {
				_, err = drain[*agentv1.DispatchResponse](stream)
			}
			if c.refused {
				if code(err) != codes.FailedPrecondition || box.spec.Egress != nil || len(made) != 0 {
					t.Fatalf("error %v, sandbox made %v", err, box.spec.Egress != nil)
				}
				if c.peerOff && !strings.Contains(err.Error(), "agents.claude.sandbox_mcp is off") {
					t.Errorf("error %v does not name the peer setting", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			_, modelOnly := box.spec.Egress.Route.(*egress.Handler)
			argv := fmt.Sprint(box.execs)
			if !c.on {
				if !modelOnly || len(made) != 0 || strings.Contains(argv, "--mcp-config") || strings.Contains(argv, "/ahto/") {
					t.Errorf("off: model-only route %v, credentials %v, guest argv %s", modelOnly, made, argv)
				}
				return
			}
			if modelOnly {
				t.Error("on: the gate has no /ahto/ route")
			}
			if !slices.Equal(made, []string{testRepo}) || (c.identity && !slices.Equal(revoked, made)) {
				t.Errorf("credentials made %v, revoked %v, want the run's repository once, revoked", made, revoked)
			}
			if !strings.Contains(argv, "--strict-mcp-config") || !strings.Contains(argv, "--mcp-config") ||
				!strings.Contains(argv, "http://"+wire.ProxyAddr+"/ahto/mcp") || !strings.Contains(argv, "Bearer ") {
				t.Errorf("the guest's config does not name the route: %s", argv)
			}
			if strings.Contains(fmt.Sprintf("%+v %+v %q", box.spec, box.execs, box.in), "run-session-secret") {
				t.Error("the guest was given the ahto session")
			}
		})
	}
	// The flag is for a run on a peer: a local run refuses it.
	srv := NewServer(NewRegistry(peerSettings(), Options{Version: "test"}))
	if _, _, err := srv.start(context.Background(), &agentv1.RunRequest{Name: Claude, Prompt: "x", Mcp: true}, JobRun, nil); code(err) != codes.InvalidArgument {
		t.Errorf("a local run with mcp: %v, want INVALID_ARGUMENT", err)
	}
}

// agents.<name>.sandbox_mcp is claude's only, and off by default.
func TestSandboxMCPSetting(t *testing.T) {
	var s Settings
	s.SetDefaults()
	if s.Claude.SandboxMCP {
		t.Error("sandbox_mcp is on by default")
	}
	s.Claude.SandboxMCP = true
	if err := s.Validate(); err != nil && strings.Contains(err.Error(), "sandbox_mcp") {
		t.Errorf("claude: %v", err)
	}
	s.Codex.SandboxMCP = true
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "codex.sandbox_mcp") {
		t.Errorf("codex: %v, want sandbox_mcp refused", err)
	}
}

// TestDispatchRefusesNeverShare: a repository on never_share is refused to a dispatching peer
// even when agents.dispatch.repos and a wide run share both name it (RFC 0062), with no row and
// no sandbox.
func TestDispatchRefusesNeverShare(t *testing.T) {
	box := &fakeBox{}
	srv, st := newPeer(t, peerSettings(), box)
	srv.dispatch().Shares = p2p.NewShares([]p2p.Network{{ID: testNetwork, Share: []p2p.Share{{Repo: "*/*/*", Access: "run"}}}})
	ctx := context.Background()
	run := func() error {
		stream, err := dial(t, srv).Dispatch(asPerson(ctx, "p-admin"), dispatchReq(nil))
		if err == nil {
			_, err = drain[*agentv1.DispatchResponse](stream)
		}
		return err
	}
	if err := run(); err != nil {
		t.Fatalf("setup: the wide share refused: %v", err)
	}
	if err := srv.dispatch().Shares.SetNever([]string{"example.com/acme/*"}); err != nil {
		t.Fatalf("SetNever: %v", err)
	}
	err := run()
	if code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "never_share") {
		t.Fatalf("%v, want a never_share refusal", err)
	}
	if rs, _ := st.List(ctx, runs.Filter{}); len(rs) != 1 {
		t.Errorf("rows %d, want only the setup run", len(rs))
	}
}
