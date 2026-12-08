package query

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/lake"
)

// threadsOf opens an engine with the run views for settings s and returns DuckDB's thread
// count, with the log it wrote.
func threadsOf(t *testing.T, s lake.Settings) (string, string) {
	t.Helper()
	logged.Clear()
	var out bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&out)
	t.Cleanup(func() { log.Logger = old })
	e, err := OpenRuns(t.Context(), s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(t.Context(), "SELECT current_setting('threads')::VARCHAR")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string // the tmpfs warning depends on the host's /tmp, not on threads
	for _, l := range strings.SplitAfter(out.String(), "\n") {
		if !strings.Contains(l, "on a tmpfs") {
			lines = append(lines, l)
		}
	}
	return res.Rows[0][0].(string), strings.Join(lines, "")
}

// Every engine opens with the thread count lake.Limits.EngineThreads derives from its
// memory limit and the CPUs, and says so in one line with the rule that chose it; the
// setting lake.limits.query_threads wins. Before, nothing set it and DuckDB used every core.
func TestEngineThreadsOpen(t *testing.T) {
	prev := runtime.GOMAXPROCS(8)
	defer runtime.GOMAXPROCS(prev)
	var s lake.Settings
	s.SetDefaults()
	s.Limits.QueryMemory = "512MiB" // holds two threads at 256 MiB each

	got, logs := threadsOf(t, s)
	if got != "2" {
		t.Errorf("derived threads = %s, want 2 (512MiB, 8 CPUs)", got)
	}
	for _, want := range []string{`"message":"query: engine threads"`, `"threads":2`, `"procs":8`, `"chosen_by":"memory"`, `"memory_limit":"512MiB"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("log %q misses %s", logs, want)
		}
	}
	if n := strings.Count(logs, "\n"); n != 1 {
		t.Errorf("%d log lines, want 1: %q", n, logs)
	}

	s.Limits.QueryMemory = "64GB"
	if got, logs = threadsOf(t, s); got != "8" || !strings.Contains(logs, `"chosen_by":"cpus"`) {
		t.Errorf("a big limit: threads %s, log %q; want 8 by cpus", got, logs)
	}

	s.Limits.QueryThreads = 3
	if got, logs = threadsOf(t, s); got != "3" || !strings.Contains(logs, `"chosen_by":"setting"`) || !strings.Contains(logs, `"threads":3`) {
		t.Errorf("an explicit setting: threads %s, log %q; want 3 by setting", got, logs)
	}
}
