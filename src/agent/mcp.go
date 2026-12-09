package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/procgroup"
	"github.com/inorbithr/ahto/src/internal/redirect"
	"github.com/inorbithr/ahto/src/safego"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// maxToolName is the longest function name the OpenAI-style chat APIs take.
const maxToolName = 64

// toolbox holds the MCP sessions of one chat run and the tools they offer. Each run opens
// its own sessions, so a stdio server never outlives the run that started it.
type toolbox struct {
	sessions []*mcp.ClientSession
	tools    []tool
	byName   map[string]tool
}

// tool is one MCP tool, under the name the model sees: <server>__<tool>.
type tool struct {
	name, server, remote, desc string
	schema                     json.RawMessage
	session                    *mcp.ClientSession
}

// headerTransport adds an MCP server's headers (often its token) to every request.
type headerTransport struct {
	headers map[string]string
	next    http.RoundTripper
}

func (h headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if len(h.headers) > 0 {
		req = req.Clone(req.Context())
		for k, v := range h.headers {
			req.Header.Set(k, v)
		}
	}
	return h.next.RoundTrip(req)
}

// openTools connects to every server and lists its tools. A server that cannot be
// reached fails the run: an agent silently missing its tools would answer worse
// without saying why. It answers when ctx ends: the MCP SDK sends notifications/cancelled
// (and a DELETE on close) to a server that never answers and waits up to 5 s for each
// (notifyCancellationTimeout, closeDeleteTimeout), so the connect runs on its own
// goroutine and is closed there, bounded by the SDK's own wait, once it returns.
func openTools(ctx context.Context, servers map[string]MCPServer, version string) (*toolbox, error) {
	type opened struct {
		tb  *toolbox
		err error
	}
	done := make(chan opened, 1)
	safego.Go("agent: open mcp tools", func() {
		tb, err := connectTools(ctx, servers, version)
		done <- opened{tb, err}
	})
	select {
	case o := <-done:
		return o.tb, o.err
	case <-ctx.Done():
		safego.Go("agent: close late mcp tools", func() {
			if o := <-done; o.tb != nil {
				_ = o.tb.Close()
			}
		})
		return nil, fmt.Errorf("agent: mcp servers %s: %w", strings.Join(sortedKeys(servers), ", "), context.Cause(ctx))
	}
}

// connectTools is openTools without the bound on the SDK's own cancel and close waits.
func connectTools(ctx context.Context, servers map[string]MCPServer, version string) (*toolbox, error) {
	tb := &toolbox{byName: map[string]tool{}}
	client := mcp.NewClient(&mcp.Implementation{Name: "ahto-agent", Version: version}, nil)
	for _, n := range sortedKeys(servers) {
		s := servers[n]
		var t mcp.Transport
		if s.URL != "" {
			t = &mcp.StreamableClientTransport{Endpoint: s.URL, HTTPClient: redirect.Policy{}.Client(&http.Client{Timeout: 2 * time.Minute,
				Transport: headerTransport{headers: s.Headers, next: http.DefaultTransport}})}
		} else {
			cmd := exec.CommandContext(ctx, s.Command[0], s.Command[1:]...) //nolint:gosec // G204: the operator names the MCP server command in the config
			cmd.Env = childEnv(nil, s.Env)
			procgroup.Kill(cmd)
			t = &mcp.CommandTransport{Command: cmd}
		}
		cs, err := client.Connect(ctx, t, nil)
		if err != nil {
			_ = tb.Close()
			return nil, fmt.Errorf("agent: mcp server %s: %w", n, err)
		}
		tb.sessions = append(tb.sessions, cs)
		for mt, err := range cs.Tools(ctx, nil) {
			if err != nil {
				_ = tb.Close()
				return nil, fmt.Errorf("agent: mcp server %s: listing tools: %w", n, err)
			}
			schema, _ := json.Marshal(mt.InputSchema)
			if len(schema) == 0 || string(schema) == "null" {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			tb.add(tool{name: toolName(n, mt.Name), server: n, remote: mt.Name, desc: mt.Description, schema: schema, session: cs})
		}
	}
	return tb, nil
}

func (tb *toolbox) add(t tool) {
	base := t.name
	for i := 2; ; i++ {
		if _, taken := tb.byName[t.name]; !taken {
			break
		}
		suffix := fmt.Sprintf("_%d", i)
		t.name = base[:min(len(base), maxToolName-len(suffix))] + suffix
	}
	tb.byName[t.name] = t
	tb.tools = append(tb.tools, t)
}

// bareChar reports whether c is an ASCII letter, a digit, '_' or '-': what a chat API takes
// in a tool name and TOML takes in a bare key.
func bareChar(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-'
}

// toolName is <server>__<tool> with every character a chat API refuses made '_', cut to
// the length it takes.
func toolName(server, name string) string {
	s := []byte(server + "__" + name)
	for i, c := range s {
		if !bareChar(rune(c)) {
			s[i] = '_'
		}
	}
	return string(s[:min(len(s), maxToolName)])
}

// call runs a tool. A tool that fails answers with IsError; only a broken session is
// an error, and even that goes back to the model as the tool's answer.
func (tb *toolbox) call(ctx context.Context, name string, args json.RawMessage) (string, bool) {
	t, ok := tb.byName[name]
	if !ok {
		return fmt.Sprintf("no tool named %q", name), true
	}
	var in map[string]any
	if len(args) > 0 && string(args) != "null" {
		if err := json.Unmarshal(args, &in); err != nil {
			return "the arguments are not a JSON object: " + err.Error(), true
		}
	}
	res, err := t.session.CallTool(ctx, &mcp.CallToolParams{Name: t.remote, Arguments: in})
	if err != nil {
		return err.Error(), true
	}
	return toolText(res), res.IsError
}

// toolText is what the model reads of a tool's answer: its text, or else its JSON.
func toolText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
			continue
		}
		if b, err := json.Marshal(c); err == nil {
			parts = append(parts, string(b))
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			parts = append(parts, string(b))
		}
	}
	return strings.Join(parts, "\n")
}

// Close ends every session; a stdio server's process stops with it.
func (tb *toolbox) Close() error {
	var errs []error
	for _, cs := range tb.sessions {
		errs = append(errs, cs.Close())
	}
	return errors.Join(errs...)
}
