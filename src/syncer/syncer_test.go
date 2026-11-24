package syncer

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/0x19/ahto/src/crawl"
	"github.com/0x19/ahto/src/git/gittest"
	"github.com/0x19/ahto/src/lake"
)

func settings(t *testing.T) lake.Settings {
	t.Helper()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	return s
}

func newSyncer(t *testing.T, s lake.Settings) *Syncer {
	t.Helper()
	y, err := New(s, Options{Version: "test", Logger: zerolog.Nop(), Tick: time.Hour, LockWait: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(y.Close)
	return y
}

// wait polls a job until it is no longer active.
func wait(t *testing.T, y *Syncer, id string) Job {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := y.Job(id)
		if !ok {
			t.Fatalf("job %s is gone", id)
		}
		if !j.Active() {
			return j
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %s did not finish", id)
	return Job{}
}

func TestSchedule(t *testing.T) {
	dir := t.TempDir()
	s, err := loadSchedule(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.set("r1", time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := s.set("r2", 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	if err := s.set("r1", 0); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []time.Duration{time.Second, MaxInterval + time.Second, -time.Minute} {
		if err := s.set("r3", bad); err == nil {
			t.Errorf("interval %s was accepted", bad)
		}
	}
	again, err := loadSchedule(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := again.all()
	if len(got) != 1 || got["r2"] != 2*time.Hour {
		t.Fatalf("schedule after reload = %v, want r2 every 2h only", got)
	}
}

func TestAddRefusals(t *testing.T) {
	y := newSyncer(t, settings(t))
	hour, second := time.Hour, time.Second
	for name, req := range map[string]AddRequest{
		"empty":    {},
		"depth":    {URL: "https://example.com/a/b", Depth: -1},
		"interval": {URL: "https://example.com/a/b", Interval: &second},
		"relative": {URL: "some/folder", Interval: &hour},
	} {
		if _, err := y.Add(req); !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrLocalRefused) {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
	}
	if _, err := y.Add(AddRequest{URL: t.TempDir()}); !errors.Is(err, ErrLocalRefused) {
		t.Errorf("a folder while local folders are off: err = %v, want ErrLocalRefused", err)
	}
	y.AllowLocal(true)
	if _, err := y.Add(AddRequest{URL: "not/absolute"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a relative folder: err = %v, want ErrInvalid", err)
	}
	if _, err := y.Sync(t.Context(), "nothing"); !errors.Is(err, ErrNotFound) {
		t.Errorf("sync with no lake: err = %v, want ErrNotFound", err)
	}
}

// TestJobs adds a folder with a schedule, syncs it after a new commit and again with
// nothing new, lets the schedule queue it, and removes it.
func TestJobs(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "README.md", "one\n", "first")
	s := settings(t)
	y := newSyncer(t, s)
	y.AllowLocal(true)
	y.Start()

	hour := time.Hour
	j, err := y.Add(AddRequest{URL: src, Interval: &hour})
	if err != nil {
		t.Fatal(err)
	}
	if j.Kind != KindAdd || j.Trigger != TriggerManual {
		t.Fatalf("queued job = %+v", j)
	}
	j = wait(t, y, j.ID)
	if j.State != StateDone || j.Result == nil || j.Result.Status != crawl.StatusPublished || j.Repo == "" {
		t.Fatalf("add finished as %+v", j)
	}
	repo := j.Repo
	if got := y.Interval(repo); got != time.Hour {
		t.Fatalf("interval after add = %s, want 1h", got)
	}

	gittest.Commit(t, src, "README.md", "two\n", "second")
	j, err = y.Sync(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := y.Sync(t.Context(), repo); err != nil || (again.ID != j.ID && again.Active()) {
		t.Fatalf("a second sync while one is queued = %+v, %v; want the same job", again, err)
	}
	j = wait(t, y, j.ID)
	if j.State != StateDone || j.Result.NewCommits != 1 {
		t.Fatalf("sync after one commit = %+v", j)
	}
	j, _ = y.Sync(t.Context(), repo)
	if j = wait(t, y, j.ID); j.Result == nil || j.Result.Status != crawl.StatusUnchanged {
		t.Fatalf("sync with nothing new = %+v", j)
	}
	if n := len(y.Jobs(repo)); n != 3 {
		t.Fatalf("jobs of the repository = %d, want 3", n)
	}

	l, err := lake.Open(t.Context(), s, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	last, err := LastRuns(l)
	_ = l.Close()
	if err != nil {
		t.Fatal(err)
	}
	next := y.Next(repo, last[repo])
	if want := micros(last[repo].FinishedTS).Add(time.Hour); !next.Equal(want) {
		t.Fatalf("next sync = %s, want %s", next, want)
	}
	y.tick(next.Add(-time.Second))
	if _, busy := y.ActiveJob(repo); busy {
		t.Fatal("the schedule queued a sync before it was due")
	}
	y.tick(next.Add(time.Second))
	scheduled, busy := y.ActiveJob(repo)
	if !busy || scheduled.Trigger != TriggerSchedule {
		t.Fatalf("the schedule did not queue a sync when due: %+v", scheduled)
	}
	wait(t, y, scheduled.ID)

	row, err := y.Remove(t.Context(), repo)
	if err != nil || row.RepoID != repo {
		t.Fatalf("remove = %+v, %v", row, err)
	}
	if y.Interval(repo) != 0 {
		t.Fatal("the schedule outlived the repository")
	}
	if _, err := y.Sync(t.Context(), repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sync after remove: err = %v, want ErrNotFound", err)
	}
	if _, err := y.Remove(t.Context(), repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a second remove: err = %v, want ErrNotFound", err)
	}
}
