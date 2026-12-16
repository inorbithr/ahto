package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"strings"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
)

// MCPProxyCommand is `ahto mcp-proxy`: an MCP server on stdio that forwards every message
// to the gateway's MCP endpoint with the headers ahto mcp-headers makes. It is for the agents
// that cannot run a command for headers (Codex, Cursor, VS Code, Gemini CLI, Grok Build) but
// all start a stdio server. atlas/adr/0062.
func MCPProxyCommand() *ucli.Command {
	return &ucli.Command{
		Name:     "mcp-proxy",
		Usage:    "an MCP server on stdio that forwards to the gateway, signed in",
		Category: "Gateway",
		Description: "Reads MCP messages (JSON, one per line) from stdin, sends each to the gateway's MCP endpoint\n" +
			"at --url with the headers ahto mcp-headers makes (the session with identity on, the write token\n" +
			"otherwise), and prints the answers on stdout. ahto setup writes it as the MCP server of an agent\n" +
			"that cannot run a command for headers. --member signs in with the agent credential (reads only);\n" +
			"--grants picks its rights (a preset or a list of grant names, see ahto mcp-headers).",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "url", Usage: "the gateway's MCP endpoint (default: http://<--listen or protocol.listen>/mcp)"},
			listenFlag,
			memberFlag,
			grantsFlag,
		},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			u := cmd.String("url")
			if u == "" {
				u = "http://" + gatewayTarget(cfg, cmd) + "/mcp"
			}
			p, err := newMCPProxy(u, nil)
			if err != nil {
				return err
			}
			addr, err := urlDialAddr(u)
			if err != nil {
				return fmt.Errorf("--url %w", err)
			}
			agent, err := agentGrantsOf(cmd)
			if err != nil {
				return err
			}
			p.headers = func(ctx context.Context) (map[string]string, error) {
				return proxyHeaders(ctx, cfg, addr, agent)
			}
			// Say at start, on stderr, when this proxy cannot sign in, with what to run, so a
			// "sign in first" on every call has a reason beside it.
			if _, err := p.headers(ctx); err != nil {
				w := cmd.Root().ErrWriter
				if w == nil {
					w = os.Stderr
				}
				_, _ = fmt.Fprintf(w, "ahto mcp-proxy: %v\n", err)
			}
			return p.serve(ctx, cmd.Root().Reader, cmd.Root().Writer)
		},
	}
}

// proxyHeaders makes the headers for the gateway at addr; a test replaces it.
var proxyHeaders = mcpHeaders

type mcpProxy struct {
	url     string
	headers func(context.Context) (map[string]string, error)
	client  *http.Client
	session string // the gateway's Mcp-Session-Id, once it gave one
	hdr     map[string]string
}

func newMCPProxy(mcpURL string, headers func(context.Context) (map[string]string, error)) (*mcpProxy, error) {
	u, err := url.Parse(mcpURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("--url %q is not an http(s) address", mcpURL)
	}
	return &mcpProxy{url: mcpURL, headers: headers, client: &http.Client{}}, nil
}

// maxProxyLine is the longest message the proxy reads from the agent.
var maxProxyLine = 64 << 20

// serve sends each line of in to the gateway and writes what comes back to out, until in
// ends. A line that is not JSON, is JSON but not an object or a batch of objects, or is longer than maxProxyLine, is
// answered with a JSON-RPC error (id null) and the next line is read.
func (p *mcpProxy) serve(ctx context.Context, in io.Reader, out io.Writer) error {
	r := bufio.NewReaderSize(in, 1<<20)
	for {
		line, tooLong, err := readLine(r, maxProxyLine)
		switch {
		case tooLong:
			writeNullError(out, -32600, fmt.Sprintf("the message is longer than %d bytes", maxProxyLine))
		case len(bytes.TrimSpace(line)) == 0:
		case !json.Valid(line):
			writeNullError(out, -32700, "parse error: the line is not JSON")
		case !isJSONObject(line):
			writeNullError(out, -32600, "invalid request: the message is not a JSON object")
		default:
			line = bytes.TrimSpace(line)
			if ferr := p.forward(ctx, line, out); ferr != nil {
				if reply := rpcError(line, ferr); reply != nil {
					_, _ = out.Write(append(reply, '\n'))
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// isJSONObject says whether the valid JSON in line is a request the gateway can take: an
// object, or a JSON-RPC batch, a non-empty array of objects. 5, "x", null, [] and [1] are not.
// An object is told by its first byte, with no second parse.
func isJSONObject(line []byte) bool {
	line = bytes.TrimSpace(line)
	switch {
	case bytes.HasPrefix(line, []byte("{")):
		return true
	case !bytes.HasPrefix(line, []byte("[")):
		return false
	}
	var batch []json.RawMessage
	if json.Unmarshal(line, &batch) != nil || len(batch) == 0 {
		return false
	}
	for _, m := range batch {
		if !bytes.HasPrefix(bytes.TrimSpace(m), []byte("{")) {
			return false
		}
	}
	return true
}

// readLine reads one line of at most max bytes. A longer line is read to its end and
// dropped, and tooLong says so. err is io.EOF after the last line (which may come with data).
func readLine(r *bufio.Reader, max int) (line []byte, tooLong bool, err error) {
	for {
		part, perr := r.ReadSlice('\n')
		if !tooLong {
			if len(line)+len(part) > max {
				tooLong, line = true, nil
			} else {
				line = append(line, part...)
			}
		}
		if errors.Is(perr, bufio.ErrBufferFull) {
			continue
		}
		return line, tooLong, perr
	}
}

// writeNullError answers a message that has no readable id.
func writeNullError(out io.Writer, code int, msg string) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": code, "message": msg}})
	_, _ = out.Write(append(b, '\n'))
}

// forward posts one message. A refusal (401, 403) is tried once more with fresh headers,
// since the kept session may have ended.
//
// A gateway that no longer knows the session (it was ended, or the gateway was swapped)
// answers a call with an unauthenticated tool result, HTTP 200, which no status check sees.
// That is refused the same way, but the call is repeated only when fresh headers carry a
// new session: the gateway refused it before it ran, and the same headers would be refused
// again. At most one repeat per call.
func (p *mcpProxy) forward(ctx context.Context, msg []byte, out io.Writer) error {
	var old map[string]string // the headers the refused answer was made under
	var heldMsg []byte
	for try := 0; ; try++ {
		if p.hdr == nil {
			h, err := p.headers(ctx)
			if err != nil {
				return err
			}
			p.hdr = h
		}
		if heldMsg != nil && maps.Equal(old, p.hdr) {
			// the same session again: nothing to repeat, the refusal is the answer
			_, err := out.Write(append(heldMsg, '\n'))
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(msg))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		for k, v := range p.hdr {
			req.Header.Set(k, v)
		}
		if p.session != "" {
			req.Header.Set("Mcp-Session-Id", p.session)
		}
		resp, err := p.client.Do(req)
		if err != nil {
			return dialFailed(req.URL.Host, err)
		}
		if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && try == 0 {
			_ = resp.Body.Close()
			p.hdr = nil
			continue
		}
		refused, err := p.relay(resp, out, try == 0)
		_ = resp.Body.Close()
		if refused == nil || err != nil {
			return err
		}
		heldMsg, old, p.hdr = refused, p.hdr, nil
	}
}

// unauthenticatedResult says whether msg is a tool result the gateway refused as
// unauthenticated (protocol.toolError: isError, with the problem as text).
func unauthenticatedResult(msg []byte) bool {
	if !bytes.Contains(msg, []byte(`"isError":true`)) || !bytes.Contains(msg, []byte(`unauthenticated`)) {
		return false
	}
	var m struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if json.Unmarshal(msg, &m) != nil || !m.Result.IsError {
		return false
	}
	for _, c := range m.Result.Content {
		var pr struct {
			Code string `json:"code"`
		}
		if json.Unmarshal([]byte(c.Text), &pr) == nil && pr.Code == "unauthenticated" {
			return true
		}
	}
	return false
}

// relay writes the gateway's answer to out. With hold set, a first answer that is an
// unauthenticated tool result is not written but returned, for forward to decide.
func (p *mcpProxy) relay(resp *http.Response, out io.Writer, hold bool) ([]byte, error) {
	if s := resp.Header.Get("Mcp-Session-Id"); s != "" {
		p.session = s
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("the gateway answered %s: %s", resp.Status, strings.TrimSpace(string(b)))
	}
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
		wrote := false
		for sc.Scan() {
			if d, ok := strings.CutPrefix(sc.Text(), "data:"); ok {
				if d = strings.TrimSpace(d); d != "" {
					if hold && !wrote && unauthenticatedResult([]byte(d)) {
						return []byte(d), nil
					}
					wrote = true
					if _, err := io.WriteString(out, d+"\n"); err != nil {
						return nil, err
					}
				}
			}
		}
		return nil, sc.Err()
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var c bytes.Buffer
	if json.Compact(&c, b) != nil {
		return nil, fmt.Errorf("the gateway answered something that is not JSON")
	}
	if hold && unauthenticatedResult(c.Bytes()) {
		return c.Bytes(), nil
	}
	_, err = out.Write(append(c.Bytes(), '\n'))
	return nil, err
}

// rpcError is the JSON-RPC error that answers msg with err, or nil for a notification.
func rpcError(msg []byte, err error) []byte {
	var m struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(msg, &m) != nil || len(m.ID) == 0 {
		return nil
	}
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": m.ID, "error": map[string]any{"code": -32000, "message": err.Error()}})
	return b
}
