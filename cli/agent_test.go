package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/prototext"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

// fakeAgents is an agent service that answers Run with a fixed run and keeps the
// requests it got.
type fakeAgents struct {
	agentv1.UnimplementedAgentServiceServer
	mu   sync.Mutex
	reqs []*agentv1.RunRequest
	base string
	diff string
	sum  string // the diff's sha256 the patch claims; "" for the true one
	text string // what the agent says before it is done
}

func (f *fakeAgents) Run(req *agentv1.RunRequest, stream grpc.ServerStreamingServer[agentv1.RunResponse]) error {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	sum := f.sum
	if sum == "" {
		h := sha256.Sum256([]byte(f.diff))
		sum = hex.EncodeToString(h[:])
	}
	for _, e := range []*agentv1.Event{
		{Kind: "tool_call", Tool: &agentv1.ToolCall{Id: "1", Name: "Edit", InputJson: `{"file_path":"a.txt"}`}},
		{Kind: "text", Text: f.text},
		{Kind: "patch", Patch: &agentv1.Patch{
			Files: []string{"a.txt"}, Commands: []string{"go test ./..."}, Hosts: []string{"api.anthropic.com"},
			BaseCommit: f.base, DiffSha256: sum, Diff: []byte(f.diff),
		}},
		{Kind: "done", Text: "Changed one to two." + f.text},
	} {
		if err := stream.Send(&agentv1.RunResponse{Event: e, RunId: "01RUN"}); err != nil {
			return err
		}
	}
	return nil
}

// serveAgents serves f on a loopback port and answers its address.
func serveAgents(t *testing.T, f *fakeAgents) string {
	t.Helper()
	lis, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := grpc.NewServer()
	agentv1.RegisterAgentServiceServer(s, f)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	return lis.Addr().String()
}

// `ahto agent run --on` sends a folder as its origin URL and HEAD, never its path,
// prints the run ending with the patch summary, writes the diff with --patch and stages
// it with --apply. Without --on the folder goes as dir; the flags that only a run on a
// peer takes are refused before anything is sent.
func TestAgentRun(t *testing.T) {
	repo := gittest.Init(t)
	gittest.Git(t, repo, "remote", "add", "origin", "https://example.com/acme/app.git")
	head := gittest.Commit(t, repo, "a.txt", "one\n", "first")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	diff := gittest.Git(t, repo, "diff") + "\n"
	gittest.Git(t, repo, "checkout", "--", "a.txt")

	f := &fakeAgents{base: head, diff: diff}
	addr := serveAgents(t, f)
	patchFile := filepath.Join(t.TempDir(), "run.patch")

	out, err := runCLI(t, "", "agent", "run", "claude", "--on", "linux", "--provider", "firecracker",
		"--egress-host", "proxy.golang.org", "--gateway", addr, "--patch", patchFile, "--apply", repo, "change one to two")
	if err != nil {
		t.Fatal(err)
	}
	req := f.reqs[0]
	if req.GetDir() != "" || req.GetRepoUrl() != "https://example.com/acme/app.git" || req.GetCommit() != head ||
		req.GetOn() != "linux" || req.GetProvider() != "firecracker" || strings.Join(req.GetEgressHosts(), ",") != "proxy.golang.org" {
		t.Errorf("request: %v", req)
	}
	if text := prototext.Format(req); strings.Contains(text, repo) {
		t.Errorf("a path of this machine went to the peer: %s", text)
	}
	h := sha256.Sum256([]byte(diff))
	for _, want := range []string{"Changed one to two.", "patch\n", "files: a.txt", "hosts: api.anthropic.com", "diff sha256: " + hex.EncodeToString(h[:])} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if b, err := os.ReadFile(patchFile); err != nil || string(b) != diff {
		t.Errorf("--patch wrote %q, %v", b, err)
	}
	if got := gittest.Git(t, repo, "diff", "--cached", "--name-only"); got != "a.txt" {
		t.Errorf("--apply staged %q", got)
	}

	// Here: the folder goes as dir, and nothing names a peer.
	other := t.TempDir()
	if _, err := runCLI(t, "", "agent", "run", "--gateway", addr, "claude", other, "look"); err != nil {
		t.Fatal(err)
	}
	if req := f.reqs[1]; req.GetDir() != other || req.GetOn() != "" || req.GetRepoUrl() != "" {
		t.Errorf("local request: %v", req)
	}

	for name, args := range map[string][]string{
		"URL without commit":   {"--on", "linux", "https://example.com/acme/app.git", "x"},
		"provider without on":  {"--provider", "firecracker", repo, "x"},
		"commit without on":    {"--commit", head, repo, "x"},
		"egress without on":    {"--egress-host", "proxy.golang.org", repo, "x"},
		"edit-path without on": {"--edit-path", "a.txt", repo, "x"},
		"patch without on":     {"--patch", patchFile, repo, "x"},
		"apply on a URL":       {"--on", "linux", "--commit", head, "--apply", "https://example.com/acme/app.git", "x"},
		"URL without on":       {"https://example.com/acme/app.git", "x"},
		"no task":              {repo},
		"folder with no HEAD^": {"--on", "linux", "--commit", strings.Repeat("0", 40), repo, "x"},
	} {
		args := append([]string{"agent", "run", "--gateway", addr, "claude"}, args...)
		if _, err := runCLI(t, "", args...); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if len(f.reqs) != 2 {
		t.Errorf("a refused command reached the gateway: %d requests", len(f.reqs))
	}
}

// --edit-path goes to the peer, and --apply stages a diff only if every path it changes
// is declared; a refused diff stages nothing.
func TestAgentRunEditPath(t *testing.T) {
	repo := gittest.Init(t)
	gittest.Git(t, repo, "remote", "add", "origin", "https://example.com/acme/app.git")
	head := gittest.Commit(t, repo, "a.txt", "one\n", "first")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	diff := gittest.Git(t, repo, "diff") + "\n"
	gittest.Git(t, repo, "checkout", "--", "a.txt")
	f := &fakeAgents{base: head, diff: diff}
	addr := serveAgents(t, f)
	run := func(paths ...string) error {
		args := []string{"agent", "run", "claude", "--on", "linux", "--gateway", addr, "--apply"}
		for _, p := range paths {
			args = append(args, "--edit-path", p)
		}
		_, err := runCLI(t, "", append(args, repo, "change it")...)
		return err
	}
	if err := run("b.txt"); err == nil || !strings.Contains(err.Error(), "outside the declared edit paths") || !strings.Contains(err.Error(), "a.txt") {
		t.Fatalf("a diff outside the edit paths: %v", err)
	}
	if got := gittest.Git(t, repo, "diff", "--cached", "--name-only"); got != "" {
		t.Errorf("a refused diff staged %q", got)
	}
	if err := run("../x"); err == nil {
		t.Error("an escaping --edit-path was taken")
	}
	if len(f.reqs) != 1 {
		t.Errorf("an escaping --edit-path reached the gateway: %d requests", len(f.reqs))
	}
	if err := run("b.txt", "a.txt/"); err != nil {
		t.Fatalf("a diff inside the edit paths: %v", err)
	}
	if got := f.reqs[len(f.reqs)-1].GetEditPaths(); strings.Join(got, ",") != "b.txt,a.txt/" {
		t.Errorf("edit paths sent: %v", got)
	}
	if got := gittest.Git(t, repo, "diff", "--cached", "--name-only"); got != "a.txt" {
		t.Errorf("--apply staged %q", got)
	}
}

// --patch and --apply keep nothing when the diff does not match its sha256 or starts
// from another commit than the one the run asked for, and the agent's text reaches the
// terminal with no escape sequences or bidi overrides.
func TestAgentRunPatchChecks(t *testing.T) {
	repo := gittest.Init(t)
	gittest.Git(t, repo, "remote", "add", "origin", "https://example.com/acme/app.git")
	head := gittest.Commit(t, repo, "a.txt", "one\n", "first")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	diff := gittest.Git(t, repo, "diff") + "\n"
	gittest.Git(t, repo, "checkout", "--", "a.txt")
	other := gittest.Commit(t, repo, "b.txt", "b\n", "second")
	gittest.Git(t, repo, "reset", "--hard", head)

	for name, f := range map[string]*fakeAgents{
		"sum does not match": {base: head, diff: diff, sum: strings.Repeat("0", 64)},
		"another base":       {base: other, diff: diff},
		"base not an id":     {base: "main", diff: diff},
	} {
		patchFile := filepath.Join(t.TempDir(), "run.patch")
		addr := serveAgents(t, f)
		_, err := runCLI(t, "", "agent", "run", "claude", "--on", "linux", "--gateway", addr,
			"--patch", patchFile, "--apply", repo, "change one to two")
		if err == nil || !strings.Contains(err.Error(), "the patch is not kept") {
			t.Errorf("%s: err %v, want the patch refused", name, err)
		}
		if _, err := os.Stat(patchFile); !os.IsNotExist(err) {
			t.Errorf("%s: --patch wrote the file (%v)", name, err)
		}
		if got := gittest.Git(t, repo, "diff", "--cached", "--name-only"); got != "" {
			t.Errorf("%s: --apply staged %q", name, got)
		}
	}

	f := &fakeAgents{base: head, diff: diff, text: " \x1b]0;owned\x07\x1b[2J\u202eexe.txt"}
	out, err := runCLI(t, "", "agent", "run", "claude", "--on", "linux", "--gateway", serveAgents(t, f), repo, "x")
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(out, "\x1b\x07\u202e") {
		t.Errorf("control characters reached the terminal: %q", out)
	}
	if !strings.Contains(out, "[2Jexe.txt") {
		t.Errorf("the text itself is gone: %q", out)
	}
}

// stubConn answers every call with err.
type stubConn struct{ err error }

func (c stubConn) Invoke(context.Context, string, any, any, ...grpc.CallOption) error { return c.err }
func (stubConn) NewStream(context.Context, *grpc.StreamDesc, string, ...grpc.CallOption) (grpc.ClientStream, error) {
	return nil, errors.New("no streams")
}

// signInLocal reads FAILED_PRECONDITION as identity off (no session, no error) but shows a
// member's "no genesis yet" answer, which names `ahto p2p ca init`.
func TestSignInLocalNoGenesis(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	if _, _, err := p2p.LoadKey(filepath.Join(dir, "acme.key"), true); err != nil {
		t.Fatal(err)
	}
	cfg := Settings{P2P: p2p.Settings{Dir: dir, Networks: []p2p.Network{{ID: "acme"}}}}
	if _, err := signInLocal(t.Context(), cfg, stubConn{identity.ErrNoGenesis}, "127.0.0.1:1"); err == nil || !strings.Contains(err.Error(), "ahto p2p ca init") {
		t.Errorf("no genesis was read as identity off: %v", err)
	}
	if _, err := signInLocal(t.Context(), cfg, stubConn{status.Error(codes.FailedPrecondition, "identity is off on this node")}, "127.0.0.1:1"); err != nil {
		t.Errorf("identity off is an error: %v", err)
	}
}
