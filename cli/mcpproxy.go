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
	"os/signal"
	"strings"
	"syscall"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/protocol"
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
			"--grants picks its rights (a preset or a list of grant names, see ahto mcp-headers).\n" +
			"It stays connected through a gateway restart: it signs in again and redials with backoff when the\n" +
			"gateway refuses its session (401, 403, 404, an unauthenticated tool result) or does not answer, and\n" +
			"a call waits up to 20 s for the gateway before it gets one JSON-RPC error. Started while the gateway\n" +
			"is down it answers initialize itself and tools/list from the last list it saw (kept in the data\n" +
			"folder, no secret in it), and sends notifications/tools/list_changed when the tools differ later.\n" +
			"--headers-helper runs a command that prints the headers (JSON), at start and on every sign-in again,\n" +
			"for a gateway in a container whose keys this machine does not hold; the headers stay in memory.\n" +
			"With --url at a gateway joined by `ahto identity join` (its key is in the config folder) it uses the\n" +
			"session kept there and signs in again with that key when the gateway ends it; no secret is typed.",
		Flags: []ucli.Flag{
			&ucli.StringFlag{Name: "url", Usage: "the gateway's MCP endpoint, with ?tools= if it has one (default: http://<--listen or protocol.listen>/mcp)"},
			listenFlag,
			memberFlag,
			grantsFlag,
			&ucli.StringFlag{Name: "headers-helper", Usage: "a command that prints the headers as one JSON object (for example \"docker exec -u ahto ahto ahto mcp-headers --listen 127.0.0.1:8088\"), run at start and on every sign-in again, instead of signing in here. Split into words, quotes allowed, run without a shell"},
			&ucli.StringFlag{Name: "client", Usage: "a label for this proxy (one per agent pane): shown in --status-file and sent as the User-Agent, which the gateway's call log shows"},
			&ucli.StringFlag{Name: "status-file", Usage: "write {url, state (up, down, signing-in), since, why, last_ok, pid, client} here, rewritten on every change and removed at exit"},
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
				// Read again for each sign-in: a network founded after this proxy started is in them,
				// and its key is the one that signs in. Settings that do not load leave the last ones.
				if now, ok, err := reloadSettings(ctx); ok && err == nil {
					cfg = now
				}
				return proxyHeaders(ctx, cfg, addr, agent)
			}
			// A gateway joined with `ahto identity join` has its session kept in the config folder.
			if rawURL := cmd.String("url"); rawURL != "" && agent == nil {
				base, file, err := remoteSessionOf(rawURL)
				if err != nil {
					return err
				}
				if file == "" && !protocol.LoopbackAddr(addr) && cmd.String("headers-helper") == "" {
					return errNoKeyFor(base) // this machine's own key signs in on loopback only
				}
				if file != "" {
					p.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
					p.headers = func(ctx context.Context) (map[string]string, error) { return remoteHeaders(ctx, base, file) }
				}
			}
			helper := cmd.String("headers-helper")
			if helper != "" {
				argv, err := splitCommand(helper)
				if err != nil {
					return fmt.Errorf("--headers-helper: %w", err)
				}
				p.headers = helperHeaders(asGatewayUserArgs(argv))
			}
			role := ""
			if agent != nil {
				role = agent.Key
			}
			p.setup(cmd.String("client"), cmd.String("status-file"), helper, role)
			defer p.removeStatus()
			sig, done := make(chan os.Signal, 1), make(chan struct{})
			signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
			defer func() { signal.Stop(sig); close(done) }()
			go func() { // stdin may hold the read: on a signal leave no status file behind
				select {
				case <-sig:
					p.removeStatus()
					os.Exit(1)
				case <-done:
				}
			}()
			// Say at start, on stderr, when this proxy cannot sign in, with what to run, so a
			// "sign in first" on every call has a reason beside it.
			if err := p.signIn(ctx); err != nil {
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
	session string            // the gateway's Mcp-Session-Id, once it gave one
	hdr     map[string]string // in memory only: never written to a file, an argument or a log
	relayState
}

func newMCPProxy(mcpURL string, headers func(context.Context) (map[string]string, error)) (*mcpProxy, error) {
	u, err := url.Parse(mcpURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("--url %q is not an http(s) address", mcpURL)
	}
	p := &mcpProxy{url: mcpURL, headers: headers, client: &http.Client{}}
	p.init(u.Host)
	return p, nil
}

// maxProxyLine is the longest message the proxy reads from the agent.
var maxProxyLine = 64 << 20

// serve sends each line of in to the gateway and writes what comes back to out, until in
// ends. A line that is not JSON, is JSON but not an object or a batch of objects, or is longer than maxProxyLine, is
// answered with a JSON-RPC error (id null) and the next line is read.
func (p *mcpProxy) serve(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer func() { cancel(); p.wg.Wait() }() // the recovery goroutine ends before serve does
	out = &lockedWriter{mu: &p.outMu, w: out}
	p.out = out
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

// exchange posts one message. A refusal (401, 403, 404, which is also what a session the
// gateway does not know gets) is tried once more with fresh headers and a new session,
// since the kept session may have ended.
//
// A gateway that no longer knows the session (it was ended, or the gateway was swapped)
// answers a call with an unauthenticated tool result, HTTP 200, which no status check sees.
// That is refused the same way, but the call is repeated only when fresh headers carry a
// new session: the gateway refused it before it ran, and the same headers would be refused
// again. At most one repeat per call.
//
// The headers stay in use until there are new ones: one refusal, or a sign-in that fails, must
// not cost a session the gateway still knows.
func (p *mcpProxy) exchange(ctx context.Context, msg []byte, out io.Writer) error {
	var old map[string]string // the headers the refused answer was made under
	var heldMsg []byte
	refused := false // the headers in use were refused in this call
	for try := 0; ; try++ {
		if p.hdr == nil || refused {
			if err := p.signIn(ctx); err != nil {
				return err
			}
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
		req.Header["User-Agent"] = p.userAgent // one slice for every call: the transport only reads it
		resp, err := p.client.Do(req)
		if err != nil {
			return httpDown(req.URL.Host, err)
		}
		if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable {
			_ = resp.Body.Close()
			// 503: a proxy in front of a gateway that is not there (yet), not delivered. 502: the
			// proxy may have passed the call on and lost the answer, so it may have run (no
			// Idempotency-Key here to make a repeat safe).
			return &gatewayDown{err: fmt.Errorf("the gateway at %s answered %s", req.URL.Host, resp.Status), why: resp.Status, sent: resp.StatusCode == http.StatusBadGateway}
		}
		p.markUp()
		if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound) && try == 0 {
			_ = resp.Body.Close()
			refused, p.session = true, ""
			continue
		}
		held, err := p.relay(resp, out, try == 0)
		_ = resp.Body.Close()
		if held == nil || err != nil {
			return err
		}
		heldMsg, old, refused, p.session = held, p.hdr, true, ""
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

// gatewayAnswer is the gateway's own non-2xx answer to a call, typed so a caller tells a
// refusal (401, 403) from a failure to reach it.
type gatewayAnswer struct {
	status int
	text   string
}

func (a *gatewayAnswer) Error() string { return a.text }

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
		return nil, &gatewayAnswer{status: resp.StatusCode, text: fmt.Sprintf("the gateway answered %s: %s", resp.Status, strings.TrimSpace(string(b)))}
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
		if err := sc.Err(); err != nil && !wrote {
			return nil, httpDown(resp.Request.URL.Host, err)
		}
		return nil, sc.Err()
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, httpDown(resp.Request.URL.Host, err)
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
