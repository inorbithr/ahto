package history

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/inorbithr/ahto/src/agent"
	"github.com/inorbithr/ahto/src/bench/history/historytest"
)

// fakeServeEnv makes the test binary act as `ahto serve`: it listens on --listen, logs that it
// does, answers /readyz and source_get_commit for the OIDs in <scratch lake>/held (the parent
// of its data folder), and leaves its pid, arguments and the settings that matter in
// <scratch lake>/seen, which outlives the gateway's own folder.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "serve" && os.Getenv("XDG_DATA_HOME") != "" {
		fakeServe()
		return
	}
	os.Exit(m.Run())
}

func fakeServe() {
	data := os.Getenv("XDG_DATA_HOME")
	root := filepath.Dir(data)
	held, _ := os.ReadFile(filepath.Join(root, "held"))
	seen := strconv.Itoa(os.Getpid()) + "\n" + strings.Join(os.Args[1:], " ") + "\n" +
		os.Getenv("AHTO_P2P_ENABLED") + " " + os.Getenv("AHTO_LAKE_LIMITS_QUERY_MEMORY") + " " + os.Getenv("AHTO_LAKE_LIMITS_SEARCH_MEMORY")
	_ = os.WriteFile(filepath.Join(root, "seen"), []byte(seen), 0o600)
	s := mcp.NewServer(&mcp.Implementation{Name: "ahto", Version: "test"}, nil)
	s.AddTool(&mcp.Tool{Name: "source_get_commit", InputSchema: map[string]any{"type": "object"}},
		func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			for _, h := range strings.Fields(string(held)) {
				if strings.Contains(string(r.Params.Arguments), h) {
					return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `{"commit":"` + h + `"}`}}}, nil
				}
			}
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "not found"}}}, nil
		})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	addr := ""
	for i, a := range os.Args {
		if a == "--listen" {
			addr = os.Args[i+1]
		}
	}
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: time.Second}
	go func() { time.Sleep(100 * time.Millisecond); println("gateway is listening address=" + addr) }()
	_ = srv.ListenAndServe()
}

// liveAgent is a stub agent whose run first checks that the gateway of its MCP URL answers.
type liveAgent struct {
	*historytest.Agent
	url        string
	aliveInRun bool
}

func (a *liveAgent) Run(ctx context.Context, t agent.Task) (<-chan agent.Event, error) {
	base, _, _ := strings.Cut(a.url, "/mcp")
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/readyz", nil)
	if res, err := http.DefaultClient.Do(req); err == nil {
		_ = res.Body.Close()
		a.aliveInRun = res.StatusCode == http.StatusOK
	}
	return a.Agent.Run(ctx, t)
}

// scratchBench is a bench with -scratch-lake on, the test binary as the gateway and a stub agent
// that records the MCP URL each run is given.
func scratchBench(t *testing.T, held func(Task) string) (*bench, Task, string, *[]*liveAgent) {
	t.Helper()
	unconfinedForTest(t) // a flow test: the confinement has its own tests
	b, task, plain := peerBench(t, FixPeer{}, FilesGitAhto)
	root := filepath.Join(t.TempDir(), "scratch")
	b.f.ScratchLake, b.f.ScratchBin = root, os.Args[0]
	if err := b.setupScratch([]Task{task}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "held"), []byte(held(task)), 0o600); err != nil {
		t.Fatal(err)
	}
	var agents []*liveAgent
	b.newAgent = func(servers map[string]agent.MCPServer) (agent.Agent, error) {
		a := &liveAgent{Agent: plain, url: servers["ahto"].URL}
		agents = append(agents, a)
		return a, nil
	}
	return b, task, root, &agents
}

func dead(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

func seenPID(t *testing.T, root string) (int, []string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "seen"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(raw), "\n")
	pid, _ := strconv.Atoi(lines[0])
	return pid, lines[1:]
}

// A run gets the scratch gateway's loopback MCP URL, pinned to its repository; the gateway
// is up during the run, runs with p2p off and the owner's memory limits, and afterwards the
// process is gone and its folder is deleted.
func TestScratchFixRunReadsTheLoopbackGatewayAndTearsDown(t *testing.T) {
	b, task, root, agents := scratchBench(t, func(task Task) string { return task.Commit })
	if _, err := b.run(context.Background(), task, FilesGitAhto, 1); err != nil {
		t.Fatal(err)
	}
	if len(*agents) != 1 {
		t.Fatalf("%d agents made, want 1", len(*agents))
	}
	a := (*agents)[0]
	for _, want := range []string{"http://127.0.0.1:", "/mcp?", "pin=1", "repo=" + task.RepoID} {
		if !strings.Contains(a.url, want) {
			t.Errorf("the run's MCP URL %q lacks %q", a.url, want)
		}
	}
	if !a.aliveInRun {
		t.Error("the gateway did not answer /readyz during the run")
	}
	pid, rest := seenPID(t, root)
	if !dead(pid) {
		t.Errorf("the scratch gateway (pid %d) outlived the run", pid)
	}
	if !strings.Contains(rest[0], "serve --listen 127.0.0.1:") || strings.Contains(rest[0], "--config") {
		t.Errorf("gateway arguments %q", rest[0])
	}
	if rest[1] != "false 2GB 512MiB" {
		t.Errorf("gateway settings %q, want p2p off and 2GB, 512MiB", rest[1])
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if e.IsDir() {
			t.Errorf("the run's folder %s is still there", e.Name())
		}
	}
}

// A gateway that serves the fix, or lacks the base, is refused before the agent runs, and is
// still killed and its folder deleted.
func TestScratchFixRefusesAWrongCutAndStopsIt(t *testing.T) {
	for name, held := range map[string]func(Task) string{
		"fix present":  func(t Task) string { return t.Commit + " " + t.Fix },
		"base missing": func(Task) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			b, task, root, agents := scratchBench(t, held)
			rec, err := b.run(context.Background(), task, FilesGitAhto, 1)
			if !errors.Is(err, ErrRefusedRun) || !errors.Is(err, ErrNotServed) || rec.Outcome != OutcomeRefused {
				t.Fatalf("run: %v, record %+v; want a refused row", err, rec)
			}
			if len(*agents) != 0 {
				t.Error("an agent was made after a failed probe")
			}
			if pid, _ := seenPID(t, root); !dead(pid) {
				t.Errorf("the scratch gateway (pid %d) was left running", pid)
			}
			if entries, _ := os.ReadDir(root); len(entries) != 2 { // held and seen
				t.Errorf("%d entries left in the scratch lake, want 2", len(entries))
			}
		})
	}
}

// A gateway that never starts is an infra error, not a pass, and leaves no folder.
func TestScratchFixBadBinary(t *testing.T) {
	b, task, root, _ := scratchBench(t, func(task Task) string { return task.Commit })
	b.f.ScratchBin = filepath.Join(t.TempDir(), "missing")
	rec, err := b.run(context.Background(), task, FilesGitAhto, 1)
	if err == nil || errors.Is(err, ErrRefusedRun) || rec.Outcome == OutcomeRefused {
		t.Errorf("a missing binary: %v, record %+v; want an infra error", err, rec)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 1 { // held
		t.Errorf("%d entries left in the scratch lake, want 1", len(entries))
	}
}

// setupScratch refuses a folder others can read, the bench's own lake, and a -peer next to it;
// it deletes what a dead bench left.
func TestScratchSetup(t *testing.T) {
	b, task, plain := peerBench(t, FixPeer{}, FilesGitAhto)
	_ = plain
	open := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(open, 0o755); err != nil { //nolint:gosec // the test makes a folder others can read
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o755); err != nil { //nolint:gosec // as above, umask aside
		t.Fatal(err)
	}
	b.f.ScratchLake, b.f.ScratchBin = open, os.Args[0]
	if err := b.setupScratch([]Task{task}); err == nil || !strings.Contains(err.Error(), "open to others") {
		t.Errorf("a 0755 folder: %v", err)
	}
	b.f.ScratchLake = b.f.Lake
	if err := b.setupScratch([]Task{task}); err == nil {
		t.Error("the bench's own lake was accepted")
	}
	b.f.ScratchLake, b.f.FixPeer.Peer = filepath.Join(t.TempDir(), "s"), "box"
	if err := b.setupScratch([]Task{task}); err == nil {
		t.Error("-scratch-lake with -peer was accepted")
	}
	b.f.FixPeer.Peer = ""
	root := filepath.Join(t.TempDir(), "s2")
	if err := os.MkdirAll(filepath.Join(root, "old-run", "ahto"), 0o700); err != nil {
		t.Fatal(err)
	}
	b.f.ScratchLake = root
	if err := b.setupScratch([]Task{task}); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(root); len(entries) != 0 {
		t.Errorf("a dead bench's folder was left: %v", entries)
	}
	if fi, err := os.Stat(root); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("scratch lake mode: %v %v", fi, err)
	}
}
