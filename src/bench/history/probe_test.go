package history

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// fakeGateway answers source_get_commit for the commits it holds, and records the query it was reached with.
func fakeGateway(t *testing.T, held ...string) (*httptest.Server, *string) {
	t.Helper()
	s := mcp.NewServer(&mcp.Implementation{Name: "ahto", Version: "test"}, nil)
	s.AddTool(&mcp.Tool{Name: "source_get_commit", InputSchema: map[string]any{"type": "object"}},
		func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			for _, h := range held {
				if strings.Contains(string(r.Params.Arguments), h) {
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"commit":"` + h + `"}`}}}, nil
				}
			}
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "not found"}}}, nil
		})
	var query string
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Path + "?" + r.URL.RawQuery
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, &query
}

func TestProbeServed(t *testing.T) {
	const base, fix = "aaaa1111", "bbbb2222"
	cut, q := fakeGateway(t, base)
	if err := ProbeServed(t.Context(), cut.URL, "r1", base, fix); err != nil {
		t.Fatalf("a cut gateway: %v", err)
	}
	if !strings.Contains(*q, "/mcp?") || !strings.Contains(*q, "pin=1") || !strings.Contains(*q, "repo=r1") {
		t.Errorf("the probe did not use the route's pinned URL: %s", *q)
	}
	full, _ := fakeGateway(t, base, fix)
	if err := ProbeServed(t.Context(), full.URL, "r1", base, fix); !errors.Is(err, ErrNotServed) {
		t.Errorf("a gateway with the fix: %v, want ErrNotServed", err)
	}
	empty, _ := fakeGateway(t)
	if err := ProbeServed(t.Context(), empty.URL, "r1", base, fix); !errors.Is(err, ErrNotServed) {
		t.Errorf("a gateway without the base: %v, want ErrNotServed", err)
	}
	other, _ := fakeGatewayText(t, "cccc3333")
	if err := ProbeServed(t.Context(), other.URL, "r1", base, fix); !errors.Is(err, ErrNotServed) {
		t.Errorf("text with another OID: %v, want ErrNotServed (base counted absent)", err)
	}
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusUnauthorized) }))
	t.Cleanup(auth.Close)
	if err := ProbeServed(t.Context(), auth.URL, "r1", base, fix); !errors.Is(err, ErrProbeAuth) {
		t.Errorf("identity-on gateway: %v, want ErrProbeAuth", err)
	}
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	if err := ProbeServed(t.Context(), dead.URL, "r1", base, fix); err == nil || errors.Is(err, ErrNotServed) {
		t.Errorf("an unreachable gateway: %v, want a plain error", err)
	}
}

// fakeGatewayText answers every source_get_commit with success and a fixed text.
func fakeGatewayText(t *testing.T, text string) (*httptest.Server, *string) {
	t.Helper()
	s := mcp.NewServer(&mcp.Implementation{Name: "ahto", Version: "test"}, nil)
	s.AddTool(&mcp.Tool{Name: "source_get_commit", InputSchema: map[string]any{"type": "object"}},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil
		})
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	t.Cleanup(srv.Close)
	return srv, nil
}

func TestProbeTimesOut(t *testing.T) {
	old := mcpTimeout
	mcpTimeout = 200 * time.Millisecond
	t.Cleanup(func() { mcpTimeout = old })
	release := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	t.Cleanup(hung.Close)
	t.Cleanup(func() { close(release) }) // runs first, so Close does not wait on the handler
	start := time.Now()
	if err := ProbeServed(t.Context(), hung.URL, "r1", "aaaa1111", "bbbb2222"); err == nil || errors.Is(err, ErrNotServed) {
		t.Errorf("hung gateway: %v, want a plain error", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Error("the probe did not time out")
	}
}
