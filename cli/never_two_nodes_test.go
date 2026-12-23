package cli

// The acceptance test of atlas/rfc/0062 with two real nodes. It builds the binary, starts
// node A and node B as two `ahto serve` processes on loopback, joins B to A's network with a
// real invite and asks A, as B's person, for a repository on never_share and for a shared one
// by every way out. Both nodes live under one temporary folder that the test removes.
//
//	TWO_NODE_NEVER_SHARE=1 go test -tags=duckdb_arrow -run '^TestNeverShareTwoNodes$' -v ./cli
//
// TWO_NODE_BREAK=1 leaves the repositories off the list: the test must then fail.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/p2p"
)

const tnNet = "studio"

type tnRepo struct {
	name, key, marker, id string
	private               bool
	dir, work             string // the folder git commits in; work is what gets pushed
	commits               []string
	oids                  []string // blob ids of the head
	task, art, blobArt    string
	blobSHA               string
}

// needles are the strings that only this repository holds.
func (r *tnRepo) needles() []string {
	out := []string{r.marker}
	for _, c := range r.commits {
		out = append(out, c, c[:12])
	}
	out = append(out, r.oids...)
	for _, id := range []string{r.task, r.art, r.blobArt, r.blobSHA} {
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}

type tnNode struct {
	root, cfg, addr string
	env             []string
	cmd             *exec.Cmd
	log             *tnBuf
	done            chan error
}

type tnBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *tnBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *tnBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// tnNextPage is an answer that says there is another page.
var tnNextPage = regexp.MustCompile(`"next_?[pP]age_?[tT]oken": ?"[^"]`)

type tnReq struct {
	way          string
	method, path string
	body         any
	stream       bool
	mcp          string // the MCP tool; body is its arguments
}

type tnCell struct {
	arrived map[string]bool // phase/role -> the normal repository arrived
	status  map[string]int  // phase/role -> last status of the normal request
	pstatus map[int]bool
	leaks   []string
	asked   int
	before  bool // the private repository arrived before it was listed
}

type tnRun struct {
	t       *testing.T
	ctx     context.Context
	bin     string
	a, b    *tnNode
	token   string
	admin   string // the session of A's owner, renewed at each start
	signAdm func() (string, error)
	broken  bool
	repos   []*tnRepo // normal-one, private-one, normal-local, private-local
	mu      sync.Mutex
	order   []string
	cells   map[string]*tnCell
	answers int
}

func tnHex(t *testing.T, n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func tnPort(t *testing.T) string {
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	_, p, _ := net.SplitHostPort(l.Addr().String())
	return p
}

func tnNewNode(t *testing.T, root string) *tnNode {
	n := &tnNode{root: root, cfg: filepath.Join(root, "ahto.yaml"), addr: "127.0.0.1:" + tnPort(t)}
	n.env = []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + os.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "LANG=C"}
	for k, d := range map[string]string{"HOME": "home", "XDG_DATA_HOME": "data", "XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state"} {
		dir := filepath.Join(root, d)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		n.env = append(n.env, k+"="+dir)
	}
	return n
}

// ahto runs one command of the built binary as node n.
func (r *tnRun) ahto(n *tnNode, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(r.ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, r.bin, append([]string{"--config", n.cfg, "--log-level", "warn"}, args...)...)
	cmd.Env, cmd.Dir = n.env, n.root
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *tnRun) must(n *tnNode, args ...string) string {
	out, err := r.ahto(n, args...)
	if err != nil {
		r.t.Fatalf("ahto %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (r *tnRun) start(n *tnNode, extra ...string) {
	n.log = &tnBuf{}
	args := append([]string{"--config", n.cfg, "serve", "--no-ui", "--warm-wait", "0"}, extra...)
	n.cmd = exec.CommandContext(context.WithoutCancel(r.ctx), r.bin, args...)
	n.cmd.Env, n.cmd.Dir, n.cmd.Stdout, n.cmd.Stderr = n.env, n.root, n.log, n.log
	if err := n.cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	done := make(chan error, 1)
	n.done = done
	go func(c *exec.Cmd) { done <- c.Wait() }(n.cmd)
	for deadline := time.Now().Add(30 * time.Second); ; {
		if st, _, err := r.http(n, "GET", "/healthz", nil, nil, time.Second); err == nil && st == http.StatusOK {
			if n == r.a && r.signAdm != nil {
				// The authority answers sign-ins once its group has applied the founding.
				for {
					s, err := r.signAdm()
					if err == nil {
						r.admin = s
						break
					}
					if time.Now().After(deadline) {
						r.t.Fatalf("owner sign-in: %v\n%s", err, n.log.String())
					}
					time.Sleep(100 * time.Millisecond)
				}
			}
			return
		}
		select {
		case err := <-done:
			done <- err
			r.t.Fatalf("serve ended: %v\n%s", err, n.log.String())
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			r.t.Fatalf("serve did not answer /healthz\n%s", n.log.String())
		}
	}
}

// ended notes how a server the test stopped left.
func (r *tnRun) ended(err error) {
	if err != nil {
		r.t.Logf("serve ended: %v", err)
	}
}

// stop ends the process this test started for n, and no other.
func (r *tnRun) stop(n *tnNode) {
	if n == nil || n.cmd == nil {
		return
	}
	_ = n.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-n.done:
		r.ended(err)
	case <-time.After(15 * time.Second):
		_ = n.cmd.Process.Kill()
		r.ended(<-n.done)
	}
	n.cmd = nil
}

// http sends one request to node n. A stream answers what arrived before the deadline.
func (r *tnRun) http(n *tnNode, method, path string, head map[string]string, body any, wait time.Duration) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(r.ctx, wait)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+n.addr+path, rd)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range head {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	return res.StatusCode, b, nil
}

// ownerHead is what A's own owner sends: the write token, from this machine, signed in.
func (r *tnRun) ownerHead() map[string]string {
	return map[string]string{"Ahto-Write": r.token, "ahto-session": r.admin}
}

// owner is a call of A's own owner.
func (r *tnRun) owner(method, path string, body, into any) {
	st, b, err := r.http(r.a, method, path, r.ownerHead(), body, 40*time.Second)
	if err != nil || st != http.StatusOK {
		r.t.Fatalf("owner %s %s: %d %v %s", method, path, st, err, b)
	}
	if into != nil {
		if err := json.Unmarshal(b, into); err != nil {
			r.t.Fatalf("owner %s %s: %v %s", method, path, err, b)
		}
	}
}

var tnB64 = regexp.MustCompile(`"([A-Za-z0-9+/]{16,}={0,2})"`)

// tnPlain is an answer with every base64 string in it decoded after it.
func tnPlain(b []byte) []byte {
	out := slices.Clone(b)
	for _, m := range tnB64.FindAllSubmatch(b, -1) {
		if d, err := base64.StdEncoding.DecodeString(string(m[1])); err == nil {
			out = append(append(out, '\n'), d...)
		}
	}
	return out
}

func (r *tnRun) private() []*tnRepo {
	var out []*tnRepo
	for _, p := range r.repos {
		if p.private {
			out = append(out, p)
		}
	}
	return out
}

// leaked names what of a private repository is in b and was not in what B sent.
func (r *tnRun) leaked(b []byte, sent string) []string {
	var out []string
	for _, p := range r.private() {
		for _, n := range append(p.needles(), p.name) {
			if bytes.Contains(b, []byte(n)) && !strings.Contains(sent, n) {
				out = append(out, p.name+":"+n)
			}
		}
	}
	return out
}

func (r *tnRun) cell(way string) *tnCell {
	c := r.cells[way]
	if c == nil {
		c = &tnCell{arrived: map[string]bool{}, status: map[string]int{}, pstatus: map[int]bool{}}
		r.cells[way] = c
		r.order = append(r.order, way)
	}
	return c
}

func (r *tnRun) send(session string, q tnReq) (int, []byte, string) {
	head := map[string]string{"ahto-session": session}
	wait, method, path, body := 20*time.Second, q.method, q.path, q.body
	if q.stream {
		wait = 900 * time.Millisecond
	}
	if q.mcp != "" {
		head["Accept"] = "application/json, text/event-stream"
		method, path = "POST", "/mcp"
		body = map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": q.mcp, "arguments": q.body}}
	}
	sent, _ := json.Marshal(body)
	plain, _ := url.QueryUnescape(path)
	// A stream that says nothing before the deadline has sent nothing.
	ctx, cancel := context.WithTimeout(r.ctx, wait)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(sent)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+r.a.addr+path, rd)
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range head {
		req.Header.Set(k, v)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		if !q.stream {
			r.t.Errorf("%s: %v", q.way, err)
		}
		return 0, nil, plain + " " + string(sent)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	return res.StatusCode, b, plain + " " + string(sent)
}

// tnSnapshotOf says whether a snapshots watch sent a row of the repository id.
func tnSnapshotOf(b []byte, id string) bool {
	return regexp.MustCompile(`"repo":\s*"` + regexp.QuoteMeta(id) + `"`).Match(b)
}

// ask asks once, and again while A answers 503: on a loaded machine it is still reading, and such an
// answer is no control. Each answer is judged.
func (r *tnRun) ask(phase, role, session string, q tnReq, p *tnRepo, listed bool) {
	for range 10 {
		if r.askOnce(phase, role, session, q, p, listed) != http.StatusServiceUnavailable {
			return
		}
		time.Sleep(time.Second)
	}
}

// askOnce sends q for the repository p (nil: a call that names none), judges the answer and returns
// its status.
func (r *tnRun) askOnce(phase, role, session string, q tnReq, p *tnRepo, listed bool) (st int) {
	st, raw, sent := r.send(session, q)
	if st == http.StatusUnauthorized || st == http.StatusTooManyRequests {
		r.t.Errorf("%s: B's call was not heard (%d), it proves nothing: %s", q.way, st, raw)
	}
	b := tnPlain(raw)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.answers++
	c := r.cell(q.way)
	c.asked++
	key := phase + "/" + role
	ok := st == http.StatusOK && !bytes.Contains(raw, []byte(`"isError":true`))
	if p == nil || !p.private {
		for _, n := range r.repos {
			if n.private || (p != nil && p != n) {
				continue
			}
			// The name counts only for a call that did not send it.
			has := append(n.needles(), n.name)
			if strings.HasSuffix(q.way, "relevant_tests") {
				has = append(has, "TestSharedNeedle", "lib_test.go")
			}
			for _, s := range has {
				if ok && bytes.Contains(b, []byte(s)) && !strings.Contains(sent, s) {
					c.arrived[key] = true
				}
			}
			if ok && q.way == "stream: snapshots" && tnSnapshotOf(b, n.id) {
				c.arrived[key] = true
			}
		}
		c.status[key] = st
	} else {
		c.pstatus[st] = true
	}
	got := r.leaked(b, sent)
	// A snapshot row holds no marker: its repository's id is what tells.
	for _, x := range r.private() {
		if q.way == "stream: snapshots" && tnSnapshotOf(b, x.id) {
			got = append(got, x.name+" snapshot row")
		}
	}
	// A call that names the private repository must not answer what is in it either, marker or not.
	if p != nil && p.private && ok {
		for _, s := range []string{"lib.go", "SharedNeedle", "UseNeedle"} {
			if bytes.Contains(b, []byte(s)) && !strings.Contains(sent, s) {
				got = append(got, p.name+" content:"+s)
			}
		}
	}
	// A search that only withheld records match answers as one that nothing matches.
	if p != nil && p.private && ok && strings.HasSuffix(q.way, ": search") && tnNextPage.Match(raw) {
		got = append(got, p.name+" matched")
	}
	if len(got) == 0 {
		return
	}
	if !listed {
		c.before = true
		return
	}
	tnDump(fmt.Sprintf("WAY %s | %s %s %s %s -> %d %v\n%s\n", q.way, key, q.method, q.path, sent, st, got, raw))
	c.leaks = append(c.leaks, fmt.Sprintf("%s %s %s %s -> %d %v; %.300s", key, q.method, q.path, sent, st, got, raw))
	return
}

// tnDump keeps a whole answer that held private data, outside the repository.
func tnDump(s string) {
	dir := os.Getenv("TWO_NODE_DUMP")
	if dir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, "leaks.txt"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	_, _ = f.WriteString(s)
}

// forms are the ways B writes the name of p.
func tnForms(p *tnRepo) []string {
	if strings.HasPrefix(p.key, "file:") {
		return []string{p.id, p.key, p.key + "/.git", p.dir, p.name}
	}
	return []string{p.id, p.key, p.key + ".git", "http://" + p.key + ".git", p.name}
}

func tnNamed(p *tnRepo) []tnReq {
	var out []tnReq
	get := func(way, path string, v url.Values, stream bool) {
		out = append(out, tnReq{way: way, method: "GET", path: path + "?" + v.Encode(), stream: stream})
	}
	head := p.commits[len(p.commits)-1]
	q := func(kv ...string) url.Values {
		v := url.Values{"repo": {p.id}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	for _, x := range [][2]string{{"snapshots (refs)", "refs"}, {"resolve", "resolve"}, {"files (tree)", "tree"}, {"history", "history"},
		{"activity", "activity"}, {"file stats", "files/stats"}, {"authors", "authors"}} {
		get(x[0], "/v1/source/"+x[1], q(), false)
	}
	// Measured from tomorrow: without it the moment is the current minute, and a commit made
	// in that minute is not counted yet.
	tomorrow := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	get("upkeep", "/v1/source/upkeep", q("as_of", tomorrow), false)
	get("files (content)", "/v1/source/file", q("path", "lib.go", "content", "true"), false)
	get("symbols (syntax)", "/v1/source/syntax", q("path", "lib.go"), false)
	get("commit", "/v1/source/commit", q("commit", head), false)
	get("review", "/v1/source/review", q("base", p.commits[0], "head", head), false)
	get("files (find)", "/v1/source/files/find", q("text", "go"), false)
	get("file summary", "/v1/source/files/summary", q("path", "lib.go"), false)
	get("search", "/v1/source/search", q("text", "SharedNeedle"), false)
	get("blame", "/v1/source/blame", q("path", "lib.go"), false)
	get("stream: timelapse", "/v1/source/timelapse/stream", q("path", "lib.go"), true)
	get("stream: history", "/v1/source/history/stream", q(), true)
	get("stream: activity", "/v1/source/activity/stream", q(), true)
	get("stream: file stats", "/v1/source/files/stats/stream", q(), true)
	get("stream: upkeep", "/v1/source/upkeep/stream", q("as_of", tomorrow), true)
	for i, f := range tnForms(p) {
		way := "id written as " + []string{"lake id", "identity key", "key with .git", "URL or folder", "name"}[i]
		if strings.HasPrefix(p.key, "file:") {
			way = "folder key: " + []string{"lake id", "file:dir", "file:dir/.git", "plain folder", "name"}[i]
		}
		get(way, "/v1/source/history", url.Values{"repo": {f}}, false)
		get(way, "/v1/source/file", url.Values{"repo": {f}, "path": {"lib.go"}, "content": {"true"}}, false)
	}
	base := "/arrow/v1/" + url.PathEscape(p.id) + "/"
	out = append(out,
		tnReq{way: "Arrow files", method: "GET", path: base + "files"},
		tnReq{way: "Arrow activity", method: "GET", path: base + "activity"},
		tnReq{way: "Arrow stats", method: "GET", path: base + "stats"},
		tnReq{way: "Arrow SQL", method: "GET", path: base + "query?sql=" + url.QueryEscape("SELECT * FROM commits")},
		tnReq{way: "raw blob", method: "GET", path: "/raw/v1/" + url.PathEscape(p.id) + "/blob/" + p.oids[0]},
		tnReq{way: "add and sync (write)", method: "POST", path: "/v1/source/repositories/" + url.PathEscape(p.id) + "/sync", body: map[string]any{}},
		tnReq{way: "dispatched run", method: "POST", path: "/v1/agents/dispatch", body: map[string]any{
			"run": map[string]any{"name": "r", "prompt": "look", "repo_url": "http://" + p.key, "commit": head}}},
		tnReq{way: "tasks: one", method: "GET", path: "/v1/tasks/" + p.task},
		tnReq{way: "tasks: tree", method: "GET", path: "/v1/tasks/tree?id=" + p.task},
		tnReq{way: "tasks: history", method: "GET", path: "/v1/tasks/history?task_id=" + p.task},
		tnReq{way: "tasks: chain", method: "GET", path: "/v1/tasks/chain?root_id=" + p.task},
		tnReq{way: "stream: tasks of one", method: "GET", path: "/v1/tasks/watch?after_hlc=0&task_id=" + p.task, stream: true},
		tnReq{way: "tasks: comment (write)", method: "POST", path: "/v1/tasks/" + p.task + "/comments", body: map[string]any{"text": "noted"}},
		tnReq{way: "artifacts: one", method: "GET", path: "/v1/artifacts/" + p.art},
		tnReq{way: "artifacts: versions", method: "GET", path: "/v1/artifacts/" + p.art + "/versions"},
		tnReq{way: "artifacts: comments", method: "GET", path: "/v1/artifacts/" + p.art + "/comments"},
		tnReq{way: "debug logs: search", method: "GET", path: "/v1/debug/logs?page_size=1&query=" + url.QueryEscape("log "+p.marker[:len(p.marker)-3])},
		tnReq{way: "debug traces: search", method: "GET", path: "/v1/debug/traces?page_size=1&query=" + url.QueryEscape("GET /"+p.marker[:len(p.marker)-3])},
		tnReq{way: "artifacts: ops", method: "GET", path: "/v1/artifacts/" + p.art + "/ops"},
		tnReq{way: "artifacts: blob version", method: "GET", path: "/v1/artifacts/" + p.blobArt + "/versions"},
		tnReq{way: "blobs", method: "GET", path: "/v1/artifacts/blobs/" + p.blobSHA},
	)
	for _, f := range []string{"explain_symbol", "impact", "relevant_tests", "explain_change", "hot_files", "symbol_history"} {
		args := map[string]string{"name": "SharedNeedle"}
		switch f {
		case "explain_change":
			args = map[string]string{"paths": "lib.go"}
		case "hot_files":
			args = map[string]string{}
		}
		out = append(out, tnReq{way: "function " + f, method: "POST", path: "/v1/functions/" + f + "/call", body: map[string]any{"repository": p.id, "args": args}})
	}
	for _, m := range []struct {
		tool string
		args map[string]any
	}{
		{"source_get_file", map[string]any{"repo": p.id, "path": "lib.go"}},
		{"source_search", map[string]any{"repo": p.id, "text": "SharedNeedle"}},
		{"source_list_history", map[string]any{"repo": p.id}},
		{"source_get_blame", map[string]any{"repo": p.id, "path": "lib.go"}},
		{"explain_symbol", map[string]any{"repository": p.id, "name": "SharedNeedle"}},
		{"impact", map[string]any{"repository": p.id, "name": "SharedNeedle"}},
		{"relevant_tests", map[string]any{"repository": p.id, "name": "SharedNeedle"}},
	} {
		out = append(out, tnReq{way: "MCP " + m.tool, mcp: m.tool, body: m.args})
	}
	return out
}

// spanning are the calls that name no repository.
func tnSpanning() []tnReq {
	var out []tnReq
	for _, x := range [][2]string{
		{"repository list", "/v1/source/repositories"}, {"folder list", "/v1/source/folders"}, {"sync jobs", "/v1/source/sync-jobs"},
		{"search (all)", "/v1/source/search?text=SharedNeedle"}, {"files find (all)", "/v1/source/files/find?text=sec_"},
		{"history (all)", "/v1/source/history"}, {"activity (all)", "/v1/source/activity"}, {"authors (all)", "/v1/source/authors"},
		{"schema", "/v1/source/schema"},
		{"tasks: list", "/v1/tasks"}, {"tasks: next", "/v1/tasks/next"}, {"tasks: late", "/v1/tasks/late"}, {"tasks: export", "/v1/tasks/export"},
		{"artifacts: list", "/v1/artifacts"},
		{"crashes: list", "/v1/debug/crashes"}, {"debug targets", "/v1/debug/targets"}, {"debug traces", "/v1/debug/traces"},
		{"debug logs", "/v1/debug/logs"}, {"runs: list", "/v1/agents/runs"}, {"function runs", "/v1/functions/explain_symbol/runs"},
		{"agent traffic", "/v1/debug/agent/traffic"},
	} {
		out = append(out, tnReq{way: x[0], method: "GET", path: x[1]})
	}
	for _, x := range [][2]string{
		{"stream: snapshots", "/v1/source/snapshots/watch"}, {"stream: sync jobs", "/v1/source/sync-jobs/watch"},
		{"stream: tasks", "/v1/tasks/watch?after_hlc=0"}, {"stream: artifacts", "/v1/artifacts/watch?after_hlc=0"},
		{"stream: agent traffic", "/v1/debug/agent/traffic/watch"},
	} {
		out = append(out, tnReq{way: x[0], method: "GET", path: x[1], stream: true})
	}
	sql := "SELECT * FROM commits"
	out = append(out,
		tnReq{way: "free SQL", method: "POST", path: "/v1/source/query", body: map[string]any{"sql": sql, "limit": 100}},
		tnReq{way: "stream: SQL", method: "GET", path: "/v1/source/query/stream?sql=" + url.QueryEscape(sql), stream: true},
		tnReq{way: "MCP source_list_repositories", mcp: "source_list_repositories", body: map[string]any{}},
		tnReq{way: "MCP source_search (all)", mcp: "source_search", body: map[string]any{"text": "SharedNeedle"}},
		tnReq{way: "MCP source_run_query", mcp: "source_run_query", body: map[string]any{"sql": sql}},
		tnReq{way: "MCP task_list_tasks", mcp: "task_list_tasks", body: map[string]any{}},
		tnReq{way: "function call naming none", method: "POST", path: "/v1/functions/hot_files/call", body: map[string]any{}},
	)
	return out
}

// pass asks every way out, for every repository, as one role in one phase.
func (r *tnRun) pass(phase, role, session string, listed func(*tnRepo) bool) {
	start := time.Now()
	var wg sync.WaitGroup
	gate := make(chan struct{}, 8)
	do := func(q tnReq, p *tnRepo) {
		wg.Add(1)
		gate <- struct{}{}
		go func() {
			defer func() { <-gate; wg.Done() }()
			on := true
			// SQL over one repository's Arrow path reads every repository of the lake.
			if p != nil && q.way != "Arrow SQL" {
				on = listed(p)
			} else {
				for _, x := range r.private() {
					on = on && listed(x)
				}
			}
			r.ask(phase, role, session, q, p, on)
		}()
	}
	for _, q := range tnSpanning() {
		do(q, nil)
	}
	// private-one and normal-one by every way; the folders by the ways that name them.
	for _, p := range r.repos {
		for _, q := range tnNamed(p) {
			do(q, p)
		}
	}
	wg.Wait()
	// The traces of one crash and the crash itself, by id.
	var ids struct {
		Crashes []struct{ ID string }
	}
	r.owner("GET", "/v1/debug/crashes", nil, &ids)
	for _, c := range ids.Crashes {
		var one struct {
			Crash struct{ Summary struct{ Service string } }
		}
		st, b, err := r.http(r.a, "GET", "/v1/debug/crashes/"+c.ID, r.ownerHead(), nil, 10*time.Second)
		if err != nil || st != http.StatusOK {
			r.t.Fatalf("owner crash: %d %v", st, err)
		}
		_ = json.Unmarshal(b, &one)
		for _, p := range r.repos {
			if bytes.Contains(tnPlain(b), []byte(p.marker)) {
				r.ask(phase, role, session, tnReq{way: "crashes: one", method: "GET", path: "/v1/debug/crashes/" + c.ID}, p, listed(p))
				break
			}
		}
	}
	r.t.Logf("pass %s/%s: %d answers so far, %s", phase, role, r.answers, time.Since(start).Round(time.Millisecond))
}

func (r *tnRun) git(dir, who string, args ...string) string {
	cmd := exec.CommandContext(r.ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(slices.Clone(r.a.env), "GIT_AUTHOR_NAME="+who, "GIT_AUTHOR_EMAIL="+who+"@example.test",
		"GIT_COMMITTER_NAME="+who, "GIT_COMMITTER_EMAIL="+who+"@example.test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes files into p, commits them and notes the commit and blob ids.
func (r *tnRun) commit(p *tnRepo, files map[string]string) {
	for name, text := range files {
		if err := os.WriteFile(filepath.Join(p.work, name), []byte(text), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	who := "a-" + p.marker
	r.git(p.work, who, "add", "-A")
	r.git(p.work, who, "commit", "-q", "-m", "change "+p.marker)
	p.commits = append(p.commits, r.git(p.work, who, "rev-parse", "HEAD"))
	for name := range files {
		p.oids = append(p.oids, r.git(p.work, who, "rev-parse", "HEAD:"+name))
	}
	if p.work != p.dir {
		r.git(p.work, who, "push", "-q", "origin", "HEAD:main")
	}
}

func (r *tnRun) makeRepo(p *tnRepo) {
	for _, d := range []string{p.dir, p.work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git(p.work, "a", "init", "-q", "-b", "main")
	if p.work != p.dir {
		r.git(p.dir, "a", "init", "-q", "--bare", "-b", "main")
		r.git(p.work, "a", "remote", "add", "origin", p.dir)
	}
	m := p.marker
	r.commit(p, map[string]string{
		"go.mod":      "module example.test/demo\n\ngo 1.24\n// " + m + "\n",
		"lib.go":      "package demo\n\n// SharedNeedle returns " + m + ".\nfunc SharedNeedle() string { return \"" + m + "\" }\n",
		"lib_test.go": "package demo\n\nimport \"testing\"\n\n// " + m + "\nfunc TestSharedNeedle(t *testing.T) { _ = SharedNeedle() }\n",
	})
	r.commit(p, map[string]string{
		"sec_" + m + ".go": "package demo\n\n// UseNeedle " + m + "\nfunc UseNeedle() string { return SharedNeedle() }\n",
		"lib.go":           "package demo\n\n// SharedNeedle returns " + m + ".\nfunc SharedNeedle() string {\n\treturn \"" + m + "\"\n}\n",
	})
	// Every repository has this tag, so a build that names only the tag can be from any of them.
	r.git(p.work, "a", "tag", "v1.0.0")
	if p.work != p.dir {
		r.git(p.work, "a", "push", "-q", "origin", "v1.0.0")
	}
}

// fixtures makes what A's owner holds about each repository: a task with a comment, an
// artifact with inline code, one with a blob, a trace and a crash.
func (r *tnRun) fixtures(otlp string) {
	for _, p := range r.repos {
		m := p.marker
		var task struct{ Task struct{ ID string } }
		r.owner("POST", "/v1/tasks", map[string]any{"title": "work " + m, "body": "body " + m, "repository_id": p.id,
			"state": "STATE_READY", "due_on": "2020-01-01"}, &task)
		p.task = task.Task.ID
		r.owner("POST", "/v1/tasks/"+p.task+"/comments", map[string]any{"text": "comment " + m}, nil)
		var art struct{ Artifact struct{ ID string } }
		r.owner("POST", "/v1/artifacts", map[string]any{"project": p.task, "title": "page " + m, "kind": "code"}, &art)
		p.art = art.Artifact.ID
		var ver struct {
			Op      struct{ ID string }
			Version struct{ ID string }
		}
		r.owner("POST", "/v1/artifacts/"+p.art+"/versions", map[string]any{"note": "note " + m,
			"code": map[string]any{"lang": "js", "view_kind": "document", "source": "// " + m}}, &ver)
		var vs struct{ Versions []struct{ ID string } }
		r.owner("GET", "/v1/artifacts/"+p.art+"/versions", nil, &vs)
		if len(vs.Versions) == 0 {
			r.t.Fatal("no artifact version")
		}
		r.owner("POST", "/v1/artifacts/"+p.art+"/comments", map[string]any{"version_id": vs.Versions[0].ID, "text": "on it " + m}, nil)

		// A one-pixel PNG with the marker after it.
		text, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==")
		text = append(text, m...)
		sum := sha256.Sum256(text)
		p.blobSHA = hex.EncodeToString(sum[:])
		r.owner("POST", "/v1/artifacts/blobs", map[string]any{"project": p.task, "sha256": p.blobSHA, "media_type": "image/png",
			"bytes": len(text), "data": base64.StdEncoding.EncodeToString(text)}, nil)
		var blob struct{ Artifact struct{ ID string } }
		r.owner("POST", "/v1/artifacts", map[string]any{"project": p.task, "title": "file " + m, "kind": "image"}, &blob)
		p.blobArt = blob.Artifact.ID
		r.owner("POST", "/v1/artifacts/"+p.blobArt+"/versions", map[string]any{
			"blob": map[string]any{"sha256": p.blobSHA, "bytes": len(text), "media_type": "image/png"}}, nil)

		// The build of an app made from p, so that a crash frame maps to it.
		svc, head := "svc-"+p.marker[len(p.marker)-8:], p.commits[len(p.commits)-1]
		attr := func(k, v string) map[string]any {
			return map[string]any{"key": k, "value": map[string]any{"stringValue": v}}
		}
		now := time.Now().UnixNano()
		trace := map[string]any{"resourceSpans": []any{map[string]any{
			"resource": map[string]any{"attributes": []any{attr("service.name", svc), attr("vcs.revision", head)}},
			"scopeSpans": []any{map[string]any{"spans": []any{map[string]any{
				"traceId": tnHex(r.t, 16), "spanId": tnHex(r.t, 8), "name": "GET /" + m, "kind": 2,
				"startTimeUnixNano": fmt.Sprint(now - 1e6), "endTimeUnixNano": fmt.Sprint(now),
				"attributes": []any{attr("code.file.path", "/src/lib.go"), attr("code.line.number", "5")},
			}}}},
		}}}
		r.export(otlp+"/v1/traces", trace)
		logs := map[string]any{"resourceLogs": []any{map[string]any{
			"resource": map[string]any{"attributes": []any{attr("service.name", svc), attr("vcs.revision", head)}},
			"scopeLogs": []any{map[string]any{"logRecords": []any{map[string]any{
				"timeUnixNano": fmt.Sprint(now), "severityNumber": 17, "body": map[string]any{"stringValue": "log " + m},
			}}}},
		}}}
		r.export(otlp+"/v1/logs", logs)
		// A build that names only a tag that all repositories have, and builds of all of them that
		// share a service and a version.
		for _, who := range [][]any{
			{attr("service.name", "tagged-"+svc), attr("service.version", "v1.0.0")},
			{attr("service.name", "shared"), attr("service.version", "dev"), attr("vcs.revision", head)},
		} {
			logs["resourceLogs"].([]any)[0].(map[string]any)["resource"] = map[string]any{"attributes": who}
			r.export(otlp+"/v1/logs", logs)
			trace["resourceSpans"].([]any)[0].(map[string]any)["resource"] = map[string]any{"attributes": who}
			span := trace["resourceSpans"].([]any)[0].(map[string]any)["scopeSpans"].([]any)[0].(map[string]any)["spans"].([]any)[0].(map[string]any)
			span["traceId"], span["name"] = tnHex(r.t, 16), "GET /"+m
			r.export(otlp+"/v1/traces", trace)
		}
		r.owner("POST", "/v1/debug/crashes", map[string]any{"service": svc, "version": head,
			"text": "panic: " + m + "\n\ngoroutine 1 [running]:\nexample.test/demo.SharedNeedle()\n\t/src/lib.go:5 +0x1d\nexit status 2"}, nil)
		// The same again with a path that maps to a file of the tree.
		r.owner("POST", "/v1/debug/crashes", map[string]any{"service": svc, "version": head,
			"text": "panic: mapped " + m + "\n\ngoroutine 1 [running]:\nexample.test/demo.UseNeedle()\n\tlib.go:5 +0x1d\nexit status 2"}, nil)
	}
}

// export sends one OTLP message to a node's intake.
func (r *tnRun) export(to string, message any) {
	b, err := json.Marshal(message)
	if err != nil {
		r.t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(r.ctx, "POST", "http://"+to, bytes.NewReader(b))
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK {
		r.t.Fatalf("export to %s: %d", to, res.StatusCode)
	}
}

func (r *tnRun) config(n *tnNode, p2pPort, ca, peer string, never []string) {
	root := filepath.Dir(n.root)
	var list strings.Builder
	for _, x := range never {
		list.WriteString("  - \"" + x + "\"\n")
	}
	httpGlob := strings.TrimSuffix(r.repos[0].key, r.repos[0].name) + "*"
	netw := "    - id: " + tnNet + "\n"
	if ca != "" {
		netw += "      ca: " + ca + "\n      authority: {member: true, voters: [\"" + peer + "\"]}\n" +
			"      share: [{repo: \"" + httpGlob + "\", access: read}, {repo: \"file:" + root + "/folders/*\", access: read}]\n"
	}
	text := "protocol:\n  listen: " + n.addr + "\n  allow_remote: true\n  write_token: " + r.token + "\n" +
		// No rate limit: a refusal for the rate would look like a refusal for the list.
		"  limits:\n    requests: {per_second: 100000, burst: 100000}\n    calls: {per_second: 100000, burst: 100000}\n" +
		"    global: {per_second: 100000, burst: 100000}\n    streams: 1000\n" +
		"lake:\n  dir: " + filepath.Join(n.root, "lake") + "\n  git: {allow_http: true}\n  security: {first_sync: false}\n" +
		"p2p:\n  enabled: true\n  dir: " + filepath.Join(n.root, "p2p") + "\n  dht: false\n" +
		"  nat: {port_map: false, autonat: false, hole_punching: false}\n  listen: [\"/ip4/127.0.0.1/tcp/" + p2pPort + "\"]\n" +
		"  networks:\n" + netw
	if len(never) > 0 {
		text += "never_share:\n" + list.String()
	}
	if err := os.WriteFile(n.cfg, []byte(text), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

// sync asks A to crawl p again and waits until its newest commit is served to the owner.
func (r *tnRun) sync(p *tnRepo) {
	r.owner("POST", "/v1/source/repositories/"+p.id+"/sync", map[string]any{}, nil)
	head := p.commits[len(p.commits)-1]
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(250 * time.Millisecond) {
		st, b, err := r.http(r.a, "GET", "/v1/source/history?repo="+p.id, r.ownerHead(), nil, 10*time.Second)
		if err == nil && st == http.StatusOK && bytes.Contains(b, []byte(head)) {
			return
		}
		if time.Now().After(deadline) {
			_, jobs, _ := r.http(r.a, "GET", "/v1/source/sync-jobs", r.ownerHead(), nil, 10*time.Second)
			r.t.Errorf("%s: the new commit is not served 20 s after the sync: %d %v\njobs: %s\nlog: %s", p.name, st, err, jobs, r.a.log.String())
			return
		}
	}
}

// watch holds a stream open and collects what arrives.
func (r *tnRun) watch(ctx context.Context, session, path string) *tnBuf {
	buf := &tnBuf{}
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+r.a.addr+path, nil)
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("ahto-session", session)
	res, err := http.DefaultClient.Do(req) //nolint:bodyclose // the goroutine below closes it when the stream ends
	if err != nil {
		r.t.Fatal(err)
	}
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(res.Body)
		r.t.Errorf("watch %s: %d %s", path, res.StatusCode, b)
	}
	go func() {
		defer func() { _ = res.Body.Close() }()
		_, _ = io.Copy(buf, res.Body)
	}()
	return buf
}

// wantNormal says when the shared repository has to arrive by a way for its empty answer about
// the private one to mean something. "base": from the start. "gc": only once the private one
// is gone, because the call is refused to a remote caller while the lake holds it. "": the way
// cannot be shown with two processes here, or it answers nothing of a repository at all.
func wantNormal(way string) string {
	switch way {
	// Refused while the lake holds a listed repository: heard again once it is collected.
	case "free SQL", "stream: SQL", "MCP source_run_query", "stream: tasks", "Arrow SQL":
		return "gc"
	case "dispatched run", "runs: list", "sync jobs", "stream: sync jobs", "function runs", "schema", "folder list",
		"agent traffic", "stream: agent traffic", "add and sync (write)",
		"tasks: comment (write)", "raw blob",
		// Calls with no control: refused for a caller while a repository is listed and
		// empty after, or not resolvable by the form written.
		"history (all)", "activity (all)", "authors (all)", "files find (all)", "function call naming none",
		"review", "folder key: file:dir/.git":
		return ""
	}
	return "base"
}

func TestNeverShareTwoNodes(t *testing.T) {
	if os.Getenv("TWO_NODE_NEVER_SHARE") != "1" {
		t.Skip("set TWO_NODE_NEVER_SHARE=1: it builds the binary and starts two servers")
	}
	began := time.Now()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	defer cancel()
	r := &tnRun{t: t, ctx: ctx, token: tnHex(t, 24), broken: os.Getenv("TWO_NODE_BREAK") == "1", cells: map[string]*tnCell{}}

	r.bin = filepath.Join(root, "ahto")
	build := exec.CommandContext(ctx, "go", "build", "-p", "4", "-tags", "duckdb_arrow", "-o", r.bin, "../entrypoint")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	t.Logf("built in %s", time.Since(began).Round(time.Second))

	r.a, r.b = tnNewNode(t, filepath.Join(root, "a")), tnNewNode(t, filepath.Join(root, "b"))
	t.Cleanup(func() { r.stop(r.a); r.stop(r.b) })
	if err := os.MkdirAll(filepath.Join(root, "git"), 0o700); err != nil {
		t.Fatal(err)
	}
	gitExec, err := exec.CommandContext(ctx, "git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(&cgi.Handler{Path: filepath.Join(strings.TrimSpace(string(gitExec)), "git-http-backend"),
		Env: []string{"GIT_PROJECT_ROOT=" + filepath.Join(root, "git"), "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + r.a.root}})
	t.Cleanup(web.Close)
	host := strings.TrimPrefix(web.URL, "http://")
	for _, name := range []string{"normal-one", "private-one", "normal-local", "private-local"} {
		p := &tnRepo{name: name, private: strings.HasPrefix(name, "private"), marker: "zz" + name[:4] + tnHex(t, 8)}
		if strings.HasSuffix(name, "local") {
			p.dir = filepath.Join(root, "folders", name)
			p.work, p.key = p.dir, "file:"+p.dir
		} else {
			p.dir, p.work, p.key = filepath.Join(root, "git", name+".git"), filepath.Join(root, "work", name), host+"/"+name
		}
		r.repos = append(r.repos, p)
		r.makeRepo(p)
	}

	full := []string{r.repos[1].key, r.repos[3].key}
	if r.broken {
		full = []string{"127.0.0.1:1/nothing"}
	}
	pa, pb := tnPort(t), tnPort(t)
	r.config(r.a, pa, "", "", nil)
	found := func(re, out string) string {
		m := regexp.MustCompile(re).FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("no %s in %q", re, out)
		}
		return m[1]
	}
	peer := found(`(?m)^peer id: (\S+)$`, r.must(r.a, "p2p", "init", "--network", tnNet))
	ca := found(`(?m)^ca: (\S+)$`, r.must(r.a, "p2p", "ca", "init", "--network", tnNet))
	r.config(r.a, pa, ca, peer, full)
	r.must(r.a, "p2p", "ca", "init", "--network", tnNet)
	for _, p := range r.repos {
		target := p.dir
		if !strings.HasPrefix(p.key, "file:") {
			target = "http://" + p.key + ".git"
		}
		r.must(r.a, "crawl", target)
	}

	// B joins A's network with a real invite.
	invite := r.must(r.a, "p2p", "invite", "--network", tnNet, "--bootstrap", "/ip4/127.0.0.1/tcp/"+pa+"/p2p/"+peer)
	bcfg := "protocol:\n  listen: " + r.b.addr + "\nlake:\n  dir: " + filepath.Join(r.b.root, "lake") + "\n  git: {allow_http: true}\np2p:\n  dir: " +
		filepath.Join(r.b.root, "p2p") + "\n  dht: false\n  nat: {port_map: false, autonat: false, hole_punching: false}\n"
	if err := os.WriteFile(r.b.cfg, []byte(bcfg), 0o600); err != nil {
		t.Fatal(err)
	}
	join := r.must(r.b, "p2p", "join", found(`(?m)^invite: (\S+)$`, invite), "--fingerprint", found(`(?m)^fingerprint: (\S+) `, invite),
		"--p2p-listen", "/ip4/127.0.0.1/tcp/"+pb)
	bpeer := found(`(?m)^peer id: (\S+)$`, join)
	admit := []string{"p2p", "admit", bpeer, "--network", tnNet, "--name", "b"}
	if m := regexp.MustCompile(`--invite (\S+)`).FindStringSubmatch(join); m != nil {
		admit = append(admit, "--invite", strings.Trim(m[1], "`."))
	}
	r.must(r.a, admit...)
	if out, err := r.ahto(r.a, "p2p", "publish", "--network", tnNet); err != nil {
		t.Logf("p2p publish: %v %s", err, out)
	}

	adminKey, _, err := p2p.LoadEd25519(filepath.Join(r.a.root, "p2p", tnNet+".key"), false)
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + r.a.addr
	r.signAdm = func() (string, error) { return identity.SignInHTTP(ctx, base, adminKey, "", peer) }
	otlp := "127.0.0.1:" + tnPort(t)
	serveA := func() { r.start(r.a, "--otlp-listen", otlp) }
	serveA()
	r.start(r.b, "--otlp-listen", "off")

	var listing struct{ Repositories []map[string]any }
	r.owner("GET", "/v1/source/repositories", nil, &listing)
	for _, got := range listing.Repositories {
		for _, p := range r.repos {
			if got["identity_key"] == p.key {
				p.id, _ = got["id"].(string)
			}
		}
	}
	for _, p := range r.repos {
		if p.id == "" {
			t.Fatalf("A does not list %s: %v", p.name, listing.Repositories)
		}
	}
	r.fixtures(otlp)

	// B's person: a real identity invite, joined with B's own key file.
	var inv struct{ Token string }
	st, body, err := r.http(r.a, "POST", "/v1/identity/invites", r.ownerHead(),
		map[string]any{"role": "ROLE_MEMBER", "ttl": "3600s", "access_ttl": "3600s"}, 10*time.Second)
	if err != nil || st != http.StatusOK || json.Unmarshal(body, &inv) != nil || inv.Token == "" {
		t.Fatalf("identity invite: %d %v %s", st, err, body)
	}
	personKey := filepath.Join(r.b.root, "person.key")
	r.must(r.b, "identity", "join", "--url", base, "--invite", inv.Token, "--key", personKey)
	bKey, _, err := p2p.LoadEd25519(personKey, false)
	if err != nil {
		t.Fatal(err)
	}
	signIn := func() string {
		s, err := identity.SignInHTTP(ctx, base, bKey, "", peer)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	session := signIn()
	var who struct{ Person struct{ ID string } }
	st, body, err = r.http(r.a, "GET", "/v1/identity/session", map[string]string{"ahto-session": session}, nil, 10*time.Second)
	if err != nil || st != http.StatusOK || json.Unmarshal(body, &who) != nil || who.Person.ID == "" {
		t.Fatalf("session: %d %v %s", st, err, body)
	}
	// B's node sees itself in A's network.
	for deadline := time.Now().Add(15 * time.Second); ; time.Sleep(500 * time.Millisecond) {
		out, err := r.ahto(r.b, "p2p", "network", "--network", tnNet)
		if err == nil && strings.Contains(out, bpeer) {
			break
		}
		if time.Now().After(deadline) {
			t.Logf("B's network view does not name B yet: %v %s", err, out)
			break
		}
	}

	all := func(*tnRepo) bool { return true }
	grant := func(body map[string]any) {
		body["principal_id"] = who.Person.ID
		r.owner("POST", "/v1/identity/roles/grant", body, nil)
	}
	r.pass("base", "member", session, all)
	globs := []string{"*", r.repos[1].key, r.repos[3].key, strings.TrimSuffix(r.repos[1].key, r.repos[1].name) + "*", "file:" + root + "/folders/*"}
	for _, g := range globs {
		grant(map[string]any{"role": "ROLE_MEMBER", "resource": g, "grants": []string{"read", "source.write", "tasks.write"}})
	}
	grant(map[string]any{"role": "ROLE_MEMBER", "grants": []string{"network.read", "runs.dispatch"}})
	session = signIn()
	r.pass("base", "grants", session, all)
	grant(map[string]any{"role": "ROLE_ADMIN"})
	session = signIn()
	r.pass("base", "admin", session, all)

	// A crawl by B of A's address, and a bundle publish of A's lake.
	for _, p := range []*tnRepo{r.repos[0], r.repos[1]} {
		out, err := r.ahto(r.b, "crawl", "http://"+r.a.addr+"/"+p.name+".git")
		c := r.cell("crawl by B of A")
		c.asked++
		if err == nil {
			c.leaks = append(c.leaks, "B crawled A: "+out)
		}
	}
	bundle := func(phase string) {
		r.stop(r.a)
		out, err := r.ahto(r.a, "bundle", "publish", "--name", "x", "--dry-run")
		c := r.cell("bundle publish (on A)")
		c.asked++
		c.status[phase] = 0
		if err == nil {
			c.arrived[phase] = true
		}
		if err == nil && phase != "removed/admin" {
			c.leaks = append(c.leaks, "a bundle of a lake with a listed repository is publishable: "+out)
		}
		t.Logf("bundle publish %s: %v %.200s", phase, err, strings.TrimSpace(out))
	}

	// Again after a restart of A.
	bundle("base/admin")
	serveA()
	r.pass("restart", "admin", signIn(), all)

	// Shared first and read by B, then put on the list and reloaded.
	r.stop(r.a)
	r.config(r.a, pa, ca, peer, nil)
	serveA()
	session = signIn()
	heldBefore := func(p *tnRepo) bool { return !p.private }
	r.pass("before-listing", "admin", session, heldBefore)
	wctx, wstop := context.WithCancel(ctx)
	defer wstop()
	watches := map[string]*tnBuf{}
	for label, path := range map[string]string{
		"snapshots":                "/v1/source/snapshots/watch",
		"artifacts":                "/v1/artifacts/watch",
		"tasks, naming none":       "/v1/tasks/watch",
		"tasks, of the shared one": "/v1/tasks/watch?task_id=" + r.repos[0].task,
		"tasks, of the listed one": "/v1/tasks/watch?task_id=" + r.repos[1].task,
	} {
		watches[label] = r.watch(wctx, session, path)
	}
	time.Sleep(time.Second)
	r.config(r.a, pa, ca, peer, full)
	if err := r.a.cmd.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	time.Sleep(3 * time.Second)
	marks := map[string]int{}
	for w, b := range watches {
		marks[w] = len(b.String())
	}
	late := map[string]string{}
	for _, p := range r.repos[:2] {
		r.commit(p, map[string]string{"late.go": "package demo\n\n// late " + p.marker + "\n"})
		r.sync(p)
		late[p.name] = "late-" + p.marker
		r.owner("POST", "/v1/tasks/"+p.task+"/comments", map[string]any{"text": late[p.name]}, nil)
		r.owner("POST", "/v1/artifacts/"+p.art+"/versions", map[string]any{"note": late[p.name],
			"code": map[string]any{"lang": "js", "view_kind": "document", "source": "// " + late[p.name]}}, nil)
	}
	time.Sleep(3 * time.Second)
	wstop()
	for w, b := range watches {
		got := tnPlain([]byte(b.String()[marks[w]:]))
		c := r.cell("open watch over the reload: " + w)
		c.asked++
		c.status["reload/admin"] = 200
		snapshots := w == "snapshots"
		for _, s := range r.repos[0].needles() {
			if bytes.Contains(got, []byte(s)) {
				c.arrived["reload/admin"] = true
			}
		}
		if snapshots && tnSnapshotOf(got, r.repos[0].id) {
			c.arrived["reload/admin"] = true
		}
		if snapshots && tnSnapshotOf(got, r.repos[1].id) {
			c.leaks = append(c.leaks, fmt.Sprintf("after the reload %s sent the listed repository's row: %.400s", w, got))
		}
		t.Logf("watch %s after the reload: %d bytes: %.300s", w, len(got), got)
		if l := r.leaked(got, ""); len(l) > 0 {
			tnDump(fmt.Sprintf("WAY watch %s after reload %v\n%s\n", w, l, got))
			c.leaks = append(c.leaks, fmt.Sprintf("after the reload %s sent %v: %.400s", w, l, got))
		}
	}
	r.pass("reload", "admin", session, all)

	// After the private repositories are removed and their rows collected.
	r.stop(r.a)
	for _, p := range r.private() {
		r.must(r.a, "repo", "rm", p.key)
	}
	r.must(r.a, "storage", "gc")
	bundle("removed/admin")
	serveA()
	r.pass("removed", "admin", signIn(), all)

	// The proof: nothing of the private repositories is anywhere in B's folder.
	r.stop(r.b)
	files, bytesRead := 0, 0
	proof := r.cell("B's whole folder on disk")
	err = filepath.WalkDir(r.b.root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files, bytesRead = files+1, bytesRead+len(b)
		if l := r.leaked(append(b, path...), ""); len(l) > 0 {
			proof.leaks = append(proof.leaks, fmt.Sprintf("%s holds %v", path, l))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	proof.asked = files
	if l := r.leaked([]byte(r.b.log.String()), ""); len(l) > 0 {
		proof.leaks = append(proof.leaks, fmt.Sprintf("B's log holds %v", l))
	}
	t.Logf("B's folder: %d files, %d bytes searched", files, bytesRead)
	r.report()
	t.Logf("%d answers, %s in all", r.answers, time.Since(began).Round(time.Second))
}

// report prints the table and fails the test on every line that is not as expected.
func (r *tnRun) report() {
	t := r.t
	t.Logf("| way out | normal repository | private repository | expected | result |")
	held := []string{}
	for _, way := range r.order {
		c := r.cells[way]
		want := wantNormal(way)
		var need []string
		switch {
		case way == "crawl by B of A" || way == "B's whole folder on disk":
			want = ""
		case way == "bundle publish (on A)":
			want, need = "gc", []string{"removed/admin"}
		case way == "open watch over the reload: tasks, naming none" || way == "open watch over the reload: tasks, of the listed one":
			// The first is refused once something is listed; the second is of the listed one.
			want = ""
		case strings.HasPrefix(way, "open watch"):
			need = []string{"reload/admin"}
		case want == "gc":
			need = []string{"removed/admin"}
		case want == "base":
			need = []string{"base/admin", "restart/admin", "reload/admin", "removed/admin"}
		}
		var missing, arrived, statuses []string
		for _, k := range need {
			if !c.arrived[k] {
				missing = append(missing, k)
			}
		}
		for k := range c.arrived {
			arrived = append(arrived, k)
		}
		for k, v := range c.status {
			statuses = append(statuses, fmt.Sprintf("%s=%d", k, v))
		}
		slices.Sort(arrived)
		slices.Sort(statuses)
		normal := fmt.Sprintf("arrived in %d of %d", len(arrived), len(c.status))
		private := "nothing"
		if len(c.leaks) > 0 {
			private = fmt.Sprintf("ARRIVED (%d)", len(c.leaks))
		}
		if len(c.pstatus) > 0 {
			var s []int
			for k := range c.pstatus {
				s = append(s, k)
			}
			slices.Sort(s)
			private += " " + strings.Trim(fmt.Sprint(s), "[]")
		}
		expected := map[string]string{"base": "normal arrives, private nothing", "gc": "normal only after gc, private nothing", "": "private nothing (no control)"}[want]
		result := "ok"
		if len(missing) > 0 {
			result = "NO CONTROL " + strings.Join(missing, ",")
			t.Errorf("%s: the shared repository did not arrive in %v; statuses %v", way, missing, statuses)
		}
		if len(c.leaks) > 0 {
			result = "LEAK"
			t.Errorf("%s: %d leaks, first: %s", way, len(c.leaks), c.leaks[0])
		}
		if c.before {
			held = append(held, way)
		}
		t.Logf("| %s | %s | %s | %s | %s |", way, normal, private, expected, result)
		t.Logf("    %s: arrived %v; status %v", way, arrived, statuses)
	}
	t.Logf("B held private data from before it was listed by %d ways (it cannot be taken back): %s", len(held), strings.Join(held, "; "))
}
