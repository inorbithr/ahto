package check

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestDefaultJobs(t *testing.T) {
	for _, c := range []struct {
		ci         bool
		cpus, want int
	}{
		{true, 14, 14}, {true, 1, 1},
		{false, 14, 3}, {false, 16, 4}, {false, 4, 1}, {false, 2, 1}, {false, 1, 1},
		{false, 32, 8}, {false, 48, 8}, {false, 128, 8}, {true, 48, 48},
	} {
		if got := defaultJobs(c.ci, c.cpus); got != c.want {
			t.Errorf("defaultJobs(%v, %d) = %d, want %d", c.ci, c.cpus, got, c.want)
		}
	}
}

func TestProcsFor(t *testing.T) {
	for _, c := range []struct{ cpus, jobs, want int }{
		{14, 3, 4}, {16, 4, 4}, {14, 14, 2}, {4, 1, 4}, {14, 0, 14}, {2, 8, 2},
	} {
		if got := procsFor(c.cpus, c.jobs); got != c.want {
			t.Errorf("procsFor(%d, %d) = %d, want %d", c.cpus, c.jobs, got, c.want)
		}
	}
}

func TestEnvironProcs(t *testing.T) {
	base := []string{"PATH=/bin", "HOME=/h"}
	r := &Repo{Env: base, Procs: 4}
	if got := r.environ(); !slices.Contains(got, "GOMAXPROCS=4") || len(got) != 3 {
		t.Errorf("environ() = %q, want GOMAXPROCS=4 added", got)
	}
	if len(base) != 2 {
		t.Errorf("environ() changed the caller's slice: %q", base)
	}
	r.Env = append(slices.Clone(base), "GOMAXPROCS=1")
	if got := r.environ(); slices.Contains(got, "GOMAXPROCS=4") {
		t.Errorf("environ() = %q, want the caller's GOMAXPROCS kept", got)
	}
	r = &Repo{Env: base}
	if got := r.environ(); len(got) != 2 {
		t.Errorf("environ() with Procs 0 = %q, want it unchanged", got)
	}
}

func TestShareMachineInCI(t *testing.T) {
	t.Setenv("CI", "true")
	r := &Repo{}
	r.ShareMachine(3)
	if r.Procs != 0 {
		t.Errorf("Procs = %d in CI, want 0", r.Procs)
	}
}

// `ahto check jobs` prints DefaultJobs, which mise.toml's check task passes to mise as -j.
func TestJobsCommand(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := Main(t.Context(), []string{"jobs"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if got, want := strings.TrimSpace(out.String()), strconv.Itoa(DefaultJobs()); got != want {
		t.Errorf("jobs printed %q, want %q", got, want)
	}
}
