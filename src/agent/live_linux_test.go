//go:build linux

package agent

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/runs"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/firecracker"
	"github.com/inorbithr/ahto/src/sandbox/firecracker/fctest"
)

// A small public repository and one of its commits, which the live test fetches by URL.
const (
	liveRepo   = "https://github.com/octocat/Hello-World.git"
	liveCommit = "7fd1a60b01f91b314f59955a4e4d4e80d8edf11d"
)

// stubClaude stands in for the claude CLI in the microVM: it changes README, tries a
// host the egress does not allow, prints its key and its whole environment base64 encoded
// in tool results (neither may hold the credential, which stays on the host) and answers
// in claude's stream-json.
const stubClaude = `#!/bin/sh
cat > /dev/null
echo two > README
git ls-remote https://example.org/none.git > /dev/null 2>&1
printf '%s\n' '{"type":"system","subtype":"init","model":"stub"}'
printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"echo two > README"}}]}}'
printf '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"key %s"}]}}\n' "$ANTHROPIC_API_KEY"
printf '{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"env %s"}]}}\n' "$(env | base64 | tr -d '\n')"
printf '%s\n' '{"type":"result","subtype":"success","result":"Changed README.","is_error":false,"num_turns":1,"usage":{"input_tokens":1,"output_tokens":1}}'
`

// stubProvider is a provider whose sandboxes run stubClaude in place of claude.
type stubProvider struct{ sandbox.Provider }

func (p stubProvider) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	sb, err := p.Provider.Create(ctx, spec)
	if err != nil {
		return nil, err
	}
	return stubBox{sb}, nil
}

type stubBox struct{ sandbox.Sandbox }

// routeProvider records the model API route of every sandbox it creates, so a test can
// tell that the agent reached the model API through the host's route.
type routeProvider struct {
	sandbox.Provider
	routes *[]*egress.Handler
}

func (p routeProvider) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	if h, ok := spec.Egress.Route.(*egress.Handler); ok {
		*p.routes = append(*p.routes, h)
	}
	return p.Provider.Create(ctx, spec)
}

func (b stubBox) Exec(ctx context.Context, req sandbox.ExecRequest, emit func(sandbox.Event)) (int, error) {
	if len(req.Argv) > 3 && req.Argv[3] == "claude" {
		if err := b.CopyIn(ctx, "/tmp/claude-stub", []byte(stubClaude), 0o755); err != nil {
			return -1, err
		}
		req.Argv = slices.Clone(req.Argv)
		req.Argv[3] = "/tmp/claude-stub"
	}
	return b.Sandbox.Exec(ctx, req, emit)
}

// TestDispatchLive sends runs from one peer to another that runs them in real Firecracker
// microVMs: the peer fetches a public repository by URL, boots a sandbox whose egress is
// the model API, runs the agent and streams the events and the patch back. Once with
// stubClaude, which checks the patch, the egress refusal and the masking end to end; once
// with the claude CLI of the image (ANTHROPIC_API_KEY from the environment, else a made-up
// key that the model API refuses). It runs with AHTO_FIRECRACKER_LIVE=1 (fctest.Stage) and
// needs the network.
func TestDispatchLive(t *testing.T) {
	img := fctest.Stage(t)
	const parent = "ahto-dispatch-live"
	p, err := firecracker.New(firecracker.Config{
		Jailer: img.Jailer, Firecracker: img.Firecracker, Kernel: img.Kernel, Rootfs: img.Rootfs,
		BaseDir: filepath.Join(img.Dir, "jails"), ParentCgroup: parent,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
		_ = os.Remove(filepath.Join("/sys/fs/cgroup", parent))
	})
	key, realKey := os.Getenv("ANTHROPIC_API_KEY"), true
	if key == "" {
		key, realKey = "sk-ant-api03-ahto-live-"+strconv.FormatInt(time.Now().UnixNano(), 36), false
	}

	var localModel string // set by the local subtest: a model served on this machine
	run := func(t *testing.T, prov sandbox.Provider, prompt string) ([]*agentv1.RunResponse, *agentv1.Patch, runs.Run, liveTables) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		s := peerSettings()
		s.Claude.APIKey = key
		if localModel != "" {
			s.Claude.BaseURL, s.Claude.Model, s.Claude.Models = "http://127.0.0.1:11434", localModel, []string{localModel}
		}
		s.Dispatch.Repos = []string{"github.com/octocat/*"}
		peer := NewServer(NewRegistry(s, Options{Version: "test"}))
		peerSt := openRuns(t)
		peer.SetRuns(Runs{Store: peerSt, Peer: "peer-b"})
		shares := p2p.NewShares([]p2p.Network{{ID: testNetwork, Share: []p2p.Share{{Repo: "github.com/octocat/*", Access: "run"}}}})
		peer.SetDispatch(DispatchOptions{Providers: map[string]sandbox.Provider{DefaultProvider: prov}, Network: testNetwork, Shares: shares})
		caller, callerSt := newCaller(t, peer, 0)
		c := dial(t, caller)

		start := time.Now()
		stream, err := c.Run(ctx, &agentv1.RunRequest{
			Name: Claude, Prompt: prompt, On: "linux", Provider: DefaultProvider, RepoUrl: liveRepo, Commit: liveCommit, MaxTurns: 2,
		})
		if err != nil {
			t.Fatal(err)
		}
		var msgs []*agentv1.RunResponse
		var first time.Duration
		var patch *agentv1.Patch
		for {
			m, err := stream.Recv()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					t.Errorf("the run stream ended with %v", err)
				}
				break
			}
			if first == 0 {
				first = time.Since(start)
			}
			msgs = append(msgs, m)
			if pp := m.GetEvent().GetPatch(); pp != nil {
				patch = pp
			}
			for _, enc := range encodings(key) {
				if strings.Contains(m.String(), enc) {
					t.Errorf("the caller saw the credential: %v", m)
				}
			}
		}
		var kinds []string
		for _, m := range msgs {
			kinds = append(kinds, m.GetEvent().GetKind())
		}
		t.Logf("first event after %v, run done after %v, events %s", first, time.Since(start), strings.Join(kinds, ","))
		if len(msgs) == 0 {
			t.Fatal("no events")
		}
		r, err := callerSt.Get(ctx, msgs[0].GetRunId())
		if err != nil {
			t.Fatal(err)
		}
		return msgs, patch, r, liveTables{c: c, peer: peerSt}
	}

	t.Run("stub", func(t *testing.T) {
		msgs, patch, r, tabs := run(t, stubProvider{p}, "change README")
		if r.State != runs.Finished || r.Peer != "linux" || r.BaseCommit != liveCommit {
			t.Errorf("caller row %+v", r)
		}
		if patch == nil {
			t.Fatal("no patch")
		}
		t.Logf("patch: files %v, hosts %v, refused %v, %d bytes", patch.GetFiles(), patch.GetHosts(), patch.GetRefusedHosts(), len(patch.GetDiff()))
		if !slices.Equal(patch.GetFiles(), []string{"README"}) || !strings.Contains(string(patch.GetDiff()), "+two") ||
			patch.GetBaseCommit() != liveCommit {
			t.Errorf("patch %v", patch)
		}
		if !slices.Contains(patch.GetRefusedHosts(), "example.org") || slices.Contains(patch.GetHosts(), "example.org") {
			t.Errorf("example.org was not refused: hosts %v, refused %v", patch.GetHosts(), patch.GetRefusedHosts())
		}
		if last := msgs[len(msgs)-1].GetEvent(); last.GetKind() != EventDone || last.GetText() != "Changed README." {
			t.Errorf("last event %v", last)
		}
		var env []byte
		for _, m := range msgs {
			if out, ok := strings.CutPrefix(m.GetEvent().GetTool().GetOutput(), "env "); ok {
				if env, err = base64.StdEncoding.DecodeString(out); err != nil {
					t.Fatalf("env dump: %v", err)
				}
			}
		}
		if !strings.Contains(string(env), "ANTHROPIC_BASE_URL=http://127.0.0.1:3128\n") || strings.Contains(string(env), key) {
			t.Errorf("the sandbox env (%d bytes) lacks the route or holds the credential", len(env))
		}
		t.Logf("sandbox env: %d bytes, no credential", len(env))
		tabs.check(t, r.ID)
	})

	t.Run("claude", func(t *testing.T) {
		var routes []*egress.Handler
		msgs, patch, r, _ := run(t, routeProvider{p, &routes}, "Reply with the single word ok. Do not use any tool.")
		last := msgs[len(msgs)-1].GetEvent()
		t.Logf("real key %v, state %s (%s), last %s: %.200s", realKey, r.State, r.Error, last.GetKind(), last.GetText())
		if len(routes) != 1 || routes[0].Sent() == 0 {
			t.Fatalf("claude did not reach the model API through the route: %d routes", len(routes))
		}
		t.Logf("route forwarded %d requests", routes[0].Sent())
		if strings.Contains(last.GetText(), "egress:") {
			t.Errorf("the route refused claude: %s", last.GetText())
		}
		if patch == nil {
			t.Fatal("no patch")
		}
		if !slices.Contains(patch.GetHosts(), ModelAPIHost) {
			t.Errorf("claude did not reach %s: hosts %v, refused %v", ModelAPIHost, patch.GetHosts(), patch.GetRefusedHosts())
		}
		if realKey && r.State != runs.Finished {
			t.Errorf("with a real key the run is %s", r.State)
		}
		if !realKey && r.State != runs.Failed {
			t.Errorf("with a made-up key the run is %s", r.State)
		}
	})

	if m := os.Getenv(liveLocalEnv); m != "" {
		t.Run("local model", func(t *testing.T) {
			localModel = m
			var routes []*egress.Handler
			msgs, patch, r, _ := run(t, routeProvider{p, &routes}, "Reply with the single word pong. Do not use any tool.")
			last := msgs[len(msgs)-1].GetEvent()
			t.Logf("state %s (%s), last %s: %.200s", r.State, r.Error, last.GetKind(), last.GetText())
			if len(routes) != 1 || routes[0].Sent() == 0 || r.State != runs.Finished || patch == nil {
				t.Fatalf("the run did not finish through the route: %d routes, state %s", len(routes), r.State)
			}
			t.Logf("patch: hosts %v, refused %v", patch.GetHosts(), patch.GetRefusedHosts())
			if !slices.Equal(patch.GetHosts(), []string{"127.0.0.1"}) || len(patch.GetRefusedHosts()) != 0 {
				t.Errorf("hosts %v, refused %v: want only 127.0.0.1 reached", patch.GetHosts(), patch.GetRefusedHosts())
			}
		})
	}
}

// liveLocal runs the claude CLI in a microVM against a model on this machine, such as
// Ollama on 127.0.0.1:11434 (AHTO_LIVE_LOCAL_MODEL names the model). It is inside
// TestDispatchLive as a subtest.
const liveLocalEnv = "AHTO_LIVE_LOCAL_MODEL"

// liveTables are the two run tables a dispatched run leaves: the caller's, which ahto
// agent runs reads through the caller's ListRuns, and the peer's own.
type liveTables struct {
	c    agentv1.AgentServiceClient
	peer *runs.Store
}

// check reads the run the way ahto agent runs --peer linux and the Debugger do: the
// caller lists the peer's runs and the run is there, finished, with the tool call and the
// usage of the sandboxed agent, and its events in order; the peer's table holds the same
// run with the dispatched event.
func (l liveTables) check(t *testing.T, id string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	list, err := l.c.ListRuns(ctx, &agentv1.ListRunsRequest{Peer: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	var row *agentv1.Run
	for _, r := range list.GetRuns() {
		if r.GetId() == id {
			row = r
		}
	}
	if row == nil {
		t.Fatalf("ListRuns --peer linux has %d runs, none is %s", len(list.GetRuns()), id)
	}
	if row.GetState() != string(runs.Finished) || row.GetPeer() != "linux" || row.GetToolCalls() != 1 ||
		row.GetFailedToolCalls() != 0 || row.GetInputTokens() != 1 || row.GetOutputTokens() != 1 {
		t.Errorf("the listed row: %v", row)
	}
	other, err := l.c.ListRuns(ctx, &agentv1.ListRunsRequest{Peer: "elsewhere"})
	if err != nil || len(other.GetRuns()) != 0 {
		t.Errorf("ListRuns --peer elsewhere: %v, %v", other.GetRuns(), err)
	}
	evs, err := l.c.ListRunEvents(ctx, &agentv1.ListRunEventsRequest{Id: id})
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range evs.GetEvents() {
		kinds = append(kinds, e.GetKind())
	}
	t.Logf("caller row: %s on %s, %d tool calls, %d in, %d out; events %s", row.GetState(), row.GetPeer(),
		row.GetToolCalls(), row.GetInputTokens(), row.GetOutputTokens(), strings.Join(kinds, ","))
	for _, want := range []string{"tool_call", "tool_result", "answer", "patch"} {
		if !slices.Contains(kinds, want) {
			t.Errorf("the caller's run has no %s event: %v", want, kinds)
		}
	}
	pr, err := l.peer.List(ctx, runs.Filter{})
	if err != nil || len(pr) != 1 {
		t.Fatalf("the peer's table: %v, %v", pr, err)
	}
	pev, err := l.peer.Events(ctx, pr[0].ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var pkinds []string
	for _, e := range pev {
		pkinds = append(pkinds, e.Kind)
	}
	t.Logf("peer row: %s, events %s", pr[0].State, strings.Join(pkinds, ","))
	if pr[0].State != runs.Finished || !slices.Contains(pkinds, "dispatched") {
		t.Errorf("the peer's row %+v, events %v", pr[0], pkinds)
	}
}
