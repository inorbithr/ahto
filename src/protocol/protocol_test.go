package protocol

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"

	"github.com/0x19/ahto/src/base"
	basev1 "github.com/0x19/ahto/src/pb/ahto/base/v1"
)

// serve starts a gateway with the settings and returns the URL of its router.
func serve(t *testing.T, s Settings) (*Gateway, string) {
	t.Helper()
	return serveWith(t, s, Options{})
}

// serveWith is serve with the local services and the surfaces of the options.
func serveWith(t *testing.T, s Settings, o Options) (*Gateway, string) {
	t.Helper()
	o.Version, o.Environment, o.Logger = "test", "development", zerolog.Nop()
	g, err := New(t.Context(), s, o)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(g.Router())
	t.Cleanup(func() { srv.Close(); g.Close() })
	return g, srv.URL
}

// do sends a request and returns the status and the body.
func do(t *testing.T, method, url, body string, header ...string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	out, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(out)
}

// connect opens an MCP session with the go-sdk client. No credentials are sent.
func connect(t *testing.T, url string) *mcp.ClientSession {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: url + "/mcp", DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func toolNames(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func text(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if len(res.Content) != 1 {
		t.Fatalf("content: %d parts", len(res.Content))
	}
	return res.Content[0].(*mcp.TextContent).Text
}

func TestSettings(t *testing.T) {
	var s Settings
	s.SetDefaults()
	if err := s.Validate(); err != nil || s.Listen != DefaultListen {
		t.Fatalf("defaults: %+v, %v", s, err)
	}
	for name, change := range map[string]func(*Settings){
		"remote listen":    func(s *Settings) { s.Listen = "0.0.0.0:8080" },
		"reserved backend": func(s *Settings) { s.Services = map[string]Service{BaseBackend: {Address: "127.0.0.1:1"}} },
		"no address":       func(s *Settings) { s.Services = map[string]Service{"a": {}} },
		"bad glob":         func(s *Settings) { s.MCP.Deny = []string{"[a"} },
		"bad origin":       func(s *Settings) { s.Origins = []string{"https://a.example/path"} },
		"origin no scheme": func(s *Settings) { s.Origins = []string{"a.example"} },
	} {
		s := Settings{}
		s.SetDefaults()
		change(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s passed validation", name)
		}
	}
	remote := Settings{Listen: "0.0.0.0:8080", AllowRemote: true, Origins: []string{"https://app.example", "https://app.example:8443"}}
	remote.SetDefaults()
	if err := remote.Validate(); err != nil {
		t.Errorf("allow_remote: %v", err)
	}
}

// The guard decides from the socket peer, not from a Host header the caller chooses.
func TestGuardPeer(t *testing.T) {
	g, _ := serve(t, Settings{})
	for peer, want := range map[string]int{"127.0.0.1:5000": 200, "[::1]:5000": 200, "192.0.2.1:1234": 403} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", "http://localhost:8080/healthz", nil)
		req.RemoteAddr = peer
		rec := httptest.NewRecorder()
		g.Router().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("peer %s: %d, want %d", peer, rec.Code, want)
		}
	}
	remote, _ := serve(t, Settings{AllowRemote: true, Listen: "0.0.0.0:8080"})
	req := httptest.NewRequestWithContext(t.Context(), "GET", "http://example.test/healthz", nil)
	rec := httptest.NewRecorder()
	remote.Router().ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Errorf("allow_remote: %d, want 200", rec.Code)
	}
}

func TestREST(t *testing.T) {
	_, url := serve(t, Settings{})

	for _, tc := range []struct {
		method, path, body string
		header             []string
		code               int
		want               string
	}{
		{"GET", "/healthz", "", nil, 200, `"ok"`},
		{"GET", "/readyz", "", nil, 200, `"name":"base"`},
		{"GET", "/v1/base/ping?message=hi", "", nil, 200, `"message":"hi"`},
		{"GET", "/v1/base/info", "", nil, 200, `"version":"test"`},
		{"GET", "/v1/base/info", "", nil, 200, `"listen":"127.0.0.1:8080"`},
		{"GET", "/v1/base/info", "", nil, 200, `{"name":"mcp","path":"/mcp"}`},
		{"GET", "/v1/base/info", "", nil, 200, `{"name":"grpc","path":""}`},
		{"GET", "/v1/base/services", "", nil, 200, `"ahto.base.v1.BaseService"`},
		{"GET", "/v1/base/ping?nope=1", "", nil, 400, `"invalid_argument"`},
		{"POST", "/v1/base/ping", "", nil, 405, `"method_not_allowed"`},
		{"GET", "/v1/nope", "", nil, 404, `"not_found"`},
		{"POST", "/v1/base/watch", `{"count":1000}`, nil, 400, `"invalid_argument"`},
		{"POST", "/v1/base/watch", `{`, nil, 400, `"invalid_argument"`},
		// Not from this machine: a foreign page, or a rebound DNS name.
		{"GET", "/healthz", "", []string{"Origin", "https://evil.example"}, 403, `"permission_denied"`},
		{"GET", "/healthz", "", []string{"Origin", "http://localhost:3000"}, 200, `"ok"`},
	} {
		code, body := do(t, tc.method, url+tc.path, tc.body, tc.header...)
		if code != tc.code || !strings.Contains(body, tc.want) {
			t.Errorf("%s %s: %d %s; want %d with %s", tc.method, tc.path, code, body, tc.code, tc.want)
		}
	}

	req, _ := http.NewRequestWithContext(t.Context(), "GET", url+"/healthz", nil)
	req.Host = "evil.example"
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != 403 {
		t.Errorf("foreign Host: %d, want 403", res.StatusCode)
	}

	// A server stream is server-sent events: one per message, then "end".
	req, _ = http.NewRequestWithContext(t.Context(), "POST", url+"/v1/base/watch", strings.NewReader(`{"count":2,"interval_ms":1}`))
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var events []string
	for sc := bufio.NewScanner(res.Body); sc.Scan(); {
		if name, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
			events = append(events, name)
		}
	}
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream" || strings.Join(events, ",") != "message,message,end" {
		t.Errorf("stream: %s %v", ct, events)
	}
}

func TestMCP(t *testing.T) {
	yes := true
	_, url := serve(t, Settings{MCP: MCP{
		Deny:           []string{"base_get_*"},
		MaxStreamItems: 2,
		Tools:          map[string]Tool{"base_ping": {Title: "Ping", Description: "Says hello.", Idempotent: &yes}},
	}})
	session := connect(t, url)

	// A denied tool is not listed and cannot be called.
	if got := strings.Join(toolNames(t, session), ","); got != "base_check_update,base_list_services,base_ping,base_watch,base_watch_status" {
		t.Errorf("tools: %s", got)
	}
	if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_get_info"}); err == nil {
		t.Error("a denied tool was callable")
	}

	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		// Watch is a POST, but its rpc says NO_SIDE_EFFECTS, so a client may call it freely.
		if tool.Name == "base_watch" && (!tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint) {
			t.Errorf("base_watch is not read-only: %+v", tool.Annotations)
		}
		if tool.Name != "base_ping" {
			continue
		}
		schema, _ := json.Marshal(tool.InputSchema)
		if tool.Description != "Says hello." || tool.Annotations.Title != "Ping" || !tool.Annotations.ReadOnlyHint ||
			!tool.Annotations.IdempotentHint || !strings.Contains(string(schema), `"message"`) {
			t.Errorf("base_ping: %+v %+v %s", tool, tool.Annotations, schema)
		}
	}

	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{"message": "hi"}})
	if err != nil || res.IsError || !strings.Contains(text(t, res), `"message":"hi"`) {
		t.Fatalf("ping: %+v, %v", res, err)
	}

	// A failure of the call is a tool result the model can read.
	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{"nope": 1}})
	if err != nil || !res.IsError || !strings.Contains(text(t, res), `"invalid_argument"`) {
		t.Errorf("bad arguments: %+v, %v", res, err)
	}
	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_watch", Arguments: map[string]any{"count": 1000}})
	if err != nil || !res.IsError || !strings.Contains(text(t, res), `"invalid_argument"`) {
		t.Errorf("backend error: %+v, %v", res, err)
	}

	// A stream is collected, up to max_stream_items.
	var got Collected
	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_watch", Arguments: map[string]any{"count": 2, "interval_ms": 1}})
	if err != nil || res.IsError || json.Unmarshal([]byte(text(t, res)), &got) != nil || len(got.Items) != 2 {
		t.Fatalf("watch: %+v, %v", res, err)
	}
	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_watch", Arguments: map[string]any{"count": 5, "interval_ms": 1}})
	if err != nil || res.IsError || json.Unmarshal([]byte(text(t, res)), &got) != nil || len(got.Items) != 2 || got.Reason != "max_items" {
		t.Errorf("watch over the limit: %+v, %v", got, err)
	}
}

func TestMCPStreamTimeout(t *testing.T) {
	_, url := serve(t, Settings{MCP: MCP{StreamTimeout: 150 * time.Millisecond}})
	res, err := connect(t, url).CallTool(t.Context(), &mcp.CallToolParams{Name: "base_watch", Arguments: map[string]any{"count": 50, "interval_ms": 40}})
	var got Collected
	if err != nil || res.IsError || json.Unmarshal([]byte(text(t, res)), &got) != nil || !got.Truncated || got.Reason != "timeout" || len(got.Items) == 0 {
		t.Errorf("timeout: %+v, %+v, %v", res, got, err)
	}
}

// reflectionServer starts a gRPC server on loopback that describes itself through reflection.
func reflectionServer(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	lis, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := grpc.NewServer()
	basev1.RegisterBaseServiceServer(srv, &base.Service{Version: "remote", Environment: "test"})
	reflection.Register(srv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

func TestBackends(t *testing.T) {
	// One backend read through reflection, one from the embedded set, one that is down.
	closed, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := closed.Addr().String()
	_ = closed.Close()
	addr := reflectionServer(t)
	g, url := serve(t, Settings{Services: map[string]Service{
		"remote": {Address: addr},
		"copy":   {Address: addr, Descriptors: DescriptorsEmbedded},
		"down":   {Address: down},
	}})

	code, body := do(t, "GET", url+"/readyz", "")
	if code != 503 || !strings.Contains(body, `"name":"down"`) {
		t.Errorf("readyz: %d %s", code, body)
	}
	ready := map[string]bool{}
	for _, b := range g.Backends() {
		ready[b.GetName()] = b.GetReady()
	}
	if !ready["base"] || !ready["remote"] || !ready["copy"] || ready["down"] {
		t.Errorf("ready: %v", ready)
	}

	// Two backends serve the same routes; the tools tell them apart.
	session := connect(t, url)
	names := strings.Join(toolNames(t, session), ",")
	for _, want := range []string{"base_get_info", "remote_get_info", "copy_get_info", "remote_watch"} {
		if !strings.Contains(names, want) {
			t.Errorf("tools %s lack %s", names, want)
		}
	}
	if strings.Contains(names, "down_") {
		t.Errorf("tools of a backend that is down: %s", names)
	}
	for tool, version := range map[string]string{"base_get_info": "test", "remote_get_info": "remote", "copy_get_info": "remote"} {
		res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool})
		if err != nil || res.IsError || !strings.Contains(text(t, res), `"version":"`+version+`"`) {
			t.Errorf("%s: %+v, %v", tool, res, err)
		}
	}
}
