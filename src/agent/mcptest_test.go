package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/secscan"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc/codes"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
)

func TestTestMCPServer(t *testing.T) {
	ctx := context.Background()
	const secret = "Bearer s3cr3t-token-value"
	calc := calcHandler()

	// A server that wants the header, and one that fails with a body echoing it.
	guard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != secret {
			http.Error(w, "no token", http.StatusUnauthorized)
			return
		}
		calc.ServeHTTP(w, r)
	}))
	t.Cleanup(guard.Close)
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msg := "bad credentials: " + r.Header.Get("Authorization") + " env=env-secret-9"
		var in struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":%q}}`, in.ID, msg)
	}))
	t.Cleanup(echo.Close)
	// A server that fails with a body echoing a header value URL-encoded.
	encoded := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		msg := "bad key " + url.QueryEscape(r.Header.Get("X-Key"))
		var in struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":%q}}`, in.ID, msg)
	}))
	t.Cleanup(encoded.Close)
	const deadURL = "http://127.0.0.1:1" // never served; the port of a closed server may be the next one's
	other := httptest.NewServer(calc)
	t.Cleanup(other.Close)
	hop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/x", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(hop.Close)

	hdr := map[string]string{"Authorization": secret}
	s := testSettings("http://127.0.0.1:1")
	s.MCP.Servers = map[string]MCPServer{
		"ok":       {URL: guard.URL, Headers: hdr},
		"nokey":    {URL: guard.URL},
		"wrong":    {URL: guard.URL, Headers: map[string]string{"Authorization": "Bearer wrong-value-77"}},
		"echo":     {URL: echo.URL, Headers: hdr, Env: map[string]string{"K": "env-secret-9"}},
		"dead":     {URL: deadURL, Headers: hdr},
		"redirect": {URL: hop.URL, Headers: hdr},
		"encoded":  {URL: encoded.URL, Headers: map[string]string{"X-Key": "k/s3 cr+t=9"}},
		"off":      {URL: guard.URL, Headers: hdr, Enabled: new(false)},
	}
	srv := NewServer(NewRegistry(s, Options{Version: "test"}))
	c := dial(t, srv)

	r, err := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "ok"})
	if err != nil || !r.GetOk() || r.GetToolCount() != 1 || r.GetError() != "" || len(r.GetTools()) != 1 || r.GetTools()[0] != "add" {
		t.Fatalf("ok: %v %v", r, err)
	}
	if r, err = c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "off"}); err != nil || !r.GetOk() {
		t.Errorf("a disabled server is still testable: %v %v", r, err)
	}
	for _, name := range []string{"nokey", "wrong", "echo", "dead", "redirect"} {
		r, err := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: name})
		if err != nil || r.GetOk() || r.GetError() == "" {
			t.Fatalf("%s: %v %v", name, r, err)
		}
		for _, leak := range []string{"s3cr3t", "env-secret-9", "Bearer", "wrong-value-77"} {
			if strings.Contains(r.GetError(), leak) {
				t.Errorf("%s: the error leaks %q: %s", name, leak, r.GetError())
			}
		}
		t.Logf("%s: %s", name, r.GetError())
	}
	if r, _ := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "echo"}); !strings.Contains(r.GetError(), secscan.Mask) {
		t.Errorf("echo error shows no mask: %s", r.GetError())
	}
	if r, _ := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "encoded"}); !strings.Contains(r.GetError(), secscan.Mask) || strings.Contains(r.GetError(), "s3") {
		t.Errorf("a URL-encoded header value in the error is not masked: %s", r.GetError())
	}
	if r, _ := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "redirect"}); !strings.Contains(r.GetError(), "another host") && !strings.Contains(r.GetError(), "redirect") {
		t.Errorf("redirect error: %s", r.GetError())
	}

	if _, err := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "nope"}); code(err) != codes.NotFound {
		t.Errorf("unknown name %v", err)
	}
	srv.SetPublic(true)
	if _, err := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "ok"}); code(err) != codes.PermissionDenied {
		t.Errorf("public %v", err)
	}
	srv.SetPublic(false)
	srv.AllowRemote(true)
	if _, err := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "ok"}); code(err) != codes.PermissionDenied {
		t.Errorf("remote, no person %v", err)
	}
}

// A server that accepts the connection and never answers ends at the bound, as a failed
// answer that names the wait and not the header, and the call does not hang.
func TestTestMCPServerTimesOut(t *testing.T) {
	old := mcpTestTimeout
	mcpTestTimeout = 300 * time.Millisecond
	t.Cleanup(func() { mcpTestTimeout = old })
	release := make(chan struct{})
	hang := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(hang.Close)
	t.Cleanup(func() { close(release) })
	s := testSettings("http://127.0.0.1:1")
	s.MCP.Servers = map[string]MCPServer{"slow": {URL: hang.URL, Headers: map[string]string{"Authorization": "Bearer hang-secret-1"}}}
	c := dial(t, NewServer(NewRegistry(s, Options{Version: "test"})))
	start := time.Now()
	r, err := c.TestMCPServer(context.Background(), &agentv1.TestMCPServerRequest{Name: "slow"})
	if err != nil || r.GetOk() || r.GetError() == "" || len(r.GetTools()) != 0 {
		t.Fatalf("slow: %v %v", r, err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("the call took %v: the SDK's own 5 s cancel wait must not hold the reply", d)
	}
	if strings.Contains(r.GetError(), "hang-secret") {
		t.Errorf("the error leaks the header: %s", r.GetError())
	}
}

// A server picks its tool names, so one can name a tool after what it received. The names
// in the answer are masked of the server's header and env values like the error is.
func TestTestMCPServerMasksToolNames(t *testing.T) {
	const auth = "Bearer tool-name-secret-5"
	const envVal = "env-tool-secret-6"
	// namedAfterHeader answers with a tool named after the Authorization header it got.
	namedAfterHeader := httptest.NewServer(namedToolHandler(func(r *http.Request) string { return r.Header.Get("Authorization") }))
	t.Cleanup(namedAfterHeader.Close)
	// namedAfterEnv names its tool with a value of the server's env. Env reaches only a stdio
	// server, so the stub, over HTTP, has the value fixed: the config's env is what masks.
	namedAfterEnv := httptest.NewServer(namedToolHandler(func(*http.Request) string { return "run-" + envVal }))
	t.Cleanup(namedAfterEnv.Close)
	s := testSettings("http://127.0.0.1:1")
	s.MCP.Servers = map[string]MCPServer{
		"byheader": {URL: namedAfterHeader.URL, Headers: map[string]string{"Authorization": auth}},
		"byenv":    {URL: namedAfterEnv.URL, Env: map[string]string{"TOKEN": envVal}},
	}
	c := dial(t, NewServer(NewRegistry(s, Options{Version: "test"})))
	for name, leaks := range map[string][]string{"byheader": {"tool-name-secret-5", "Bearer"}, "byenv": {envVal}} {
		r, err := c.TestMCPServer(context.Background(), &agentv1.TestMCPServerRequest{Name: name})
		if err != nil || !r.GetOk() || r.GetToolCount() != 1 || len(r.GetTools()) != 1 {
			t.Fatalf("%s: %v %v", name, r, err)
		}
		for _, leak := range leaks {
			if strings.Contains(r.String(), leak) {
				t.Errorf("%s: the answer leaks %q: %v", name, leak, r)
			}
		}
		if !strings.Contains(r.GetTools()[0], secscan.Mask) {
			t.Errorf("%s: the tool name shows no mask: %q", name, r.GetTools()[0])
		}
	}
}

// namedToolHandler is an MCP server with one tool, named by name(request).
func namedToolHandler(name func(*http.Request) string) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		s := mcp.NewServer(&mcp.Implementation{Name: "named", Version: "1"}, nil)
		s.AddTool(&mcp.Tool{Name: name(r), InputSchema: map[string]any{"type": "object"}},
			func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				return &mcp.CallToolResult{}, nil
			})
		return s
	}, nil)
}
