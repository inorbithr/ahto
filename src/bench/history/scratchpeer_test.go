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

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/agent"
)

// fakeServeEnv makes the test binary act as `ahto serve`: it listens on --listen, logs that it
// does, answers /readyz and source_get_commit for the OIDs in $XDG_DATA_HOME/ahto/p2p/held, and
// leaves its pid, arguments and limits beside that file for the test to read.
const fakeServeEnv = "AHTO_HISTORY_FAKE_SERVE"

func TestMain(m *testing.M) {
	if os.Getenv(fakeServeEnv) != "" || len(os.Args) > 1 && os.Args[1] == "serve" && os.Getenv("XDG_DATA_HOME") != "" {
		fakeServe()
		return
	}
	os.Exit(m.Run())
}

func fakeServe() {
	data := os.Getenv("XDG_DATA_HOME")
	held, _ := os.ReadFile(filepath.Join(data, "ahto", "p2p", "held"))
	_ = os.WriteFile(filepath.Join(data, "pid"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	_ = os.WriteFile(filepath.Join(data, "args"), []byte(strings.Join(os.Args[1:], " ")+"\n"+os.Getenv("AHTO_LAKE_LIMITS_QUERY_MEMORY")+" "+os.Getenv("AHTO_LAKE_LIMITS_SEARCH_MEMORY")), 0o600)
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

// scratchBench is a bench with the scratch launcher on: the real startScratch, the test binary
// as the gateway, and a fake gRPC client for the run.
func scratchBench(t *testing.T, peer *fakeRuns, held func(Task) string) (*bench, Task, string) {
	t.Helper()
	peerDir := t.TempDir()
	p2p := t.TempDir()
	b, task, _ := peerBench(t, FixPeer{Peer: "box", LakeDir: peerDir, Bin: os.Args[0], PeerID: "12D3KooWtest", P2PDir: p2p,
		Dial: func(string) (RunStreamer, func(), error) { return peer, func() {}, nil }}, FilesGitAhto)
	if err := os.WriteFile(filepath.Join(p2p, "held"), []byte(held(task)), 0o600); err != nil {
		t.Fatal(err)
	}
	return b, task, peerDir
}

func dead(pid int) bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) }

// The launcher starts a scratch gateway on the cut, probes it, dispatches the run to it, and
// afterwards the process is gone and the folder is deleted.
func TestScratchPeerLaunchesProbesAndTearsDown(t *testing.T) {
	peer := &fakeRuns{}
	b, task, peerDir := scratchBench(t, peer, func(task Task) string { return task.Commit })
	peer.events = []*agentv1.Event{patchEvent(t, peerDiff, task.Commit), {Kind: agent.EventDone, Text: "fixed it"}}
	if err := b.setupFixPeer(context.Background(), []Task{task}); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(peerDir, task.ID)
	if _, err := os.Stat(filepath.Join(dir, "ahto", "lake")); err != nil {
		t.Fatalf("the cut is not at the scratch gateway's lake folder: %v", err)
	}
	rec, err := b.run(context.Background(), task, FilesGitAhto, 1)
	if err != nil || !rec.Pass {
		t.Fatalf("run: %v, record %+v", err, rec)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(string(raw))
	if !dead(pid) {
		t.Errorf("the scratch gateway (pid %d) outlived the run", pid)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, want := range []string{"serve --listen 127.0.0.1:", "--otlp-listen off", "scratch-peer.yaml", "\n2GB 512MiB"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("gateway started with %q, want %q", args, want)
		}
	}
	overlay, _ := os.ReadFile(filepath.Join(dir, "scratch-peer.yaml"))
	if !strings.Contains(string(overlay), "box:") || !strings.Contains(string(overlay), "peer_id: 12D3KooWtest") || !strings.Contains(string(overlay), "http://127.0.0.1:") {
		t.Errorf("the peer overlay: %s", overlay)
	}
	b.peer.close()
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the cut folder is still there: %v", err)
	}
}

// A gateway that serves the fix, or lacks the base, is refused before any run, and is still
// killed and waited for.
func TestScratchPeerRefusesAWrongCutAndStopsIt(t *testing.T) {
	for name, held := range map[string]func(Task) string{
		"fix present":  func(t Task) string { return t.Commit + " " + t.Fix },
		"base missing": func(Task) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			peer := &fakeRuns{}
			b, task, peerDir := scratchBench(t, peer, held)
			if err := b.setupFixPeer(context.Background(), []Task{task}); err != nil {
				t.Fatal(err)
			}
			rec, err := b.run(context.Background(), task, FilesGitAhto, 1)
			if !errors.Is(err, ErrRefusedRun) || !errors.Is(err, ErrNotServed) || rec.Outcome != OutcomeRefused {
				t.Fatalf("run: %v, record %+v; want a refused row", err, rec)
			}
			if len(peer.got) != 0 {
				t.Errorf("%d runs sent after a failed probe", len(peer.got))
			}
			raw, _ := os.ReadFile(filepath.Join(peerDir, task.ID, "pid"))
			if pid, _ := strconv.Atoi(string(raw)); pid == 0 || !dead(pid) {
				t.Errorf("the scratch gateway (pid %d) was left running", pid)
			}
			b.peer.close()
		})
	}
}

// A gateway that never starts is an error, not a pass, and leaves no process.
func TestScratchPeerBadBinary(t *testing.T) {
	b, task, _ := peerBench(t, FixPeer{Peer: "box", LakeDir: t.TempDir(), Bin: filepath.Join(t.TempDir(), "missing"), PeerID: "p"}, FilesGitAhto)
	if err := b.setupFixPeer(context.Background(), []Task{task}); err != nil {
		t.Fatal(err)
	}
	rec, err := b.run(context.Background(), task, FilesGitAhto, 1)
	if err == nil || errors.Is(err, ErrRefusedRun) || rec.Outcome == OutcomeRefused {
		t.Errorf("a missing binary: %v, record %+v; want an infra error", err, rec)
	}
	b.peer.close()
}
