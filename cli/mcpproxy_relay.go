package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/lake/lakedir"
	"github.com/inorbithr/ahto/src/retry"
)

// What keeps `ahto mcp-proxy` connected through a gateway restart (issue 1726, atlas/adr/0062):
// the proxy's state, its status file, the wait for a gateway that is down, and the answers it
// gives itself while the gateway is away. The relay of one message is in mcpproxy.go.

// The states the status file and the error text name.
const (
	stateUp        = "up"
	stateDown      = "down"
	stateSigningIn = "signing-in"
)

const (
	// callWait is how long a call waits for a gateway that is down before it gets an error.
	callWait = 20 * time.Second
	// callAttempts is the retry budget of one call. Its pauses (retry.Base doubling to retry.Max)
	// add up to about callWait, so the wait is the tighter of the two.
	callAttempts = 10
	// recoverBudget is how long a proxy that answered from its cache keeps trying to reach the
	// gateway in the background, to tell the agent the tools changed.
	recoverBudget = 10 * time.Minute
	// helperTimeout is the longest a --headers-helper may run.
	helperTimeout = 30 * time.Second
)

// relayState is what mcpProxy adds to relay a message through a restart. mu is held for a
// whole call, so the recovery goroutine and a call never use the session together.
type relayState struct {
	mu     sync.Mutex
	outMu  sync.Mutex // one line at a time on stdout: a call's answer, an error, a notification
	out    io.Writer
	wg     sync.WaitGroup
	now    func() time.Time
	wait   time.Duration
	policy retry.Policy

	host      string
	userAgent []string
	label     string
	cacheFile string // the last good tools/list result, "" when there is no data dir

	state      string
	why        string
	since      time.Time
	lastOK     time.Time
	servedFrom bool // tools/list was answered from the cache, so the agent may hold an old list
	watching   bool // the recovery goroutine runs

	statusFile string
}

func (r *relayState) init(host string) {
	r.host = host
	r.now = time.Now
	r.wait = callWait
	r.policy = retry.Policy{Attempts: callAttempts, Jitter: true}
	r.userAgent = []string{"ahto-mcp-proxy"}
	r.state, r.since = stateSigningIn, r.now()
}

// setup names this proxy: the label the gateway's call log and the status show, the status
// file ("" for none) and the cache of the tool list, keyed by what makes a list differ.
func (p *mcpProxy) setup(client, statusFile, helper, role string) {
	if client = cleanLabel(client); client != "" {
		p.label = client
		p.userAgent = []string{"ahto-mcp-proxy/" + client}
	}
	p.statusFile = statusFile
	sum := sha256.Sum256([]byte(p.url + "\x00" + helper + "\x00" + role))
	p.cacheFile = lakedir.MCPProxyCache(hex.EncodeToString(sum[:8]))
	p.writeStatus()
}

// cleanLabel keeps a label to printable characters and 60 bytes.
func cleanLabel(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}

// signIn fetches the headers, and says so in the status while it does.
func (p *mcpProxy) signIn(ctx context.Context) error {
	p.setState(stateSigningIn, "")
	h, err := p.headers(ctx)
	if err != nil {
		p.setState(stateDown, errText(err))
		return err
	}
	p.hdr = h
	p.markUp()
	return nil
}

// errText is the short reason for the status: the gateway's, or the error as it reads.
func errText(err error) string {
	var d *gatewayDown
	if errors.As(err, &d) && d.why != "" {
		return d.why
	}
	return err.Error()
}

// markUp records an answer from the gateway. In the steady state it is one clock read.
func (p *mcpProxy) markUp() {
	p.lastOK = p.now()
	if p.state != stateUp {
		p.setState(stateUp, "")
	}
}

// setState changes the state and rewrites the status file when something changed.
func (p *mcpProxy) setState(state, why string) {
	if state == p.state && why == p.why {
		return
	}
	if state != p.state {
		p.since = p.now()
	}
	p.state, p.why = state, why
	p.writeStatus()
}

type proxyStatus struct {
	URL    string     `json:"url"`
	State  string     `json:"state"`
	Since  time.Time  `json:"since"`
	Why    string     `json:"why"`
	LastOK *time.Time `json:"last_ok"`
	PID    int        `json:"pid"`
	Client string     `json:"client,omitempty"`
}

// writeStatus replaces the status file. It holds the state, never a header.
func (p *mcpProxy) writeStatus() {
	if p.statusFile == "" {
		return
	}
	u, _ := url.Parse(p.url)
	st := proxyStatus{URL: u.Redacted(), State: p.state, Since: p.since, Why: p.why, PID: os.Getpid(), Client: p.label}
	if !p.lastOK.IsZero() {
		st.LastOK = &p.lastOK
	}
	b, _ := json.Marshal(st)
	_ = lakedir.WriteAtomic(p.statusFile, append(b, '\n'))
}

func (p *mcpProxy) removeStatus() {
	if p.statusFile != "" {
		_ = os.Remove(p.statusFile)
	}
}

// httpDown is a gateway that did not answer an HTTP call. A refused connection never carried
// the call (sent false); any other failure may have come after it did.
func httpDown(host string, err error) *gatewayDown {
	var op *net.OpError
	dial := errors.As(err, &op) && op.Op == "dial"
	why := err.Error()
	if dial && op.Err != nil {
		why = "connection refused or unreachable: " + op.Err.Error()
	}
	return &gatewayDown{err: fmt.Errorf("the gateway at %s did not answer: %w", host, err), why: why, sent: !dial}
}

// forward relays one message. A gateway that does not answer is waited for, up to p.wait; a
// call that cannot wait (initialize, tools/list with a cache, a notification) is answered
// at once, as whileDown says.
func (p *mcpProxy) forward(ctx context.Context, msg []byte, out io.Writer) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	err := p.call(ctx, msg, out)
	if err != nil {
		var d *gatewayDown // declared here: it escapes, and the steady state allocates nothing for it
		if errors.As(err, &d) {
			return p.whileDown(ctx, msg, out, d)
		}
	}
	return err
}

// call is exchange that keeps a tools/list answer as the last good list.
func (p *mcpProxy) call(ctx context.Context, msg []byte, out io.Writer) error {
	if len(msg) >= 4096 || !bytes.Contains(msg, []byte(`"tools/list"`)) || bytes.Contains(msg, []byte(`"cursor"`)) {
		return p.exchange(ctx, msg, out)
	}
	var list bytes.Buffer
	if err := p.exchange(ctx, msg, &list); err != nil {
		return err
	}
	return p.keepList(list.Bytes(), out)
}

// keepList writes the tools/list answer to out and keeps its result as the last good list.
func (p *mcpProxy) keepList(answer []byte, out io.Writer) error {
	if res := listResult(answer); res != nil {
		p.saveList(res)
		p.servedFrom = false
	}
	_, err := out.Write(answer)
	return err
}

// listResult is the result of a JSON-RPC answer, nil for an error answer.
func listResult(answer []byte) json.RawMessage {
	var m struct {
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(answer, &m) != nil || len(m.Result) == 0 || string(m.Result) == "null" {
		return nil
	}
	return m.Result
}

func (p *mcpProxy) saveList(res json.RawMessage) {
	if p.cacheFile != "" {
		_ = lakedir.WriteAtomic(p.cacheFile, res)
	}
}

func (p *mcpProxy) cachedList() json.RawMessage {
	if p.cacheFile == "" {
		return nil
	}
	b, err := lakedir.ReadRegular(p.cacheFile)
	if err != nil || !json.Valid(b) {
		return nil
	}
	return b
}

// head is the method and the id of a message, parsed only once the gateway has failed.
func head(msg []byte) (method string, id json.RawMessage, params json.RawMessage) {
	var m struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
		Params json.RawMessage `json:"params"`
	}
	_ = json.Unmarshal(msg, &m)
	return m.Method, m.ID, m.Params
}

// whileDown answers a message the gateway did not take. It is called with p.mu held.
func (p *mcpProxy) whileDown(ctx context.Context, msg []byte, out io.Writer, d *gatewayDown) error {
	p.setState(stateDown, errText(d))
	method, id, params := head(msg)
	if len(id) == 0 {
		return nil // a notification has no answer to wait for; the agent does not rely on it
	}
	switch method {
	case "initialize":
		// Started while the gateway is down: say what the proxy will do, tools that may change.
		ver := "2025-03-26"
		var pr struct {
			V string `json:"protocolVersion"`
		}
		if json.Unmarshal(params, &pr) == nil && pr.V != "" {
			ver = pr.V
		}
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": true}},
			"serverInfo":      map[string]any{"name": "ahto-mcp-proxy", "version": "0"},
		}})
		p.servedFrom = true
		p.watch(ctx)
		_, err := out.Write(append(b, '\n'))
		return err
	case "tools/list":
		if res := p.cachedList(); res != nil {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": res})
			p.servedFrom = true
			p.watch(ctx)
			_, err := out.Write(append(b, '\n'))
			return err
		}
	case "tools/call":
		if d.sent {
			return fmt.Errorf("the gateway at %s went away during the call, which may have run, so it was not repeated (%s)", p.host, p.downText())
		}
	}
	wctx, cancel := context.WithTimeout(ctx, p.wait)
	defer cancel()
	err := p.policy.Do(wctx, func() (bool, error) {
		p.session = "" // a new gateway does not know it; the sign-in it may, and refuses it if not
		err := p.call(wctx, msg, out)
		var dd *gatewayDown
		if err != nil && errors.As(err, &dd) {
			p.setState(stateDown, errText(dd))
			return !dd.sent || method != "tools/call", err
		}
		return false, err
	})
	var dd *gatewayDown
	switch {
	case err == nil:
		if p.servedFrom {
			_ = p.refreshTools(ctx) // a failure leaves servedFrom set: the recovery goroutine tries again
		}
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.As(err, &dd) || wctx.Err() != nil:
		return errors.New(p.downText())
	}
	return err
}

// downText is the one error a call gets after its wait: what is down, since when, and that
// the proxy goes on trying.
func (p *mcpProxy) downText() string {
	return fmt.Sprintf("the gateway at %s is down since %s (%s); ahto mcp-proxy keeps retrying, try again in a moment",
		p.host, p.since.UTC().Format(time.RFC3339), p.why)
}

// refreshTools asks the gateway for its tools, keeps them, and sends notifications/tools/list_changed
// when they differ from the list the agent was last given from the cache. p.mu is held.
func (p *mcpProxy) refreshTools(ctx context.Context) error {
	var b bytes.Buffer
	if err := p.exchange(ctx, []byte(`{"jsonrpc":"2.0","id":"ahto-proxy-tools","method":"tools/list"}`), &b); err != nil {
		return err
	}
	res := listResult(bytes.TrimSpace(b.Bytes()))
	if res == nil {
		return errors.New("the gateway gave no tool list")
	}
	var old, now bytes.Buffer
	same := json.Compact(&now, res) == nil && json.Compact(&old, p.cachedList()) == nil && bytes.Equal(old.Bytes(), now.Bytes())
	p.servedFrom = false
	p.saveList(res)
	if !same {
		_, _ = p.out.Write([]byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` + "\n"))
	}
	return nil
}

// watch starts, once, the goroutine that keeps trying the gateway after the proxy answered
// from its cache, so the agent hears when the tools changed even if it never asks again.
func (p *mcpProxy) watch(ctx context.Context) {
	if p.watching {
		return
	}
	p.watching = true
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		bctx, cancel := context.WithTimeout(ctx, recoverBudget)
		defer cancel()
		_ = retry.Policy{Attempts: 1 << 20, Jitter: true, Sleep: p.policy.Sleep}.Do(bctx, func() (bool, error) {
			p.mu.Lock()
			defer p.mu.Unlock()
			if !p.servedFrom {
				return false, nil // a call already brought the tools
			}
			p.session = "" // a new gateway does not know it; the sign-in it may, and refuses it if not
			err := p.refreshTools(bctx)
			var d *gatewayDown
			return err != nil && errors.As(err, &d), err
		})
		p.mu.Lock()
		p.watching = false
		p.mu.Unlock()
	}()
}

// lockedWriter writes one message at a time, so a notification from the recovery goroutine
// never lands inside an answer.
type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(b)
}

// helperHeaders makes the headers by running argv (a --headers-helper): it prints one JSON
// object of strings. The command runs with no shell and no stdin; what it prints is read
// into memory and what it writes to stderr is dropped, so a header is in no argument, file,
// log or error of this proxy. A helper that fails is a gateway that is not there (the
// container is being swapped), which a call waits for.
func helperHeaders(argv []string) func(context.Context) (map[string]string, error) {
	return func(ctx context.Context) (map[string]string, error) {
		ctx, cancel := context.WithTimeout(ctx, helperTimeout)
		defer cancel()
		c := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // the command the operator gave --headers-helper
		var out bytes.Buffer
		c.Stdout = &out
		c.WaitDelay = 2 * time.Second
		if err := c.Run(); err != nil {
			why := "the headers helper " + filepath.Base(argv[0]) + " failed"
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				why += fmt.Sprintf(" (exit %d)", ee.ExitCode())
			}
			return nil, &gatewayDown{err: errors.New(why), why: why}
		}
		var h map[string]string
		if json.Unmarshal(out.Bytes(), &h) != nil {
			return nil, errors.New("the headers helper did not print a JSON object of strings")
		}
		return h, nil
	}
}

// splitCommand splits a command line into words the way a shell would for plain words,
// single quotes, double quotes and backslashes, with no expansion: --headers-helper is
// run without a shell, so $VAR and ; are plain text.
func splitCommand(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	in, quote := false, rune(0)
	esc := false
	for _, r := range s {
		switch {
		case esc:
			cur.WriteRune(r)
			esc = false
		case r == '\\' && quote != '\'':
			esc, in = true, true
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 || esc {
		return nil, errors.New("an unclosed quote")
	}
	if in {
		words = append(words, cur.String())
	}
	if len(words) == 0 {
		return nil, errors.New("it is empty")
	}
	return words, nil
}
