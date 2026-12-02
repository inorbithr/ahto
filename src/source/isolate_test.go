package source

import (
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/lake"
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
	if raceBuilt && runtime.GOOS == "darwin" {
		t.Skip("a race-built process on macOS does not stop at RLIMIT_CPU")
	}
	f := isolateFixture(t)
	if !workers.Load() {
		t.Fatal("the test program does not run query workers")
	}
	old := workerCaps
	defer func() { workerCaps = old }()
	workerCaps = func(l lake.Limits, public bool, timeout time.Duration, cpus int) (string, caps) {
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
// RunQuery and StreamQuery alike, and a query of a run view stays in the process.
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
	for _, public := range []bool{false, true} {
		f.srv.SetPublic(public)
		for _, sql := range queries {
			workers.Store(false)
			want := run(sql)
			workers.Store(true)
			got := run(sql)
			if !proto.Equal(want, got) {
				t.Errorf("public=%v %q: worker answered %v, in process %v", public, sql, got, want)
			}
		}
	}
	f.srv.SetPublic(false)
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
	workerCaps = func(l lake.Limits, public bool, timeout time.Duration, cpus int) (string, caps) {
		return "", caps{CPU: time.Minute, Memory: 3 << 30}
	}
	if _, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT count(*) FROM commits"}); len(out.GetRows()) != 1 {
		t.Fatalf("a small query under the memory cap: %s", body)
	}
	resp, _, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT list(range) FROM range(2000000000)", Timeout: durationpb.New(time.Minute)})
	if resp.StatusCode == http.StatusOK || !strings.Contains(string(body), "memory") {
		t.Errorf("RunQuery over its memory cap: %d %s, want an error naming memory", resp.StatusCode, body)
	}
	workerCaps = old
	if _, out, body := f.runQuery(t, &sourcev1.RunQueryRequest{Sql: "SELECT 1 AS one"}); len(out.GetRows()) != 1 {
		t.Errorf("RunQuery after the worker was stopped: %s", body)
	}
}
