package restartlog

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/internal/sysmem"
	"github.com/inorbithr/ahto/src/safego"
	"github.com/rs/zerolog"
)

// clock is a settable clock.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func start(t *testing.T, path string, c *clock, cg sysmem.Cgroup) (*Run, Report) {
	t.Helper()
	r, rep, err := Begin(path, Options{Now: c.now, Cgroup: func() sysmem.Cgroup { return cg }, Linux: true})
	if err != nil {
		t.Fatal(err)
	}
	return r, rep
}

// Four quick starts with no clean stop in between: the fourth is a loop, says so, and carries
// the count and the time the last run was last seen.
func TestLoopWithoutCleanStop(t *testing.T) {
	path := filepath.Join(t.TempDir(), File)
	c := &clock{time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	var rep Report
	for i := range 4 {
		r, got := start(t, path, c, sysmem.Cgroup{})
		rep = got
		if i < 3 && got.Loop {
			t.Errorf("start %d is a loop: %+v", i+1, got)
		}
		r.Abandon() // killed: no clean stop
		c.t = c.t.Add(12 * time.Second)
	}
	if !rep.Loop || rep.Recent != 3 || rep.LastUncleanText() == "" {
		t.Fatalf("report = %+v, want a loop of 3 recent starts", rep)
	}
	msg := rep.Message()
	for _, want := range []string{"startup: restarted 4 times in 10 minutes without a clean stop; last run lived", "no container memory limit", "--memory", "AHTO_LAKE_LIMITS_QUERY_MEMORY", "AHTO_LAKE_LIMITS_SEARCH_MEMORY", "GOMEMLIMIT"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
}

// A clean stop resets the count: the next start sees none.
func TestCleanStopResets(t *testing.T) {
	path := filepath.Join(t.TempDir(), File)
	c := &clock{time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	for range 3 {
		r, _ := start(t, path, c, sysmem.Cgroup{})
		r.Abandon()
		c.t = c.t.Add(time.Second)
	}
	r, rep := start(t, path, c, sysmem.Cgroup{})
	if !rep.Loop {
		t.Fatalf("no loop before the stop: %+v", rep)
	}
	if err := r.Stop(); err != nil {
		t.Fatal(err)
	}
	r, rep = start(t, path, c, sysmem.Cgroup{})
	defer r.Abandon()
	if rep.Loop || rep.Recent != 0 || rep.Unclean() {
		t.Errorf("after a clean stop: %+v", rep)
	}
}

// Starts older than the window do not count, and the record never holds more than MaxStarts.
func TestWindowAndBound(t *testing.T) {
	path := filepath.Join(t.TempDir(), File)
	c := &clock{time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	for range 3 {
		r, _ := start(t, path, c, sysmem.Cgroup{})
		r.Abandon()
		c.t = c.t.Add(11 * time.Minute)
	}
	if r, rep := start(t, path, c, sysmem.Cgroup{}); rep.Loop || rep.Recent != 0 {
		t.Errorf("starts 11 minutes apart: %+v", rep)
	} else {
		r.Abandon()
	}
	for range 100 {
		r, _ := start(t, path, c, sysmem.Cgroup{})
		r.Abandon()
		c.t = c.t.Add(time.Second)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), "T"); n > MaxStarts+4 || len(b) > 2048 {
		t.Errorf("record of %d bytes after 100 starts", len(b))
	}
	if left, _ := filepath.Glob(path + "*"); len(left) != 1 {
		t.Errorf("files left beside the record: %v", left)
	}
}

// A cgroup whose oom_kill rose names the cgroup OOM; a last run seen at its limit names a likely one.
func TestCgroupOOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), File)
	c := &clock{time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	var rep Report
	for i := range 4 {
		r, got := start(t, path, c, sysmem.Cgroup{Limit: 300 << 20, Current: 299 << 20, OOMKill: uint64(i)})
		rep = got
		r.Abandon()
		c.t = c.t.Add(12 * time.Second)
	}
	if !rep.OOMRose || !strings.Contains(rep.Message(), "out-of-memory kills") || strings.Contains(rep.Message(), "no container memory limit") {
		t.Errorf("message = %q", rep.Message())
	}
	// Same loop, but a fresh cgroup each start (a container made anew): the last record shows the limit was reached.
	path = filepath.Join(t.TempDir(), File)
	for range 4 {
		r, got := start(t, path, c, sysmem.Cgroup{Limit: 300 << 20, Current: 299 << 20})
		rep = got
		r.Abandon()
		c.t = c.t.Add(12 * time.Second)
	}
	if rep.OOMRose || !strings.Contains(rep.Message(), "most likely killed it for memory") {
		t.Errorf("message = %q", rep.Message())
	}
}

// A damaged record is no record.
func TestBadRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), File)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &clock{time.Now()}
	r, rep := start(t, path, c, sysmem.Cgroup{})
	defer r.Abandon()
	if rep.Loop || rep.Unclean() {
		t.Errorf("report = %+v", rep)
	}
}

// A record is a running gateway's only while its beat is fresh and its process exists.
func TestRecordedListen(t *testing.T) {
	path := filepath.Join(t.TempDir(), File)
	c := &clock{time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)}
	r, _, err := Begin(path, Options{Now: c.now, Cgroup: func() sysmem.Cgroup { return sysmem.Cgroup{} }, Listen: "127.0.0.1:9000"})
	if err != nil {
		t.Fatal(err)
	}
	r.Abandon() // killed: no clean stop
	up := func(int) bool { return true }
	if got := RecordedListen(path, c.t.Add(2*time.Second), up); got != "127.0.0.1:9000" {
		t.Errorf("fresh record: %q", got)
	}
	if got := RecordedListen(path, c.t.Add(time.Minute), up); got != "" {
		t.Errorf("record a minute after the last beat: %q", got)
	}
	if got := RecordedListen(path, c.t.Add(time.Second), func(int) bool { return false }); got != "" {
		t.Errorf("record of a process that is gone: %q", got)
	}
}

// An unclean end with no OOM and no memory pressure still gets a cause line, and without the
// machine's count that line rules nothing out (issue 1334).
func TestCauseWithoutOOM(t *testing.T) {
	path := filepath.Join(t.TempDir(), File)
	c := &clock{time.Date(2026, 12, 9, 1, 35, 0, 0, time.UTC)}
	cg := sysmem.Cgroup{Limit: 4000 << 20, Current: 1000 << 20}
	r, _ := start(t, path, c, cg)
	r.Abandon()
	_, rep := start(t, path, c, cg)
	if !rep.Unclean() || !strings.Contains(rep.Cause(), "does not rule memory out") {
		t.Errorf("cause = %q", rep.Cause())
	}
}

// The kernel's count for the whole machine names a memory kill the new container's own count
// cannot show, and rules one out when it did not rise; it compares only within one boot.
func TestCauseFromTheMachine(t *testing.T) {
	const quiet, full = 1000 << 20, 3900 << 20
	for _, tc := range []struct {
		name     string
		held     uint64
		was, now uint64
		wasBoot  string
		nowBoot  string
		want     string
	}{
		{"killed with the machine", quiet, 4, 5, "a", "a", "killed programs for memory (1 of them) on this machine"},
		{"no kill anywhere", quiet, 4, 4, "a", "a", "killed no program for memory on this machine"},
		{"at its limit and a kill", full, 4, 5, "a", "a", "most likely killed it for memory"},
		{"at its limit and no kill anywhere", full, 4, 4, "a", "a", "killed no program for memory on this machine"},
		{"the machine was started again", quiet, 4, 9, "a", "b", "the machine was started again"},
		{"a record from before the count", quiet, 0, 9, "", "b", "does not rule memory out"},
		{"the count cannot be read now", quiet, 4, 0, "a", "", "does not rule memory out"},
		{"the count went back", quiet, 4, 3, "a", "a", "does not rule memory out"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), File)
			c := &clock{time.Date(2026, 12, 23, 2, 15, 0, 0, time.UTC)}
			r, _ := start(t, path, c, sysmem.Cgroup{Limit: 4000 << 20, Current: tc.held, MachineOOMKill: tc.was, Boot: tc.wasBoot})
			r.Abandon()
			r, rep := start(t, path, c, sysmem.Cgroup{Limit: 4000 << 20, Current: 1 << 20, MachineOOMKill: tc.now, Boot: tc.nowBoot})
			r.Abandon()
			if got := rep.Cause(); !strings.Contains(got, tc.want) {
				t.Errorf("cause = %q, want %q in it", got, tc.want)
			}
		})
	}
}

// Importing restartlog installs PanicText as safego's redactor: the panic line is built
// with its URL password masked.
func TestSafegoUsesPanicText(t *testing.T) {
	var buf bytes.Buffer
	safego.LogPanic(zerolog.New(&buf), "t", "dial https://user:hunter2secret@example.com/x failed", nil)
	out := buf.String()
	if strings.Contains(out, "hunter2secret") || !strings.Contains(out, "example.com") {
		t.Errorf("panic text not redacted through PanicText: %s", out)
	}
}
