package source

import (
	"context"
	"fmt"
	"net/http"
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
