package protocol

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	basev1 "github.com/inorbithr/ahto/sdk/go/ahto/base/v1"
	"github.com/inorbithr/ahto/src/base"
	"github.com/inorbithr/ahto/src/buildhealth"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/testmcp"
)

// serve starts a gateway with the settings and returns the URL of its router.
func serve(t *testing.T, s Settings) (*Gateway, string) {
	t.Helper()
	return serveWith(t, s, Options{})
}

// serveWith is serve with the local services and the surfaces of the options.
func serveWith(t testing.TB, s Settings, o Options) (*Gateway, string) {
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

// connect opens an MCP session with the go-sdk client on the view that lists every
// tool (the bare /mcp lists the core tools). No credentials are sent.
func connect(t *testing.T, url string) *mcp.ClientSession {
	t.Helper()
	return connectTo(t, url+"/mcp?tools=all")
}

// connectTo opens an MCP session on an endpoint, query included.
func connectTo(t *testing.T, endpoint string) *mcp.ClientSession {
	t.Helper()
	return testmcp.Session(t, endpoint, nil)
}

// listTools is the tools/list answer of a session: the one place the tests list the
// tools, with their descriptions and schemas.
func listTools(t *testing.T, session *mcp.ClientSession) []*mcp.Tool {
	t.Helper()
	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return list.Tools
}

func toolNames(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	var names []string
	for _, tool := range listTools(t, session) {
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
		"default tools":    func(s *Settings) { s.MCP.DefaultTools = "most" },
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
		Brief:          briefOff(), // the tools in full, as before brief became the default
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

	for _, tool := range listTools(t, session) {
		// Watch is a POST, but its rpc says NO_SIDE_EFFECTS, so a client may call it freely.
		if tool.Name == "base_watch" && (!tool.Annotations.ReadOnlyHint || !tool.Annotations.IdempotentHint) {
			t.Errorf("base_watch is not read-only: %+v", tool.Annotations)
		}
		// Every tool states its open-world hint; MCP reads an unset one as open-world.
		// The local tools are closed-world (false); base_check_update reaches GitHub (true).
		if tool.Annotations.OpenWorldHint == nil {
			t.Errorf("%s: OpenWorldHint is unset", tool.Name)
		} else if want := tool.Name == "base_check_update"; *tool.Annotations.OpenWorldHint != want {
			t.Errorf("%s: OpenWorldHint %v, want %v", tool.Name, *tool.Annotations.OpenWorldHint, want)
		}
		if tool.Name != "base_ping" {
			continue
		}
		schema, _ := json.Marshal(tool.InputSchema)
		if tool.Description != "Says hello." || tool.Annotations.Title != "Ping" || !tool.Annotations.ReadOnlyHint ||
			!tool.Annotations.IdempotentHint || !strings.Contains(string(schema), `"message"`) ||
			!strings.Contains(string(schema), `"max_bytes"`) || !strings.Contains(string(schema), `"skip"`) {
			t.Errorf("base_ping: %+v %+v %s", tool, tool.Annotations, schema)
		}
	}

	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{"message": "hi"}})
	if err != nil || res.IsError || !strings.Contains(text(t, res), `"message":"hi"`) {
		t.Fatalf("ping: %+v, %v", res, err)
	}

	// In the full list the answer is text and, as the tool lists an outputSchema, structuredContent.
	if res.StructuredContent == nil || len(res.Content) != 1 {
		t.Errorf("ping sent %d parts and structured %v", len(res.Content), res.StructuredContent != nil)
	}

	// An answer over max_bytes is cut at whole lines and says how to read on.
	long := strings.Repeat("a line of the message\n", 200)
	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{"message": long, "max_bytes": 1024}})
	var cut struct {
		Message string    `json:"message"`
		Cut     Truncated `json:"_truncated"`
	}
	if err != nil || res.IsError || len(text(t, res)) > 1024 || json.Unmarshal([]byte(text(t, res)), &cut) != nil ||
		cut.Cut.Field != "message" || cut.Cut.Total != 200 || cut.Cut.NextSkip == 0 || !strings.HasSuffix(cut.Message, "\n") {
		t.Errorf("cut: %+v, %v", cut, err)
	}
	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{"message": long, "max_bytes": 1024, "skip": 195}})
	if err != nil || res.IsError || json.Unmarshal([]byte(text(t, res)), &cut) != nil || cut.Cut.Returned != 5 || cut.Cut.NextSkip != 0 {
		t.Errorf("last part: %+v, %v", cut, err)
	}
	res, err = session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{"max_bytes": 5}})
	if err != nil || !res.IsError || !strings.Contains(text(t, res), `"invalid_argument"`) {
		t.Errorf("bad max_bytes: %+v, %v", res, err)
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

// stdio runs ServeMCP on a pair of pipes and returns the client's ends: what the
// client writes and what it reads. Closing the writer ends the session.
func stdio(t *testing.T, g *Gateway) (io.WriteCloser, io.ReadCloser, <-chan error) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- g.ServeMCP(t.Context(), inR, outW)
		_ = outW.Close()
	}()
	t.Cleanup(func() { _ = inW.Close(); _ = outR.Close() })
	return inW, outR, done
}

func TestMCPStdio(t *testing.T) {
	g, _ := serve(t, Settings{MCP: MCP{Brief: briefOff(), DefaultTools: DefaultToolsAll, Deny: []string{"base_get_*"}}})

	// On the wire: one JSON-RPC message per line, in and out.
	in, out, done := stdio(t, g)
	if _, err := io.WriteString(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"1"}}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	var init struct {
		ID     int `json:"id"`
		Result struct {
			ServerInfo   mcp.Implementation `json:"serverInfo"`
			Capabilities struct {
				Tools *struct {
					ListChanged bool `json:"listChanged"`
				} `json:"tools"`
			} `json:"capabilities"`
		} `json:"result"`
	}
	if err != nil || json.Unmarshal([]byte(line), &init) != nil || init.ID != 1 || init.Result.ServerInfo.Name != ServerName ||
		init.Result.Capabilities.Tools == nil || !init.Result.Capabilities.Tools.ListChanged {
		t.Fatalf("initialize line: %q, %v", line, err)
	}
	_ = in.Close()
	if err := <-done; err != nil {
		t.Errorf("session end: %v", err)
	}

	// Through the go-sdk client: the same tools and calls as over HTTP.
	in, out, done = stdio(t, g)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.IOTransport{Reader: out, Writer: in}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(toolNames(t, session), ","); got != "base_check_update,base_list_services,base_ping,base_watch,base_watch_status" {
		t.Errorf("tools: %s", got)
	}
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{"message": "hi"}})
	if err != nil || res.IsError || !strings.Contains(text(t, res), `"message":"hi"`) {
		t.Fatalf("ping: %+v, %v", res, err)
	}
	if _, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_get_info"}); err == nil {
		t.Error("a denied tool was callable")
	}
	_ = session.Close()
	if err := <-done; err != nil {
		t.Errorf("session end: %v", err)
	}
}

func TestMCPSSE(t *testing.T) {
	// The 2024-11-05 transport: a GET opens the event stream, calls are POSTed to the
	// endpoint it names. Config can move it or turn it off like any surface.
	_, url := serve(t, Settings{Surfaces: map[string]SurfaceSettings{SurfaceMCPSSE: {Path: "/legacy/sse"}}, MCP: MCP{DefaultTools: DefaultToolsAll}})
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.SSEClientTransport{Endpoint: url + "/legacy/sse"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if !strings.Contains(strings.Join(toolNames(t, session), ","), "base_ping") {
		t.Error("tools lack base_ping")
	}
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "base_ping", Arguments: map[string]any{"message": "hi"}})
	if err != nil || res.IsError || !strings.Contains(text(t, res), `"message":"hi"`) {
		t.Fatalf("ping: %+v, %v", res, err)
	}

	// The loopback guard holds on this surface as on the others.
	if code, _ := do(t, "GET", url+"/legacy/sse", "", "Origin", "https://example.com"); code != http.StatusForbidden {
		t.Errorf("foreign origin: %d", code)
	}
}

func TestMCPToolsChange(t *testing.T) {
	// A session that stays open (stdio, SSE) sees a backend whose tools load later and is
	// told the list changed.
	// The backend's address is a socket file of this test, known before anything listens on it: a
	// port reserved and released could be another process's by then. Short, for the 104 bytes of
	// a socket path on macOS.
	dir, err := os.MkdirTemp("", "late") //nolint:usetesting // t.TempDir is too long for a socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s")
	g, url := serve(t, Settings{Services: map[string]Service{"late": {Address: "unix:" + sock}}, MCP: MCP{DefaultTools: DefaultToolsAll}})
	// A session on a view that keeps only the late group, open before it loads.
	view := connectTo(t, url+"/mcp?tools=late,full")
	if names := toolNames(t, view); len(names) != 0 {
		t.Fatalf("late view before the backend loaded: %v", names)
	}

	in, out, _ := stdio(t, g)
	changed := make(chan struct{}, 1)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
			select {
			case changed <- struct{}{}:
			default:
			}
		},
	})
	session, err := client.Connect(t.Context(), &mcp.IOTransport{Reader: out, Writer: in}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	if names := strings.Join(toolNames(t, session), ","); strings.Contains(names, "late_") {
		t.Fatalf("tools of a backend that is down: %s", names)
	}

	reflectionServerAt(t, "unix", sock)
	deadline := time.Now().Add(15 * time.Second)
	loaded := func() bool {
		for _, tool := range g.Tools() {
			if tool.Name == "late_get_info" {
				return true
			}
		}
		return false
	}
	for !loaded() && time.Now().Before(deadline) {
		g.mu.Lock()
		g.lastTry = time.Time{}
		g.mu.Unlock()
		g.Refresh(t.Context())
		time.Sleep(50 * time.Millisecond)
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no tools/list_changed")
	}
	if names := strings.Join(toolNames(t, session), ","); !strings.Contains(names, "late_get_info") || !strings.Contains(names, "base_get_info") {
		t.Errorf("tools after the backend loaded: %s", names)
	}
	if names := toolNames(t, view); len(names) == 0 || slices.ContainsFunc(names, func(n string) bool { return toolGroup(n) != "late" }) {
		t.Errorf("late view after the backend loaded: %v", names)
	}
	res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "late_get_info"})
	if err != nil || res.IsError || !strings.Contains(text(t, res), `"version":"remote"`) {
		t.Errorf("late_get_info: %+v, %v", res, err)
	}
}

// reflectionServer starts a gRPC server on loopback that describes itself through reflection.
func reflectionServer(t *testing.T) string {
	t.Helper()
	return reflectionServerAt(t, "tcp", "127.0.0.1:0")
}

// reflectionServerAt is reflectionServer on a given network and address.
func reflectionServerAt(t *testing.T, network, addr string) string {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), network, addr)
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

// /healthz?verbose carries the start time and the restart record; the plain one stays small.
func TestHealthzVerbose(t *testing.T) {
	_, url := serveWith(t, Settings{}, Options{RestartsRecent: 3, LastUncleanStop: "2026-12-07T10:00:12Z"})
	if code, body := do(t, "GET", url+"/healthz", ""); code != 200 || body != `{"status":"ok"}` {
		t.Errorf("healthz: %d %s", code, body)
	}
	code, body := do(t, "GET", url+"/healthz?verbose", "")
	if code != 200 {
		t.Fatalf("verbose: %d %s", code, body)
	}
	for _, want := range []string{`"status":"ok"`, `"restarts_recent":3`, `"last_unclean_stop":"2026-12-07T10:00:12Z"`, `"started_at":"20`, `"version":"test"`} {
		if !strings.Contains(body, want) {
			t.Errorf("verbose body %s lacks %s", body, want)
		}
	}
}

// TestReadyzReportsLoading: with Options.NotReady a connected backend that is still loading
// makes /readyz answer 503 with the reason in its error while /healthz stays 200, and 200
// once the reason is gone (#1422). Every 503 problem carries Retry-After.
func TestReadyzReportsLoading(t *testing.T) {
	var reason atomic.Value
	reason.Store("reading the heads of the repositories (1 of 7)")
	_, url := serveWith(t, Settings{}, Options{NotReady: func() (string, string) { return "base", reason.Load().(string) }})
	if code, _ := do(t, "GET", url+"/healthz", ""); code != 200 {
		t.Errorf("healthz while loading: %d", code)
	}
	code, body := do(t, "GET", url+"/readyz", "")
	if code != 503 || !strings.Contains(body, "reading the heads of the repositories (1 of 7)") {
		t.Errorf("readyz while loading: %d %s", code, body)
	}
	reason.Store("")
	if code, body := do(t, "GET", url+"/readyz", ""); code != 200 {
		t.Errorf("readyz once loaded: %d %s", code, body)
	}
	rec := httptest.NewRecorder()
	FromError(status.Error(codes.Unavailable, "ahto is still reading x; ask again in a minute")).Write(rec)
	if rec.Code != 503 || rec.Header().Get("Retry-After") != "" {
		t.Errorf("a plain unavailable problem: %d, Retry-After %q, want none", rec.Code, rec.Header().Get("Retry-After"))
	}
	wait, err := status.New(codes.Unavailable, "still reading x").WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(10 * time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	FromError(wait.Err()).Write(rec)
	if rec.Code != 503 || rec.Header().Get("Retry-After") != "10" {
		t.Errorf("a still-reading problem: %d, Retry-After %q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

// The build record in /healthz?verbose and GetInfo carries a kind, a display name, counts, times
// and an outcome, never the error text or a path in it, and it is the same on a public gateway
// (#1418).
func TestHealthzVerboseBuildRecord(t *testing.T) {
	for _, public := range []bool{false, true} {
		var l buildhealth.Log
		l.Record("search_index", "demo/repo", errors.New("Out of Memory Error: /srv/lake/secret.duckdb: max_temp_directory_size 1 KiB"))
		_, url := serveWith(t, Settings{}, Options{Public: public, Builds: l.Builds, SpillHits: l.SpillCapHits})
		code, body := do(t, "GET", url+"/healthz?verbose", "")
		if code != 200 {
			t.Fatalf("public=%v: %d %s", public, code, body)
		}
		for _, want := range []string{`"kind":"search_index"`, `"name":"demo/repo"`, `"consecutive_failures":1`, `"last_outcome":"spill_cap"`, `"spill_cap_hits_since_start":1`, `"spill_cap_hits_last_hour":1`} {
			if !strings.Contains(body, want) {
				t.Errorf("public=%v: body %s lacks %s", public, body, want)
			}
		}
		for _, leak := range []string{"/srv", "secret", "Out of Memory", "max_temp_directory_size"} {
			if strings.Contains(body, leak) {
				t.Errorf("public=%v: body %s leaks %q", public, body, leak)
			}
		}
		_, info := do(t, "GET", url+"/v1/base/info", "")
		if !strings.Contains(info, "spill_cap") || strings.Contains(info, "secret") {
			t.Errorf("public=%v: GetInfo %s", public, info)
		}
	}
}

// A quiet event stream writes a comment line now and then, so a proxy does not close it;
// the line is not an event, and the messages still arrive (RFC 0030).
func TestStreamHeartbeat(t *testing.T) {
	old := heartbeatEvery
	heartbeatEvery = 20 * time.Millisecond
	t.Cleanup(func() { heartbeatEvery = old })
	_, url := serve(t, Settings{})
	req, _ := http.NewRequestWithContext(t.Context(), "POST", url+"/v1/base/watch", strings.NewReader(`{"count":2,"interval_ms":300}`))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var beats, messages int
	for sc := bufio.NewScanner(res.Body); sc.Scan(); {
		switch sc.Text() {
		case ": heartbeat":
			beats++
		case "event: message":
			messages++
		}
	}
	if beats == 0 || messages != 2 {
		t.Errorf("%d heartbeats, %d messages", beats, messages)
	}
}

// quietCall is a call that sends nothing until release closes, then ends.
type quietCall struct {
	grpc.ClientStream
	release chan struct{}
}

func (q *quietCall) RecvMsg(any) error {
	<-q.release
	return io.EOF
}

func (q *quietCall) Header() (metadata.MD, error) { return nil, nil }

// A stream that is quiet before its first message still gets its headers and an ": open"
// comment, then heartbeats, so a proxy with a header timeout does not cut a reattach to
// a quiet run (RFC 0030).
func TestStreamQuietBeforeFirstMessage(t *testing.T) {
	oldBeat, oldOpen := heartbeatEvery, openAfter
	heartbeatEvery, openAfter = 20*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { heartbeatEvery, openAfter = oldBeat, oldOpen })
	g, _ := serve(t, Settings{})
	var rpc *transcode.Rpc
	for _, r := range g.Rpcs() {
		if r.Streaming() {
			rpc = r
			break
		}
	}
	q := &quietCall{release: make(chan struct{})}
	_, cancel := context.WithCancel(t.Context())
	call := &Stream{gateway: g, identity: g.identity(), rpc: rpc, call: q, cancel: cancel}
	rec := httptest.NewRecorder()
	go func() { time.Sleep(150 * time.Millisecond); close(q.release) }()
	writeEvents(rec, call)
	body := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Errorf("status %d, type %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.HasPrefix(body, ": open\n\n") || !strings.Contains(body, ": heartbeat") || !strings.HasSuffix(body, "event: end\ndata: {}\n\n") {
		t.Errorf("body %q", body)
	}
}

// One person holds a few streams at most: the next is refused with a reason, and a
// closed stream frees its slot.
func TestStreamsPerPerson(t *testing.T) {
	_, url := serveWith(t, Settings{Limits: Limits{Streams: 1}}, Options{Identity: Identity{Authorize: func(c *Caller, rpc *transcode.Rpc, _ proto.Message) (string, error) {
		return "alice", nil
	}}})
	open := func() (*http.Response, context.CancelFunc) {
		ctx, cancel := context.WithCancel(t.Context())
		req, _ := http.NewRequestWithContext(ctx, "POST", url+"/v1/base/watch", strings.NewReader(`{"count":2,"interval_ms":5000}`))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return res, cancel
	}
	first, cancel := open()
	defer func() { _ = first.Body.Close() }()
	second, cancel2 := open()
	body, _ := io.ReadAll(second.Body)
	_ = second.Body.Close()
	cancel2()
	if second.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(body), ReasonTooManyStreams) {
		t.Fatalf("second stream: %d %s", second.StatusCode, body)
	}
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for {
		third, cancel3 := open()
		ok := third.StatusCode == http.StatusOK
		_ = third.Body.Close()
		cancel3()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("slot not freed: %d", third.StatusCode)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// deadWriter is a response writer whose client has gone: every write fails.
type deadWriter struct{ h http.Header }

func (d *deadWriter) Header() http.Header       { return d.h }
func (d *deadWriter) WriteHeader(int)           {}
func (d *deadWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

// answerThenWait answers once, then waits for its context, as a watch of a quiet run does.
type answerThenWait struct {
	grpc.ClientStream
	ctx  context.Context
	sent bool
}

func (a *answerThenWait) RecvMsg(any) error {
	if !a.sent {
		a.sent = true
		return nil
	}
	<-a.ctx.Done()
	return a.ctx.Err()
}

func (a *answerThenWait) Header() (metadata.MD, error) { return nil, nil }

// A watch whose client goes away ends writeEvents while its reader goroutine is still in
// Recv; the Close that follows must not race with that Recv (run with -race).
func TestStreamCloseAfterClientGone(t *testing.T) {
	g, _ := serve(t, Settings{})
	var rpc *transcode.Rpc
	for _, r := range g.Rpcs() {
		if r.Streaming() {
			rpc = r
			break
		}
	}
	for range 200 {
		ctx, cancel := context.WithCancel(t.Context())
		call := &Stream{gateway: g, identity: g.identity(), rpc: rpc, call: &answerThenWait{ctx: ctx}, cancel: cancel}
		writeEvents(&deadWriter{h: http.Header{}}, call)
		call.Close()
	}
}
