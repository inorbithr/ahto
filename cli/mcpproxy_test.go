package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/identity"
)

// The proxy sends each line to the gateway with the headers, answers in JSON or event
// stream alike, says nothing to a notification, keeps the gateway's session id, asks for fresh
// headers once after a refusal, and answers a request it cannot deliver with a JSON-RPC error.
func TestMCPProxyForwards(t *testing.T) {
	var sessions []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Ahto-Session") != "good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		sessions = append(sessions, r.Header.Get("Mcp-Session-Id"))
		b, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(string(b), "notifications/"):
			w.WriteHeader(http.StatusAccepted)
		case strings.Contains(string(b), `"initialize"`):
			w.Header().Set("Mcp-Session-Id", "S1")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte("{\"jsonrpc\":\"2.0\",\"id\":1,\n \"result\":{}}"))
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"ok\":true}}\n\n"))
		}
	}))
	defer srv.Close()
	var calls atomic.Int32
	p, err := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) {
		if calls.Add(1) == 1 {
			return map[string]string{"Ahto-Session": "stale"}, nil
		}
		return map[string]string{"Ahto-Session": "good"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	in := `{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	var out bytes.Buffer
	if err := p.serve(t.Context(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	want := `{"jsonrpc":"2.0","id":1,"result":{}}` + "\n" + `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}` + "\n"
	if out.String() != want {
		t.Errorf("output:\n%s\nwant:\n%s", out.String(), want)
	}
	if calls.Load() != 2 || strings.Join(sessions, ",") != ",S1,S1" {
		t.Errorf("header makes %d, session ids %v", calls.Load(), sessions)
	}

	// A gateway that is gone: initialize is answered by the proxy, a request gets an error reply
	// after its wait, a notification none.
	srv.Close()
	out.Reset()
	dead, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) { return nil, nil })
	dead.wait = 300 * time.Millisecond
	if err := dead.serve(t.Context(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out.String(), `"error"`); n != 1 || !strings.Contains(out.String(), `"id":2`) || !strings.Contains(out.String(), `"listChanged":true`) {
		t.Errorf("error replies:\n%s", out.String())
	}
	if _, err := newMCPProxy("ftp://x", nil); err == nil {
		t.Error("a bad --url was accepted")
	}
}

// A line that is not JSON, or is too long, is answered with an error whose id is null, and
// the lines after it are still read.
func TestMCPProxyBadLines(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":9,"result":{}}`)
	}))
	defer srv.Close()
	p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) { return nil, nil })
	old := maxProxyLine
	maxProxyLine = 64
	defer func() { maxProxyLine = old }()
	in := "not json\n" + `{"jsonrpc":"2.0","id":1,"method":"` + strings.Repeat("x", 5000) + `"}` + "\n" +
		`{"jsonrpc":"2.0","id":9,"method":"ping"}` + "\n"
	var out bytes.Buffer
	if err := p.serve(t.Context(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], `"id":null`) || !strings.Contains(lines[0], "-32700") ||
		!strings.Contains(lines[1], `"id":null`) || !strings.Contains(lines[1], "-32600") || !strings.Contains(lines[2], `"result"`) {
		t.Errorf("output:\n%s", out.String())
	}
	if calls.Load() != 1 {
		t.Errorf("the gateway got %d calls, want 1", calls.Load())
	}
}

// A line that is valid JSON but not an object is answered with -32600 and id null by the
// proxy itself, never sent to the gateway, and the lines after it are still read.
// A JSON-RPC batch, a non-empty array of objects, goes to the gateway as it did before.
func TestMCPProxyForwardsBatch(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		_, _ = io.WriteString(w, `[{"jsonrpc":"2.0","id":5,"result":{}}]`)
	}))
	defer srv.Close()
	p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) { return nil, nil })
	in := `[{"jsonrpc":"2.0","id":5,"method":"tools/list"}]` + "\n"
	var out bytes.Buffer
	if err := p.serve(t.Context(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `"tools/list"`) || strings.Contains(out.String(), "-32600") {
		t.Errorf("gateway got %q, answer %s", got, out.String())
	}
}

func TestMCPProxyNonObjectLines(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":9,"result":{}}`)
	}))
	defer srv.Close()
	p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) { return nil, nil })
	in := "5\n[]\n\"x\"\nnull\ntrue\n[1,2]\n[{\"id\":1},3]\n" + `{"jsonrpc":"2.0","id":9,"method":"ping"}` + "\n"
	var out bytes.Buffer
	if err := p.serve(t.Context(), strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 8 {
		t.Fatalf("output:\n%s", out.String())
	}
	for _, l := range lines[:7] {
		if !strings.Contains(l, `"id":null`) || !strings.Contains(l, "-32600") {
			t.Errorf("answer %s", l)
		}
	}
	if !strings.Contains(lines[7], `"result"`) || calls.Load() != 1 {
		t.Errorf("last %s, gateway calls %d", lines[7], calls.Load())
	}
}

// A --url with no port is dialed on the scheme's default port, as setup writes it: the
// headers are made for 127.0.0.1:80, not the bare host.
func TestMCPProxyDialsDefaultPort(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var asked []string
	old := proxyHeaders
	proxyHeaders = func(_ context.Context, _ Settings, addr string, _ *identity.AgentGrants) (map[string]string, error) {
		asked = append(asked, addr)
		return map[string]string{}, nil
	}
	t.Cleanup(func() { proxyHeaders = old })
	for url, want := range map[string]string{
		"http://127.0.0.1/mcp":      "127.0.0.1:80",
		"https://127.0.0.1/mcp":     "127.0.0.1:443",
		"http://127.0.0.1:8088/mcp": "127.0.0.1:8088",
		"http://[::1]/mcp":          "[::1]:80",
	} {
		asked = nil
		var in, out bytes.Buffer
		in.WriteString(`{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n")
		cmd := MCPProxyCommand()
		cmd.Reader, cmd.Writer = &in, &out
		if err := cmd.Run(t.Context(), []string{"mcp-proxy", "--url", url}); err != nil {
			t.Fatal(err)
		}
		if len(asked) == 0 || asked[0] != want {
			t.Errorf("--url %s: headers asked for %v, want %s", url, asked, want)
		}
	}
}

// The proxy forwards to the address it is given as written, so a ?tools=core+task on --url
// reaches the gateway with its plus (the stdio path lists a group the same way HTTP does).
func TestMCPProxyKeepsTheToolsQuery(t *testing.T) {
	var raw string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw = r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	defer srv.Close()
	p, err := newMCPProxy(srv.URL+"/mcp?tools=core+task", func(context.Context) (map[string]string, error) { return nil, nil })
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := p.serve(t.Context(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	if raw != "tools=core+task" {
		t.Errorf("the gateway got the query %q", raw)
	}
}

// refusingGateway answers a call with the unauthenticated tool result (HTTP 200, isError)
// for every session but those in ok, and counts the calls.
func refusingGateway(t *testing.T, ok ...string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if !slices.Contains(ok, r.Header.Get("Ahto-Session")) {
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"isError":true,"content":[{"type":"text","text":"{\"status\":401,\"code\":\"unauthenticated\",\"message\":\"sign in first\"}"}]}}`))
			return
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

const proxyCall = `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"source_list_repositories"}}` + "\n"

// A session the gateway no longer knows is refused with a 200 tool result; the proxy fetches
// fresh headers and repeats the call once, so a long-lived proxy signs in again.
func TestMCPProxySignsInAgainOnUnauthenticatedResult(t *testing.T) {
	srv, calls := refusingGateway(t, "new")
	var makes atomic.Int32
	p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) {
		if makes.Add(1) == 1 {
			return map[string]string{"Ahto-Session": "old"}, nil
		}
		return map[string]string{"Ahto-Session": "new"}, nil
	})
	var out bytes.Buffer
	if err := p.serve(t.Context(), strings.NewReader(proxyCall), &out); err != nil {
		t.Fatal(err)
	}
	if want := `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}` + "\n"; out.String() != want {
		t.Errorf("output %q, want %q", out.String(), want)
	}
	if calls.Load() != 2 || makes.Load() != 2 {
		t.Errorf("gateway calls %d, header makes %d; want 2 and 2", calls.Load(), makes.Load())
	}
}

// A new session that is refused too, or fresh headers that carry the same session, end
// after at most one repeat with the gateway's own answer: no loop.
func TestMCPProxyUnauthenticatedResultRetriesOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		second    string
		wantCalls int32
	}{
		"new session refused too": {"new", 2},
		"same session":            {"old", 1},
	} {
		t.Run(name, func(t *testing.T) {
			srv, calls := refusingGateway(t)
			var makes atomic.Int32
			p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) {
				if makes.Add(1) == 1 {
					return map[string]string{"Ahto-Session": "old"}, nil
				}
				return map[string]string{"Ahto-Session": tc.second}, nil
			})
			var out bytes.Buffer
			if err := p.serve(t.Context(), strings.NewReader(proxyCall), &out); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "sign in first") || strings.Count(out.String(), "\n") != 1 {
				t.Errorf("output %q, want the one refusal", out.String())
			}
			if calls.Load() != tc.wantCalls || makes.Load() != 2 {
				t.Errorf("gateway calls %d (want %d), header makes %d (want 2)", calls.Load(), tc.wantCalls, makes.Load())
			}
		})
	}
}

// A good session outlives one refusal whose new sign-in fails (a program too old for the gateway,
// a key that is not there), and a restart of the gateway: the next call goes through with it.
func TestMCPProxyKeepsAGoodSession(t *testing.T) {
	const answer = `{"jsonrpc":"2.0","id":2,"result":{"ok":true}}`
	for name, once := range map[string]func(w http.ResponseWriter){
		"refused": func(w http.ResponseWriter) { w.WriteHeader(http.StatusForbidden) },
		"refused in the answer": func(w http.ResponseWriter) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":2,"result":{"isError":true,"content":[{"type":"text","text":"{\"code\":\"unauthenticated\"}"}]}}`))
		},
		"restarted": func(w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) },
	} {
		t.Run(name, func(t *testing.T) {
			var calls, makes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case calls.Add(1) == 1:
					once(w)
				case r.Header.Get("Ahto-Session") != "good":
					w.WriteHeader(http.StatusUnauthorized)
				default:
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(answer))
				}
			}))
			defer srv.Close()
			p, _ := newMCPProxy(srv.URL, func(context.Context) (map[string]string, error) {
				if makes.Add(1) == 1 {
					return map[string]string{"Ahto-Session": "good"}, nil
				}
				return nil, errors.New("this program cannot sign in")
			})
			p.policy.Sleep = func(time.Duration) {}
			var out bytes.Buffer
			if err := p.serve(t.Context(), strings.NewReader(proxyCall+proxyCall), &out); err != nil {
				t.Fatal(err)
			}
			if lines := strings.Split(strings.TrimSpace(out.String()), "\n"); len(lines) != 2 || lines[1] != answer {
				t.Errorf("answers\n%s\nwant the second to be %s", out.String(), answer)
			}
		})
	}
}
