package source

import (
	"context"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
)

// warmPID is the pid of a warm worker that waits in the pool (0: none yet).
func warmPID(t *testing.T, f *fixtureServer) int {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		f.srv.workers.spareMu.Lock()
		for _, w := range f.srv.workers.spare {
			if w.warm {
				pid := w.cmd.Process.Pid
				f.srv.workers.spareMu.Unlock()
				return pid
			}
		}
		f.srv.workers.spareMu.Unlock()
	}
	t.Fatal("no warm worker waits in the pool")
	return 0
}

func scalar(t *testing.T, f *fixtureServer, sql string) string {
	t.Helper()
	resp, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: sql})
	if resp.StatusCode != http.StatusOK || len(out.GetRows()) != 1 {
		t.Fatalf("RunQuery %q: %d %s", sql, resp.StatusCode, body)
	}
	return fmt.Sprint(out.GetRows()[0])
}

// A warm worker that is killed from outside is replaced: the next statement works.
func TestQueryWorkerWarmCrash(t *testing.T) {
	f := isolateFixture(t)
	scalar(t, f, "SELECT 1 AS one")
	pid := warmPID(t, f)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	for i := range 3 {
		scalar(t, f, fmt.Sprintf("SELECT %d AS n", i))
	}
}

// A warm worker that hits its CPU cap ends, and the statement after it works.
func TestQueryWorkerWarmCap(t *testing.T) {
	f := isolateFixture(t)
	old := workerCaps
	defer func() { workerCaps = old }()
	workerCaps = func(l lake.Limits, timeout time.Duration, cpus int) (string, caps) {
		return l.QueryMemory, caps{CPU: time.Second, Life: 30 * time.Second}
	}
	scalar(t, f, "SELECT 1 AS one")
	pid := warmPID(t, f)
	slow := &sourcev1.RunQueryRequest{Sql: "SELECT sum(a.range * b.range) FROM range(100000000) a, range(1000000) b", Timeout: durationpb.New(time.Minute)}
	resp, _, body := f.runQuery(t, slow)
	if resp.StatusCode == http.StatusOK || !strings.Contains(string(body), "CPU time") {
		t.Errorf("runaway on a warm worker: %d %s, want an error naming the CPU time cap", resp.StatusCode, body)
	}
	workerCaps = old
	scalar(t, f, "SELECT 2 AS two")
	if err := syscall.Kill(pid, 0); err == nil {
		// The pid may only be a zombie until the pool reaps it: it must not wait in the pool.
		f.srv.workers.spareMu.Lock()
		defer f.srv.workers.spareMu.Unlock()
		for _, w := range f.srv.workers.spare {
			if w.cmd.Process.Pid == pid {
				t.Errorf("worker %d hit its cap and still waits in the pool", pid)
			}
		}
	}
}

// A warm worker sees the lake as a new crawl published it.
func TestQueryWorkerWarmSnapshot(t *testing.T) {
	f := isolateFixture(t)
	before := scalar(t, f, "SELECT count(*) AS n FROM commits")
	scalar(t, f, "SELECT count(*) AS n FROM commits")
	warmPID(t, f)
	gittest.Commit(t, f.w, "warm.txt", "warm\n", "warm")
	crawlInto(t, f.s, f.w, true)
	if err := f.srv.refresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	after := scalar(t, f, "SELECT count(*) AS n FROM commits")
	if after == before {
		t.Errorf("commits %s before and after a new crawl: a warm worker answered from the old snapshot", after)
	}
}

// A schema read (the Flight SQL schema listing runs one per table) leaves the worker warm:
// the same process answers the next table, instead of one process start each.
func TestQueryWorkerSchemaKeepsWorkerWarm(t *testing.T) {
	f := isolateFixture(t)
	st := f.srv.peek()
	read := func() {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		sch, err := f.srv.workers.Schema(ctx, st.engine, "SELECT * FROM commits")
		if err != nil || len(sch.Fields()) == 0 {
			t.Fatalf("Schema = %v, %v", sch, err)
		}
	}
	read()
	pid := warmPID(t, f)
	for range 5 {
		read()
		if got := warmPID(t, f); got != pid {
			t.Fatalf("warm worker %d after a schema read, want the same process %d", got, pid)
		}
	}
}

// A query right after a crawl sees the new rows: the warm worker is keyed on the lake's
// current manifest, not on the position the gateway has not refreshed yet.
func TestQueryWorkerWarmSnapshotBeforeRefresh(t *testing.T) {
	f := isolateFixture(t)
	before := scalar(t, f, "SELECT count(*) AS n FROM commits")
	scalar(t, f, "SELECT count(*) AS n FROM commits")
	warmPID(t, f)
	gittest.Commit(t, f.w, "fresh.txt", "fresh\n", "fresh")
	crawlInto(t, f.s, f.w, true)
	// No refresh: the gateway still serves the old manifest.
	if after := scalar(t, f, "SELECT count(*) AS n FROM commits"); after == before {
		t.Errorf("commits %s before and after a crawl: the warm worker read the old snapshot", after)
	}
}

// A warm worker that dies before its first frame (here: stopped, handed the statement, then
// killed) is replaced for that statement, which is answered by the retry.
func TestQueryWorkerRetriesWarmDeathBeforeFirstFrame(t *testing.T) {
	f := isolateFixture(t)
	scalar(t, f, "SELECT 1 AS one")
	pid := warmPID(t, f)
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	got := make(chan string, 1)
	go func() { got <- scalar(t, f, "SELECT 42 AS answer") }()
	// Wait until the statement took the stopped worker, then kill it before it can answer.
	taken := func() bool {
		f.srv.workers.spareMu.Lock()
		defer f.srv.workers.spareMu.Unlock()
		return !slices.ContainsFunc(f.srv.workers.spare, func(w *spareWorker) bool { return w.cmd.Process.Pid == pid })
	}
	for end := time.Now().Add(10 * time.Second); !taken() && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
	}
	time.Sleep(50 * time.Millisecond)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case v := <-got:
		if !strings.Contains(v, "42") {
			t.Errorf("answer after the retry = %s, want 42", v)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("no answer after the warm worker died")
	}
}

// A warm worker that dies after its first frame is not retried: the caller gets the error,
// and the statement is not run twice.
func TestQueryWorkerNoRetryAfterFirstFrame(t *testing.T) {
	f := isolateFixture(t)
	scalar(t, f, "SELECT 1 AS one")
	pid := warmPID(t, f)
	st := f.srv.peek()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	first := 0
	err := f.srv.streamIsolated(ctx, st.engine, "SELECT range AS n FROM range(50000000)", 100000000, 1000, false, func(m *sourcev1.StreamQueryResponse) error {
		if len(m.Columns) > 0 {
			first++
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		return nil
	})
	if err == nil {
		t.Fatal("a worker killed after its first frame answered without error")
	}
	if first != 1 {
		t.Errorf("the statement ran %d times, want 1 (no retry after a frame)", first)
	}
}

// A warm worker the kernel stopped for its CPU life is not run again (issue 888); one that
// died early for another reason, or a new one, is as the retry says.
func TestWorkerRetryableSkipsLifeCapKill(t *testing.T) {
	ended := func(sig string) *workerProc {
		cmd := exec.CommandContext(t.Context(), "sh", "-c", "kill -"+sig+" $$")
		waited := cmd.Run()
		p := &workerProc{cmd: cmd, waited: waited, reused: true, caps: caps{Life: time.Hour}}
		p.once.Do(func() {}) // already waited
		return p
	}
	if p := ended("XCPU"); p.retryable() {
		t.Error("a warm worker the kernel stopped for its CPU cap (SIGXCPU) was retried")
	}
	if p := ended("KILL"); !p.retryable() {
		t.Error("a warm worker killed early for another reason was not retried")
	}
	if p := ended("TERM"); !p.retryable() {
		t.Error("a warm worker that ended on a signal before its first frame was not retried")
	}
	p := ended("KILL")
	p.got = true
	if p.retryable() {
		t.Error("a worker that sent a frame was retried")
	}
	p = ended("KILL")
	p.reused = false
	if p.retryable() {
		t.Error("a new worker was retried")
	}
}

// Only a process started with exactly the worker argument is a worker: the gateway, with
// any other arguments, never takes the worker's return or its idle exit (issue 1334).
func TestGatewayIsNeverTheWorker(t *testing.T) {
	for _, args := range [][]string{
		{"ahto"}, {"ahto", "serve"}, {"ahto", "serve", "--listen", "127.0.0.1:8088"},
		{"ahto", WorkerArg, "serve"}, {WorkerArg},
	} {
		if RunQueryWorker(args) {
			t.Errorf("%v was taken for a query worker", args)
		}
	}
}
