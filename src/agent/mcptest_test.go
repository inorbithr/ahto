package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()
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
		"echo":     {URL: echo.URL, Headers: hdr, Env: map[string]string{"K": "env-secret-9"}},
		"dead":     {URL: deadURL, Headers: hdr},
		"redirect": {URL: hop.URL, Headers: hdr},
		"off":      {URL: guard.URL, Headers: hdr, Enabled: new(false)},
	}
	srv := NewServer(NewRegistry(s, Options{Version: "test"}))
	c := dial(t, srv)

	r, err := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "ok"})
	if err != nil || !r.GetOk() || r.GetToolCount() != 1 || r.GetError() != "" {
		t.Fatalf("ok: %v %v", r, err)
	}
	if r, err = c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "off"}); err != nil || !r.GetOk() {
		t.Errorf("a disabled server is still testable: %v %v", r, err)
	}
	for _, name := range []string{"nokey", "echo", "dead", "redirect"} {
		r, err := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: name})
		if err != nil || r.GetOk() || r.GetError() == "" {
			t.Fatalf("%s: %v %v", name, r, err)
		}
		for _, leak := range []string{"s3cr3t", "env-secret-9", "Bearer"} {
			if strings.Contains(r.GetError(), leak) {
				t.Errorf("%s: the error leaks %q: %s", name, leak, r.GetError())
			}
		}
		t.Logf("%s: %s", name, r.GetError())
	}
	if r, _ := c.TestMCPServer(ctx, &agentv1.TestMCPServerRequest{Name: "echo"}); !strings.Contains(r.GetError(), "***") {
		t.Errorf("echo error shows no mask: %s", r.GetError())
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
