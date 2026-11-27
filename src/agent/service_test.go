package agent

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	agentv1 "github.com/inorbithr/ahto/src/pb/ahto/agent/v1"
)

// testSettings has ollama on the fake chat server as the default agent, claude on a
// binary that does not exist, and grok without a key.
func testSettings(base string) Settings {
	var s Settings
	s.Enabled = true
	s.SetDefaults()
	s.Default = Ollama
	s.Ollama = Config{Enabled: true, Auth: AuthNone, Model: "m1", BaseURL: base, Timeout: DefaultTimeout}
	s.Claude.Binary = "ahto-test-no-such-claude"
	s.Grok.Enabled = true
	return s
}

func dial(t *testing.T, srv *Server) agentv1.AgentServiceClient {
	t.Helper()
	l := bufconn.Listen(1 << 20)
	g := grpc.NewServer()
	agentv1.RegisterAgentServiceServer(g, srv)
	go func() { _ = g.Serve(l) }()
	t.Cleanup(g.Stop)
	cc, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return l.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return agentv1.NewAgentServiceClient(cc)
}

func code(err error) codes.Code { return status.Code(err) }

func TestRegistry(t *testing.T) {
	ctx := context.Background()
	f := &fakeChat{models: []string{"m1"}}
	r := NewRegistry(testSettings(f.start(t)), Options{Version: "test"})

	if a, err := r.Get("default"); err != nil || a.Info().Name != Ollama {
		t.Fatalf("default = %v, %v", a, err)
	}
	if _, err := r.Get("gpt"); !errors.Is(err, ErrUnknown) {
		t.Fatalf("unknown = %v", err)
	}
	list := r.List(ctx)
	if len(list) != len(Names) {
		t.Fatalf("listed %d", len(list))
	}
	byName := map[string]Listed{}
	for i, l := range list {
		if l.Name != Names[i] {
			t.Fatalf("order %d is %s", i, l.Name)
		}
		byName[l.Name] = l
	}
	if l := byName[Ollama]; !l.Ready || l.Kind != KindChat {
		t.Errorf("ollama %+v", l)
	}
	if l := byName[Claude]; l.Ready || !strings.Contains(l.Reason, "not installed") {
		t.Errorf("claude %+v", l)
	}
	if l := byName[Grok]; l.Ready || !strings.Contains(l.Reason, "api_key") {
		t.Errorf("grok %+v", l)
	}
	if l := byName[Mistral]; l.Enabled || l.Reason != "disabled in the settings" {
		t.Errorf("mistral %+v", l)
	}

	// Reload swaps the agents; agents.enabled off turns every one off.
	s := testSettings(f.start(t))
	s.Enabled = false
	r.Reload(s)
	for _, l := range r.List(ctx) {
		if l.Enabled {
			t.Errorf("%s still on", l.Name)
		}
	}

	// Inside a run every agent is off.
	t.Setenv(RunEnv, "1")
	r.Reload(testSettings(f.start(t)))
	if a, _ := r.Get(Ollama); a.Info().Enabled {
		t.Error("ollama on inside a run")
	}
}

func TestService(t *testing.T) {
	ctx := context.Background()
	f := &fakeChat{models: []string{"m1"}, answer: func(int, map[string]any) []string {
		return []string{
			`{"choices":[{"delta":{"content":"Hi "}}]}`,
			`{"choices":[{"delta":{"content":"there."}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":2}}`,
		}
	}}
	srv := NewServer(NewRegistry(testSettings(f.start(t)), Options{Version: "test"}))
	c := dial(t, srv)

	list, err := c.ListAgents(ctx, &agentv1.ListAgentsRequest{})
	if err != nil || list.GetDefaultAgent() != Ollama || len(list.GetAgents()) != len(Names) {
		t.Fatalf("list %v %v", list, err)
	}

	stream, err := c.Run(ctx, &agentv1.RunRequest{Name: "default", Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	var last *agentv1.Event
	for {
		m, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, m.GetEvent().GetKind())
		last = m.GetEvent()
		if m.GetEvent().GetTime() == nil {
			t.Errorf("%s event has no time", m.GetEvent().GetKind())
		}
	}
	if k := strings.Join(got, ","); k != "delta,delta,usage,text,done" || last.GetText() != "Hi there." {
		t.Fatalf("run %s %q", k, last.GetText())
	}

	ask, err := c.Ask(ctx, &agentv1.AskRequest{Name: Ollama, Prompt: "hello"})
	if err != nil || ask.GetText() != "Hi there." || ask.GetUsage().GetOutputTokens() != 2 || ask.GetUsage().GetTurns() != 1 {
		t.Fatalf("ask %v %v", ask, err)
	}
	for _, e := range ask.GetEvents() {
		if e.GetKind() == EventDelta {
			t.Error("ask kept a delta")
		}
	}

	for _, tc := range []struct {
		req  *agentv1.AskRequest
		code codes.Code
		msg  string
	}{
		{&agentv1.AskRequest{Name: Ollama}, codes.InvalidArgument, "prompt"},
		{&agentv1.AskRequest{Name: Ollama, Prompt: "x", Dir: "rel/dir"}, codes.InvalidArgument, "absolute"},
		{&agentv1.AskRequest{Name: "gpt", Prompt: "x"}, codes.NotFound, "gpt"},
		{&agentv1.AskRequest{Name: Mistral, Prompt: "x"}, codes.FailedPrecondition, "disabled"},
		{&agentv1.AskRequest{Name: Grok, Prompt: "x"}, codes.FailedPrecondition, "api_key"},
	} {
		_, err := c.Ask(ctx, tc.req)
		if code(err) != tc.code || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%v: %v, want %s with %q", tc.req, err, tc.code, tc.msg)
		}
	}

	// A failed run: Run streams the error, Ask answers Aborted.
	f.status, f.body = 500, `{"error":{"message":"model crashed"}}`
	if _, err := c.Ask(ctx, &agentv1.AskRequest{Prompt: "x"}); code(err) != codes.Aborted || !strings.Contains(err.Error(), "model crashed") {
		t.Errorf("failed ask %v", err)
	}
	f.status = 0

	// Public mode and remote clients refuse everything; listing too.
	srv.SetPublic(true)
	if _, err := c.ListAgents(ctx, &agentv1.ListAgentsRequest{}); code(err) != codes.PermissionDenied {
		t.Errorf("public list %v", err)
	}
	srv.SetPublic(false)
	srv.AllowRemote(true)
	s, err := c.Run(ctx, &agentv1.RunRequest{Prompt: "x"})
	if err == nil {
		_, err = s.Recv()
	}
	if code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "allow_remote") {
		t.Errorf("remote run %v", err)
	}
}
