package source

import (
	"bytes"
	"context"
	"encoding/gob"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb/duckdbtest"
	"github.com/inorbithr/ahto/src/internal/selectlimits"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/testwait"
)

func isolateFixture(t *testing.T) *fixtureServer {
	t.Helper()
	if !workerSupported {
		t.Skip("query workers need a unix system")
	}
	w := searchFixture(t)
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, true)
	return serveSettings(t, w, s)
}

// A client query that uses more CPU time than its cap ends only its own process: the
// answer says why, and the server answers the next query. Without a worker the runaway
// query would run in the server until its wall timeout, with no CPU cap at all.
func TestQueryWorkerCap(t *testing.T) {
	f := isolateFixture(t)
	if !workers.Load() {
		t.Fatal("the test program does not run query workers")
	}
	old := workerCaps
	defer func() { workerCaps = old }()
	workerCaps = func(l lake.Limits, timeout time.Duration, cpus int) (string, caps) {
		return l.QueryMemory, caps{CPU: time.Second}
	}
	slow := &sourcev1.RunQueryRequest{Sql: "SELECT sum(a.range * b.range) FROM range(100000000) a, range(1000000) b", Timeout: durationpb.New(time.Minute)}
	start := time.Now()
	resp, _, body := f.runQuery(t, slow)
	if resp.StatusCode == http.StatusOK || !strings.Contains(string(body), "CPU time") {
		t.Errorf("runaway RunQuery: %d %s, want an error naming the CPU time cap", resp.StatusCode, body)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("runaway RunQuery took %s, want about the 1s cap", took)
	}
	workerCaps = old
	_, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT 1 AS one"})
	if len(out.GetRows()) != 1 {
		t.Errorf("RunQuery after the worker was stopped: %s", body)
	}
}

// Queries answer the same rows from a worker as in the server's own process, from
// RunQuery and StreamQuery alike.
func TestQueryWorkerSameRows(t *testing.T) {
	f := isolateFixture(t)
	queries := []string{
		"SELECT 1 AS n, 'x' AS s, NULL AS z, true AS b",
		"SELECT * FROM commits ORDER BY 1 LIMIT 5",
		"SELECT author_email, count(*) AS n FROM commits GROUP BY 1 ORDER BY 1",
	}
	run := func(sql string) *sourcev1.RunQueryResponse {
		resp, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: sql, Limit: 3})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("RunQuery %q: %d %s", sql, resp.StatusCode, body)
		}
		return out
	}
	for _, sql := range queries {
		workers.Store(false)
		want := run(sql) // in process: public mode refuses it without a worker
		workers.Store(true)
		got := run(sql)
		if !proto.Equal(want, got) {
			t.Errorf("%q: worker answered %v, in process %v", sql, got, want)
		}
		f.srv.SetPublic(true)
		if pub := run(sql); !proto.Equal(want, pub) {
			t.Errorf("public %q: worker answered %v, in process %v", sql, pub, want)
		}
		f.srv.SetPublic(false)
	}
	workers.Store(false)
	f.srv.SetPublic(true)
	if resp, _, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT 1"}); resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("public mode with no worker: %d %s, want 503", resp.StatusCode, body)
	}
	f.srv.SetPublic(false)
	workers.Store(true)
}

// The gateway gives a query the longest timeout its caller may ask for, and the time of every other call stays (#2188).
func TestQueryCallTime(t *testing.T) {
	l, err := new(Server).Local()
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Times) != 1 || l.Times["RunQuery"] <= selectlimits.MaxTime || l.Timeout != 0 {
		t.Errorf("times %v, and %s for the others", l.Times, l.Timeout)
	}
}

// raceBuilt is true under the race detector, whose runtime reserves far more address space
// than any cap of this test.
var raceBuilt bool

// On Linux a worker that takes more memory than its address space cap is stopped alone,
// and the server answers a resource error and its next query. (macOS does not enforce
// RLIMIT_AS, so the cap there is DuckDB's memory_limit alone.)
func TestQueryWorkerMemoryCap(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("RLIMIT_AS is enforced on Linux only")
	}
	if raceBuilt {
		t.Skip("the race detector reserves more address space than the cap")
	}
	f := isolateFixture(t)
	old := workerCaps
	defer func() { workerCaps = old }()
	// A small margin over the headroom, so that a slow machine reaches the cap well before the
	// query's own timeout.
	workerCaps = func(l lake.Limits, timeout time.Duration, cpus int) (string, caps) {
		return "", caps{CPU: time.Minute, Memory: memoryHeadroom + 256<<20}
	}
	if _, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) FROM commits"}); len(out.GetRows()) != 1 {
		t.Fatalf("a small query under the memory cap: %s", body)
	}
	resp, _, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT list(range) FROM range(2000000000)", Timeout: durationpb.New(time.Minute)})
	if resp.StatusCode == http.StatusOK || !strings.Contains(strings.ToLower(string(body)), "memory") {
		t.Errorf("RunQuery over its memory cap: %d %s, want an error naming memory", resp.StatusCode, body)
	}
	workerCaps = old
	if _, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT 1 AS one"}); len(out.GetRows()) != 1 {
		t.Errorf("RunQuery after the worker was stopped: %s", body)
	}
}

// A client query that writes more temporary data than lake.limits.query_spill is refused with
// the setting's name and a way out, and the server answers the next query. spill_max, which
// index builds share, is far higher here and does not come into it.
func TestQueryWorkerSpillCap(t *testing.T) {
	if !workerSupported {
		t.Skip("query workers need a unix system")
	}
	old := workerCaps
	defer func() { workerCaps = old }()
	workerCaps = func(l lake.Limits, timeout time.Duration, cpus int) (string, caps) {
		_, c := old(l, timeout, cpus)
		return "128MiB", c
	}
	// About 200 MB of distinct text: more than the memory, so it goes to disk.
	req := &sourcev1.RunQueryRequest{Sql: "SELECT count(*) FROM (SELECT DISTINCT range::VARCHAR || repeat('x', 40) FROM range(4000000))", Timeout: durationpb.New(time.Minute)}
	serve := func(spill string) *fixtureServer {
		w := searchFixture(t)
		var s lake.Settings
		s.SetDefaults()
		s.Dir = filepath.Join(t.TempDir(), "lake")
		s.Limits.QueryThreads, s.Limits.SpillMax, s.Limits.QuerySpill = 2, "4GB", spill
		crawlInto(t, s, w, true)
		return serveSettings(t, w, s)
	}
	f := serve("32MB")
	resp, _, body := f.runQuery(t, req)
	if resp.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(body), "lake.limits.query_spill") {
		t.Errorf("RunQuery over its spill cap: %d %s, want a refusal naming lake.limits.query_spill", resp.StatusCode, body)
	}
	if _, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) FROM commits"}); len(out.GetRows()) != 1 {
		t.Errorf("RunQuery after the refusal: %s", body)
	}
	// The same query with room answers: the cap refused it, nothing else.
	if _, out, body := serve("2GB").runQuery(t, req); len(out.GetRows()) != 1 {
		t.Errorf("RunQuery with room to spill: %s", body)
	}
}

// A worker whose resident memory passes its cap is stopped alone, with a resource error that
// names memory, also where RLIMIT_AS does not apply (macOS) and for memory the engine does not
// hold (the Go heap, the Arrow buffers). The test worker holds 1 GiB of Go memory.
func TestQueryWorkerRSSCap(t *testing.T) {
	f := isolateFixture(t)
	old := workerCaps
	defer func() { workerCaps = old }()
	workerCaps = func(l lake.Limits, timeout time.Duration, cpus int) (string, caps) {
		return "", caps{CPU: time.Minute, RSS: 600 << 20}
	}
	t.Setenv("LC_AHTO_TEST_HOG", "1024")
	resp, _, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: runaway, Timeout: durationpb.New(15 * time.Second)})
	if resp.StatusCode == http.StatusOK || !strings.Contains(string(body), "needs more memory than its cap allows") {
		t.Errorf("RunQuery over its RSS cap: %d %s, want the memory cap error", resp.StatusCode, body)
	}
	workerCaps = old
	t.Setenv("LC_AHTO_TEST_HOG", "")
	if _, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT 1 AS one"}); len(out.GetRows()) != 1 {
		t.Errorf("RunQuery after the worker was stopped: %s", body)
	}
}

// runaway is a query that uses CPU time until it is stopped.
const runaway = "SELECT sum(a.range * b.range) FROM range(100000000) a, range(1000000) b"

// capCPU gives every worker of the test a CPU cap of one second.
func capCPU(t *testing.T) {
	t.Helper()
	old := workerCaps
	t.Cleanup(func() { workerCaps = old })
	workerCaps = func(l lake.Limits, timeout time.Duration, cpus int) (string, caps) {
		return l.QueryMemory, caps{CPU: time.Second}
	}
}

// The Arrow query route, a function's SQL and a query of the run views all run in a
// worker: each one a runaway query is stopped by the CPU cap, which only a worker has.
func TestQueryWorkerEveryPath(t *testing.T) {
	duckdbtest.NeedArrow(t)
	f := newRunFixture(t)
	capCPU(t)
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()

	ans, body := f.get(t, "/arrow/v1/"+repo+"/query?"+url.Values{"sql": {runaway}, "timeout": {"1m"}}.Encode())
	if ans.StatusCode == http.StatusOK || !strings.Contains(string(body), "CPU time") {
		t.Errorf("Arrow route: %d %s, want an error naming the CPU time cap", ans.StatusCode, body)
	}
	rr, err := f.srv.FunctionSQL().QueryArrow(t.Context(), runaway)
	if err == nil {
		for rr.Next() {
		}
		err = rr.Err()
		rr.Release()
	}
	if err == nil || !strings.Contains(err.Error(), "CPU time") {
		t.Errorf("function SQL: %v, want an error naming the CPU time cap", err)
	}
	ans, _, body = f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) FROM runs, (" + runaway + ")", Timeout: durationpb.New(time.Minute)})
	if ans.StatusCode == http.StatusOK || !strings.Contains(string(body), "CPU time") {
		t.Errorf("run view query: %d %s, want an error naming the CPU time cap", ans.StatusCode, body)
	}
	// The worker answers the rows of the views, and the gate still decides.
	ans, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) AS n FROM runs"})
	if got := fmt.Sprint(out.GetRows()); ans.StatusCode != http.StatusOK || !strings.Contains(got, "2") {
		t.Errorf("run view rows from a worker: %d %s", ans.StatusCode, body)
	}
	f.deny.Store(true)
	if ans, _, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) FROM runs"}); ans.StatusCode != http.StatusForbidden {
		t.Errorf("a non-admin's run view query: %d %s, want 403", ans.StatusCode, body)
	}
}

// The workers together stay within lake.limits.query_memory, and at most
// lake.limits.query_running run at once, in every mode.
func TestQueryWorkerBounds(t *testing.T) {
	l := lake.Limits{QueryMemory: "8GiB", QueryRunning: 4}
	old := hostMemory
	defer func() { hostMemory = old }()
	hostMemory = func() uint64 { return 64 << 30 } // 8GiB and its stage share fit half of the host
	memory, c := workerCaps(l, time.Second, 4)
	if memory != "2097152KiB" {
		t.Errorf("a worker's memory is %s, want a quarter of 8GiB", memory)
	}
	if want := uint64(2<<30)*3/2 + memoryHeadroom; c.Memory != want {
		t.Errorf("a worker's address space cap is %d, want %d", c.Memory, want)
	}
	// On an 8 GiB host query_memory and the stage share are cut to half of it (2.67 GiB and
	// 1.33 GiB), so the workers together stay within the cut value; the address space cap keeps
	// its 4 GiB of headroom.
	hostMemory = func() uint64 { return 8 << 30 }
	memory, c = workerCaps(l, time.Second, 4)
	if memory != "699050KiB" {
		t.Errorf("a worker's memory on an 8 GiB host is %s, want a quarter of 2.67 GiB", memory)
	}
	if want := uint64(699050<<10)*3/2 + memoryHeadroom; c.Memory < want || c.Memory > want+2048 { // the size is rounded to KiB
		t.Errorf("a worker's address space cap on an 8 GiB host is %d, want %d", c.Memory, want)
	}
	hostMemory = func() uint64 { return 64 << 30 }
	if got := workerSlots(l); got != 4 {
		t.Errorf("worker slots %d, want 4", got)
	}

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	s.Limits.QueryRunning, s.Limits.QueryWait = 1, time.Millisecond
	w := searchFixture(t)
	crawlInto(t, s, w, true)
	f := serveSettings(t, w, s)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) FROM range(3000000000)", Timeout: durationpb.New(3 * time.Second)})
	}()
	testwait.Eventually(t, "the first query holds the worker slot", func() bool { return len(f.srv.workers.places) > 0 })
	ans, _, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT 1"})
	if ans.StatusCode != http.StatusTooManyRequests || !strings.Contains(string(body), "too many queries") {
		t.Errorf("a second worker while the one slot is taken: %d %s, want 429", ans.StatusCode, body)
	}
	<-done
}

// A timeout that ends before the worker process has started is the client's timeout (504),
// not an internal error: under load a 50ms timeout can run out inside exec.
func TestQueryWorkerTimeoutBeforeStart(t *testing.T) {
	f := isolateFixture(t)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	p, err := f.srv.workers.startWorker(ctx, workerRequest{})
	if err == nil {
		p.close()
		t.Fatal("startWorker with an expired deadline started a worker")
	}
	if got := grpcstatus.Code(err); got != codes.DeadlineExceeded {
		t.Errorf("startWorker past its deadline: %v, want DeadlineExceeded", err)
	}
	if !strings.Contains(err.Error(), "the query could not start its process") {
		t.Errorf("startWorker past its deadline: %v, lost the message", err)
	}
	if len(f.srv.workers.places) != 0 {
		t.Errorf("the worker slot was not given back")
	}
}

// A stream the client cancels kills its worker.
func TestStreamQueryCancelKillsWorker(t *testing.T) {
	f := isolateFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url+"/v1/source/query/stream?"+url.Values{"sql": {runaway}, "timeout": {"60s"}}.Encode(), nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		resp, err := fixtureClient.Do(req)
		if err != nil {
			return
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			b, _ := io.ReadAll(resp.Body)
			t.Logf("stream: %d %s", resp.StatusCode, b)
		}
	}()
	// Spare workers wait next to the query's own, so the query's worker is the one past them.
	wait := func(running bool) bool {
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if (len(f.srv.workers.places) > 0 && len(childPIDs(t)) > spares) == running {
				return true
			}
		}
		return false
	}
	if !wait(true) {
		t.Fatal("the stream's worker did not start")
	}
	cancel()
	if !wait(false) {
		t.Errorf("the worker still runs after its stream was cancelled: %v", childPIDs(t))
	}
}

// After a query, spare workers wait, one of them warm: the worker that answered, with its
// lake open. The next query is answered by that same process, and Close ends those still
// waiting.
func TestQueryWorkerSpare(t *testing.T) {
	f := isolateFixture(t)
	one := func(sql string) {
		t.Helper()
		resp, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: sql})
		if resp.StatusCode != http.StatusOK || len(out.GetRows()) != 1 {
			t.Fatalf("RunQuery %q: %d %s", sql, resp.StatusCode, body)
		}
	}
	// waiting is the pids of the workers that wait, and the one of the warm worker (0: none).
	waiting := func() (map[int]bool, int) {
		f.srv.workers.spareMu.Lock()
		defer f.srv.workers.spareMu.Unlock()
		pids, warm := map[int]bool{}, 0
		for _, w := range f.srv.workers.spare {
			pids[w.cmd.Process.Pid] = true
			if w.warm {
				warm = w.cmd.Process.Pid
			}
		}
		return pids, warm
	}
	full := func() (map[int]bool, int) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if pids, warm := waiting(); len(pids) == spares && warm != 0 {
				return pids, warm
			}
		}
		pids, warm := waiting()
		t.Fatalf("%d spare workers wait (warm %d), want %d with a warm one", len(pids), warm, spares)
		return nil, 0
	}
	one("SELECT 1 AS one")
	before, warm := full()
	one("SELECT 2 AS two")
	after, warm2 := full()
	if warm2 != warm {
		t.Errorf("the warm worker was %d, then %d: want the next query answered by the same process", warm, warm2)
	}
	for pid := range before {
		if !after[pid] {
			t.Errorf("spares before %v, after %v: a warm worker answers and leaves the others", before, after)
		}
	}
	if err := f.srv.Close(); err != nil {
		t.Fatal(err)
	}
	if pids, _ := waiting(); len(pids) != 0 {
		t.Errorf("%d spare workers wait after Close", len(pids))
	}
	for _, pid := range childPIDs(t) {
		if p, _ := strconv.Atoi(pid); after[p] {
			t.Errorf("spare worker %d still runs after Close", p)
		}
	}
}

// childPIDs are the processes the test program started and that still run.
func childPIDs(t *testing.T) []string {
	t.Helper()
	out, _ := exec.CommandContext(t.Context(), "pgrep", "-P", strconv.Itoa(os.Getpid())).Output()
	return strings.Fields(string(out))
}

// A worker whose parent is killed ends on its own.
func TestQueryWorkerEndsWithParent(t *testing.T) {
	if !workerSupported {
		t.Skip("query workers need a unix system")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(t.TempDir(), "worker.pid")
	parent := exec.CommandContext(t.Context(), exe)
	parent.Env = append(os.Environ(), "AHTO_TEST_FAKE_PARENT="+pidFile)
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = parent.Process.Kill(); _ = parent.Wait() })
	var pid int
	for end := time.Now().Add(20 * time.Second); pid == 0 && time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
	}
	if pid == 0 {
		t.Fatal("the fake parent did not start a worker")
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the worker is not running: %v", err)
	}
	_ = parent.Process.Kill()
	_ = parent.Wait()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if processGone(t, pid) {
			return
		}
	}
	t.Errorf("the worker %d still runs after its parent was killed", pid)
}

// processGone reports whether pid no longer runs. A zombie that nobody reaped, as in a
// container without an init process, counts as gone.
func processGone(t *testing.T, pid int) bool {
	t.Helper()
	if syscall.Kill(pid, 0) != nil {
		return true
	}
	out, err := exec.CommandContext(t.Context(), "ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

// fakeParent is the test program as the parent of a worker that runs until it is stopped,
// for TestQueryWorkerEndsWithParent: it writes the worker's process id to path and waits
// to be killed.
func fakeParent(path string) {
	var s lake.Settings
	s.SetDefaults()
	s.Dir, _ = os.MkdirTemp("", "lake")
	req := workerRequest{Mode: modeRows, RunsOnly: true, Settings: s, SQL: runaway, Rows: 10, Chunk: 10, Timeout: time.Minute, Parent: os.Getpid()}
	var in bytes.Buffer
	if err := gob.NewEncoder(&in).Encode(req); err != nil {
		os.Exit(2)
	}
	exe, _ := os.Executable()
	cmd := workerCommand(context.Background(), exe, os.Environ())
	cmd.Stdin = &in
	if err := cmd.Start(); err != nil {
		os.Exit(2)
	}
	_ = os.WriteFile(path, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600)
	select {}
}
