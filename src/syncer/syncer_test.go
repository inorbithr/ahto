package syncer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/parse"
	"github.com/inorbithr/ahto/src/query"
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
	j, _ := watch(t, y, id)
	return j
}

// watch waits for the job like wait and returns the steps it saw the job on, in order.
func watch(t *testing.T, y *Syncer, id string) (Job, []Step) {
	t.Helper()
	var steps []Step
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		j, ok := y.Job(id)
		if !ok {
			t.Fatalf("job %s is gone", id)
		}
		if !j.Active() {
			return j, steps
		}
		if st := j.Step; st != nil && (len(steps) == 0 || *st != steps[len(steps)-1]) {
			steps = append(steps, *st)
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("job %s did not finish", id)
	return Job{}, nil
}

func TestSchedule(t *testing.T) {
	dir := t.TempDir()
	s, err := loadSchedule(dir, 5*time.Minute)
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
	again, err := loadSchedule(dir, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]time.Duration{"r1": 0, "r2": 2 * time.Hour, "r3": 5 * time.Minute} {
		if got := again.interval(id); got != want {
			t.Errorf("after reload %s = %s, want %s", id, got, want)
		}
	}
	if err := again.drop("r1"); err != nil || again.interval("r1") != 5*time.Minute {
		t.Fatalf("r1 after drop = %s, %v; want the default", again.interval("r1"), err)
	}

	// Another process (ahto crawl --sync-every) writes the file while this schedule is
	// loaded: the schedule reads it, and its own next write keeps that entry.
	if err := StoreInterval(dir, "r9", 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	if got := again.interval("r9"); got != 10*time.Minute {
		t.Fatalf("r9 written by another process = %s, want 10m", got)
	}
	if err := again.set("r2", time.Hour); err != nil {
		t.Fatal(err)
	}
	if third, err := loadSchedule(dir, 0); err != nil || third.interval("r9") != 10*time.Minute || third.interval("r2") != time.Hour {
		t.Fatalf("after both wrote: r9 %s, r2 %s, %v", third.interval("r9"), third.interval("r2"), err)
	}

	// With no default, only a repository with its own interval keeps the clock going.
	off, err := loadSchedule(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if off.active() || off.interval("r1") != 0 {
		t.Fatal("a schedule with no default and no entries is active")
	}
	if err := off.set("r1", time.Hour); err != nil || !off.active() {
		t.Fatalf("one entry of 1h: active = %v, %v", off.active(), err)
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

// With local_roots set, Add takes a folder only within a root; one outside is refused with
// ErrOutsideRoots even though local folders are allowed (atlas/studies/0036 finding #2).
func TestAddLocalRoots(t *testing.T) {
	y := newSyncer(t, settings(t))
	y.AllowLocal(true)
	root := t.TempDir()
	y.SetLocalRoots([]string{root})

	outside := t.TempDir() // a different temp dir, not under root
	if _, err := y.Add(AddRequest{URL: outside}); !errors.Is(err, config.ErrOutsideRoots) {
		t.Errorf("a folder outside the roots: err = %v, want ErrOutsideRoots", err)
	}
	// A folder inside a root passes the root check (it then fails later as it is no git
	// repo, but never with ErrOutsideRoots).
	if _, err := y.Add(AddRequest{URL: root}); errors.Is(err, config.ErrOutsideRoots) {
		t.Errorf("a folder inside a root: err = %v, want not ErrOutsideRoots", err)
	}
	// Clearing the roots restores the any-path behaviour.
	y.SetLocalRoots(nil)
	if _, err := y.Add(AddRequest{URL: outside}); errors.Is(err, config.ErrOutsideRoots) {
		t.Errorf("roots cleared: err = %v, want not ErrOutsideRoots", err)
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
	if j.Kind != KindAdd || j.Trigger != TriggerManual || j.IdentityKey != "file:"+src {
		t.Fatalf("queued job = %+v", j)
	}
	j, steps := watch(t, y, j.ID)
	if j.State != StateDone || j.Result == nil || j.Result.Status != crawl.StatusPublished || j.Repo == "" {
		t.Fatalf("add finished as %+v", j)
	}
	if j.Step != nil {
		t.Fatalf("a finished job keeps its step %+v", j.Step)
	}
	// The crawl runs a dozen git processes, so the 1 ms poll sees it on some step.
	if len(steps) == 0 {
		t.Fatal("the running job never showed a step")
	}
	order := []string{crawl.StageDiscover, crawl.StageFetch, crawl.StageKeep, crawl.StageList, crawl.StageRead, crawl.StageDiff,
		crawl.StageBlobs, crawl.StageWrite, crawl.StagePublish, crawl.StageDerive, crawl.StageParse}
	at := 0
	for _, st := range steps {
		i := slices.Index(order, st.Name)
		if i < at || st.Started.IsZero() || (st.Total > 0 && st.Done > st.Total) {
			t.Fatalf("steps out of order or wrong: %+v", steps)
		}
		at = i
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
	if j.State != StateDone || j.Result.NewCommits != 1 || j.IdentityKey != "file:"+src {
		t.Fatalf("sync after one commit = %+v", j)
	}
	j, _ = y.Sync(t.Context(), repo)
	if j, steps = watch(t, y, j.ID); j.Result == nil || j.Result.Status != crawl.StatusUnchanged {
		t.Fatalf("sync with nothing new = %+v", j)
	}
	// Nothing new: the read models are current, so it neither derives nor parses.
	if slices.ContainsFunc(steps, func(st Step) bool { return st.Name == crawl.StageDerive || st.Name == crawl.StageParse }) {
		t.Fatalf("an unchanged sync ran the steps after the crawl: %+v", steps)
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
	seq := y.lakeSeq(t)
	if scheduled = wait(t, y, scheduled.ID); scheduled.Result == nil || scheduled.Result.Status != crawl.StatusUnchanged || scheduled.Result.RunID != "" {
		t.Fatalf("scheduled sync with nothing new = %+v", scheduled.Result)
	}
	// It published nothing, so a gateway keeps the lake it has open, and the schedule
	// counts from when it checked.
	if got := y.lakeSeq(t); got != seq {
		t.Fatalf("an unchanged scheduled sync published manifest %d after %d", got, seq)
	}
	checked, ok := y.Checked(repo)
	if !ok || !checked.Equal(scheduled.Finished) {
		t.Fatalf("checked = %s %v, want %s", checked, ok, scheduled.Finished)
	}
	if next = y.Next(repo, last[repo]); !next.Equal(checked.Add(time.Hour)) {
		t.Fatalf("next sync after an unchanged scheduled one = %s, want %s", next, checked.Add(time.Hour))
	}
	y.tick(next.Add(-time.Second))
	if _, busy := y.ActiveJob(repo); busy {
		t.Fatal("the schedule queued again right after an unchanged scheduled sync")
	}

	row, err := y.Remove(t.Context(), repo)
	if err != nil || row.RepoID != repo {
		t.Fatalf("remove = %+v, %v", row, err)
	}
	if _, own := y.sched.doc.Repos[repo]; own || y.Interval(repo) != y.settings.SyncInterval {
		t.Fatal("the repository's own interval outlived the repository")
	}
	if _, err := y.Sync(t.Context(), repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("sync after remove: err = %v, want ErrNotFound", err)
	}
	if _, err := y.Remove(t.Context(), repo); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a second remove: err = %v, want ErrNotFound", err)
	}
}

// TestRefreshStopped: a gateway that stops cancels the steps after a crawl. That is an
// info line, not a warning with "run ahto storage derive" (owner, 2026-11-27, Ctrl-C of
// mise run dev:all).
func TestRefreshStopped(t *testing.T) {
	src := gittest.Init(t)
	gittest.Commit(t, src, "main.go", "package main\n\nfunc main() {}\n", "first")
	s := settings(t)
	y := newSyncer(t, s)
	y.AllowLocal(true)
	y.Start()
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone {
		t.Fatalf("add finished as %+v", j)
	}
	l, release, err := y.OpenWrite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer release()

	var out strings.Builder
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _ = Refresh(ctx, l, RefreshOptions{}, zerolog.New(&out))
	if strings.Contains(out.String(), `"level":"warn"`) || !strings.Contains(out.String(), "crawl: stopped while") {
		t.Fatalf("a stopped refresh logged:\n%s", out.String())
	}
}

// lakeSeq is the sequence of the lake's current manifest.
func (y *Syncer) lakeSeq(t *testing.T) int64 {
	t.Helper()
	l, err := lake.Open(t.Context(), y.settings, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Current().Seq
}

// TestRunParsesOnlyItsOwnRepository: a sync of one repository parses its own blobs, not the
// unparsed backlog of another repository in the lake (the demo, 2026-12-07: a sync of a
// repository of 2,000 files entered parse with 4.4 million files and held the lake for
// hours).
func TestRunParsesOnlyItsOwnRepository(t *testing.T) {
	s := settings(t)
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	crawlOne := func(file string) crawl.Result {
		src := gittest.Init(t)
		gittest.Commit(t, src, file, "package p\n\nfunc F() {}\n", "first")
		in, err := crawl.ResolveInputs(s, []string{src})
		if err != nil {
			t.Fatal(err)
		}
		res, err := crawl.Crawl(t.Context(), l, in[0], crawl.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	crawlOne("backlog.go") // crawled, never parsed
	src := gittest.Init(t)
	gittest.Commit(t, src, "own.go", "package own\n\nfunc Own() {}\n", "first")
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	ro := RefreshOptions{Progress: func(p crawl.Progress) {
		if p.Stage == crawl.StageParse && p.Total > 0 {
			total = p.Total
		}
	}}
	if _, err := Run(t.Context(), l, in[0], crawl.Options{}, ro, zerolog.Nop()); err != nil {
		t.Fatal(err)
	}
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(t.Context(), "SELECT count(DISTINCT blob_oid) FROM parse_status")
	if err != nil {
		t.Fatal(err)
	}
	if n := res.Rows[0][0].(int64); n != 1 || total != 1 {
		t.Fatalf("%d blobs parsed, parse total %d; want only the synced repository's 1", n, total)
	}
}

// TestParseYieldsToQueuedJob: a job with a long parse gives the lake back between slices,
// so a job that waits runs in the gap instead of after the whole parse (#1111: a push
// webhook waited hours behind a 4.4 million file backlog). The yielding job stays one job
// of its repository, and its counts run from 0 to the whole parse.
func TestParseYieldsToQueuedJob(t *testing.T) {
	long := gittest.Init(t)
	for i := range 6 {
		gittest.Commit(t, long, "f"+string(rune('a'+i))+".go", "package p\n\nfunc F() {}\n// "+string(rune('a'+i))+"\n", "c")
	}
	short := gittest.Init(t)
	gittest.Commit(t, short, "s.go", "package s\n\nfunc S() {}\n", "first")
	y, err := New(settings(t), Options{Version: "test", Logger: zerolog.Nop(), Tick: time.Hour, LockWait: time.Second, ParseSlice: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(y.Close)
	y.AllowLocal(true)
	// Both wait before the queue starts, so the first one sees the second at its first slice.
	a, err := y.Add(AddRequest{URL: long})
	if err != nil {
		t.Fatal(err)
	}
	b, err := y.Add(AddRequest{URL: short})
	if err != nil {
		t.Fatal(err)
	}
	y.Start()
	a, steps := watch(t, y, a.ID)
	b = wait(t, y, b.ID)
	if a.State != StateDone || b.State != StateDone {
		t.Fatalf("jobs finished as %+v and %+v", a, b)
	}
	if !b.Started.Before(a.Finished) {
		t.Fatalf("the queued job started %s, after the long job finished %s", b.Started, a.Finished)
	}
	if n := len(y.Jobs("")); n != 2 {
		t.Fatalf("%d jobs listed, want one per repository", n)
	}
	var last int64
	for _, st := range steps {
		if st.Name != crawl.StageParse {
			continue
		}
		if st.Done < last || st.Done > st.Total {
			t.Fatalf("parse counts went wrong: %+v", steps)
		}
		last = st.Done
	}
	// Every blob of the long repository is parsed in the end, from the seen index on.
	if n := parsedBlobs(t, y); n != 7 {
		t.Fatalf("%d blobs parsed, want 7", n)
	}
}

// parsedBlobs is how many blobs the lake of y has parsed.
func parsedBlobs(t *testing.T, y *Syncer) int64 {
	t.Helper()
	return countBlobs(t, y, "true")
}

// countBlobs is how many blobs have a parse_status row that where holds for.
func countBlobs(t *testing.T, y *Syncer, where string) int64 {
	t.Helper()
	l, err := lake.Open(t.Context(), y.settings, lake.Read)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	e, err := query.Open(t.Context(), l)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = e.Close() }()
	res, err := e.SQL(t.Context(), "SELECT count(DISTINCT blob_oid) FROM parse_status WHERE "+where)
	if err != nil {
		t.Fatal(err)
	}
	return res.Rows[0][0].(int64)
}

// waitQueuedContinuation polls until job id is a queued continuation; it fails when the window is missed.
func waitQueuedContinuation(t *testing.T, y *Syncer, id string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		y.mu.Lock()
		j := y.jobs[id]
		ok := j.State == StateQueued && j.resume
		y.mu.Unlock()
		if ok {
			return
		}
		if j, _ := y.Job(id); !j.Active() {
			break
		}
		time.Sleep(200 * time.Microsecond)
	}
	t.Fatalf("job %s was never a queued continuation", id)
}

// TestPushWhileContinuationQueued: a push reaches an add job that gave the lake back. The
// repository keeps one job (the add has its repository from its first crawl), and the
// crawl finds nothing new, yet the rest of the backlog is parsed (the first gate: 155 of
// 162 blobs, 7 lost, because an unchanged crawl skipped the steps after it).
func TestPushWhileContinuationQueued(t *testing.T) {
	long := gittest.Init(t)
	for i := range 6 {
		gittest.Commit(t, long, "f"+string(rune('a'+i))+".go", "package p\n\nfunc F() {}\n// "+string(rune('a'+i))+"\n", "c")
	}
	short := gittest.Init(t)
	for i := range 40 {
		gittest.Commit(t, short, "s"+strconv.Itoa(i)+".go", "package s\n\nfunc S"+strconv.Itoa(i)+"() {}\n", "x")
	}
	y, err := New(settings(t), Options{Version: "test", Logger: zerolog.Nop(), Tick: time.Hour, LockWait: time.Second, ParseSlice: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(y.Close)
	y.AllowLocal(true)
	a, _ := y.Add(AddRequest{URL: long})
	b, _ := y.Add(AddRequest{URL: short})
	y.Start()
	waitQueuedContinuation(t, y, a.ID)
	repo, err := y.Find(t.Context(), long)
	if err != nil {
		t.Fatal(err)
	}
	pushed, err := y.follow(repo, TriggerWebhook)
	if err != nil || pushed.ID != a.ID {
		t.Fatalf("a push while the continuation waited got job %s (%v), want the waiting job %s", pushed.ID, err, a.ID)
	}
	wait(t, y, a.ID)
	wait(t, y, b.ID)
	if n := len(y.Jobs("")); n != 2 {
		t.Fatalf("%d jobs listed, want one per repository", n)
	}
	if n := parsedBlobs(t, y); n != 46 {
		t.Fatalf("parsed %d blobs, want 46: the backlog was dropped", n)
	}
}

// TestSyncPushWhileContinuationQueued is the same for sync jobs: a sync of a repository
// with new commits yields, a push reaches it, the crawl is then unchanged; the counts of
// the job do not restart and every blob is parsed.
func TestSyncPushWhileContinuationQueued(t *testing.T) {
	long := gittest.Init(t)
	gittest.Commit(t, long, "f.go", "package p\n", "c")
	short := gittest.Init(t)
	gittest.Commit(t, short, "s.go", "package s\n", "x")
	y, err := New(settings(t), Options{Version: "test", Logger: zerolog.Nop(), Tick: time.Hour, LockWait: time.Second, ParseSlice: 1,
		Watch: -1}) // the commits below must not queue a sync of their own
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(y.Close)
	y.AllowLocal(true)
	// The second job stops at a slice end while the first one waits to continue, until release:
	// the push reaches a waiting job however late this goroutine runs.
	release := make(chan struct{})
	y.afterSlice = func() {
		y.mu.Lock()
		waits := slices.ContainsFunc(y.order, func(id string) bool { return y.jobs[id].State == StateQueued && y.jobs[id].resume })
		y.mu.Unlock()
		if !waits {
			return
		}
		select {
		case <-release:
		case <-y.ctx.Done():
		}
	}
	y.Start()
	a, _ := y.Add(AddRequest{URL: long})
	wait(t, y, a.ID)
	b, _ := y.Add(AddRequest{URL: short})
	wait(t, y, b.ID)
	for i := range 8 {
		gittest.Commit(t, long, "g"+strconv.Itoa(i)+".go", "package p\n\nfunc G() {}\n// "+strconv.Itoa(i)+"\n", "c")
	}
	for i := range 40 {
		gittest.Commit(t, short, "t"+strconv.Itoa(i)+".go", "package s\n\nfunc T"+strconv.Itoa(i)+"() {}\n", "x")
	}
	rs, _ := y.Find(t.Context(), short)
	rl, _ := y.Find(t.Context(), long)
	// The long repository first, so it finds the other one queued and yields. The write slot
	// is taken until both are queued: the first job cannot end before there is a second one.
	y.write <- struct{}{}
	ja, err := y.Sync(t.Context(), rl.RepoID)
	if err != nil {
		t.Fatal(err)
	}
	jb, err := y.Sync(t.Context(), rs.RepoID)
	if err != nil {
		t.Fatal(err)
	}
	<-y.write
	waitQueuedContinuation(t, y, ja.ID)
	if j, err := y.follow(rl, TriggerWebhook); err != nil || j.ID != ja.ID {
		t.Fatalf("follow got %s (%v), want the waiting job %s", j.ID, err, ja.ID)
	}
	close(release)
	_, steps := watch(t, y, ja.ID)
	wait(t, y, jb.ID)
	var last int64
	for _, st := range steps {
		if st.Name == crawl.StageParse {
			if st.Done < last {
				t.Fatalf("the job's parse counts restarted: %+v", steps)
			}
			last = st.Done
		}
	}
	if n, want := parsedBlobs(t, y), int64(1+1+8+40); n != want {
		t.Fatalf("parsed %d blobs, want %d", n, want)
	}
}

// TestParseFailureFailsTheJob: a sync whose parse step fails is a failed job with the
// error, not done (the public demo, 2026-12-07: "no space left on device" in the parse, and
// the job was listed done with status published). The crawl stays published, and the
// error says so. That the next run continues is TestRunStopsEarlyWhenTheDiskIsFull in
// src/parse.
func TestParseFailureFailsTheJob(t *testing.T) {
	src := gittest.Init(t)
	for i := range 3 {
		gittest.Commit(t, src, "f"+string(rune('a'+i))+".go", "package p\n\nfunc F() {}\n// "+string(rune('a'+i))+"\n", "c")
	}
	s := settings(t)
	s.Parse.MinFree = 1 << 60 // more than any disk has free: the parse stops before its first slice
	y := newSyncer(t, s)
	y.AllowLocal(true)
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	y.Start()
	j = wait(t, y, j.ID)
	if j.State != StateFailed || !strings.Contains(j.Error, "crawl published; parsing the source files failed") || !strings.Contains(j.Error, "not enough free disk space") {
		t.Fatalf("job %s, error %q; want failed with the parse error", j.State, j.Error)
	}
	if j.Result != nil && j.Result.Status == crawl.StatusPublished {
		t.Fatalf("a failed job still reports status %s", j.Result.Status)
	}
	if y.lakeSeq(t) == 0 {
		t.Fatal("the crawl was not published")
	}
}

// threeBlobs is a repository of three Go files, so a parse has three blobs to do.
func threeBlobs(t *testing.T) string {
	t.Helper()
	src := gittest.Init(t)
	for i := range 3 {
		gittest.Commit(t, src, "f"+string(rune('a'+i))+".go", "package p\n\nfunc F() {}\n// "+string(rune('a'+i))+"\n", "c")
	}
	return src
}

// TestUnchangedSyncFinishesAPartialParse (#1114): a parse that stopped (here a full disk;
// a gateway restart loses the queued continuation the same way) leaves blobs unparsed, and
// a sync that finds no new commits used to skip the parse, so they stayed until ahto parse.
// It parses them now, and a sync after that, with nothing left, does not parse or publish.
func TestUnchangedSyncFinishesAPartialParse(t *testing.T) {
	src := threeBlobs(t)
	s := settings(t)
	s.Parse.MinFree = 1 << 60 // the parse stops before its first slice
	y := newSyncer(t, s)
	y.AllowLocal(true)
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	y.Start()
	if j = wait(t, y, j.ID); j.State != StateFailed {
		t.Fatalf("add finished as %+v, want failed", j)
	}
	if n := parsedBlobs(t, y); n != 0 {
		t.Fatalf("%d blobs parsed, want none", n)
	}
	y.settings.Parse.MinFree = 0 // room again
	j, err = y.Sync(t.Context(), j.Repo)
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone || j.Result == nil || j.Result.Status != crawl.StatusUnchanged {
		t.Fatalf("sync finished as %+v, want done and unchanged", j)
	}
	if n := parsedBlobs(t, y); n != 3 {
		t.Fatalf("%d blobs parsed after an unchanged sync, want the 3 left", n)
	}
}

// TestUnchangedSyncReadsAgainAfterAParserChange: a gateway of a newer extraction version reads
// a repository with no new commit again on its next sync. Until then the old rows stay, so
// an answer is the old one, never an empty one.
func TestUnchangedSyncReadsAgainAfterAParserChange(t *testing.T) {
	src := threeBlobs(t)
	s := settings(t)
	now := parse.Parser
	parse.Parser = "go/parser go1.0 v0"
	defer func() { parse.Parser = now }()
	y := newSyncer(t, s)
	y.AllowLocal(true)
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	y.Start()
	if j = wait(t, y, j.ID); j.State != StateDone {
		t.Fatalf("add finished as %+v, want done", j)
	}
	y.Close()

	// The newer gateway, before its first sync.
	parse.Parser = now
	y = newSyncer(t, s)
	y.AllowLocal(true)
	const old = "parser LIKE '% v0'"
	if n := countBlobs(t, y, old); n != 3 {
		t.Fatalf("%d blobs of the older version before the sync, want 3", n)
	}
	y.Start()
	if j, err = y.Sync(t.Context(), j.Repo); err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone || j.Result == nil || j.Result.Status != crawl.StatusUnchanged {
		t.Fatalf("sync finished as %+v, want done and unchanged", j)
	}
	if o, n := countBlobs(t, y, old), parsedBlobs(t, y); o != 0 || n != 3 {
		t.Fatalf("after the sync %d blobs of the older version and %d in all, want 0 and 3", o, n)
	}
}

// TestUnchangedSyncWithNothingLeftSkipsTheParse: the extra check of an unchanged sync is the
// parse stage's own listing of the repository's unparsed blobs. With none left no parse
// runs, nothing is published, and the check is cheap (the time is logged).
func TestUnchangedSyncWithNothingLeftSkipsTheParse(t *testing.T) {
	src := threeBlobs(t)
	s := settings(t)
	y := newSyncer(t, s)
	y.AllowLocal(true)
	y.Start()
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone || parsedBlobs(t, y) != 3 {
		t.Fatalf("add finished as %+v", j)
	}
	y.Close()
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	_, in, o, err := Again(l, j.Repo, "test")
	if err != nil {
		t.Fatal(err)
	}
	o.SkipUnchanged = true // as a scheduled sync: no crawl run row
	var out strings.Builder
	var parseSteps int
	ro := RefreshOptions{Progress: func(p crawl.Progress) {
		if p.Stage == crawl.StageParse && p.Total > 0 {
			parseSteps++
		}
	}}
	run := func(ro RefreshOptions) (crawl.Result, time.Duration) {
		t0 := time.Now()
		res, err := Run(t.Context(), l, in, o, ro, zerolog.New(&out))
		if err != nil {
			t.Fatal(err)
		}
		return res, time.Since(t0)
	}
	seq := l.Current().Seq
	var with, without time.Duration
	const n = 5
	for range n {
		res, d := run(ro)
		with += d
		if res.Status != crawl.StatusUnchanged {
			t.Fatalf("status %s, want unchanged", res.Status)
		}
		_, d = run(RefreshOptions{NoParse: true})
		without += d
	}
	if parseSteps != 0 || strings.Contains(out.String(), "parsed the new source files") {
		t.Fatalf("a parse ran with nothing left: %d steps, log:\n%s", parseSteps, out.String())
	}
	if l.Current().Seq != seq {
		t.Fatalf("the lake was published (seq %d, was %d) with nothing to parse", l.Current().Seq, seq)
	}
	t.Logf("unchanged sync, mean of %d: %s with the check, %s without (%s for the check)", n, with/n, without/n, (with-without)/n)
}

// TestShallowSyncStillParsesWhatIsLeft: a scheduled sync of a shallow repository with nothing
// new publishes no crawl, and still parses the blobs an earlier parse left. A sync after that
// publishes nothing at all.
func TestShallowSyncStillParsesWhatIsLeft(t *testing.T) {
	s := settings(t)
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{"file://" + threeBlobs(t)})
	if err != nil {
		t.Fatal(err)
	}
	first, err := Run(t.Context(), l, in[0], crawl.Options{Depth: 1}, RefreshOptions{NoParse: true}, zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	_, again, o, err := Again(l, first.RepoID, "test")
	if err != nil || o.Depth != 1 {
		t.Fatalf("the next sync has depth %d, %v; want the last run's 1", o.Depth, err)
	}
	o.SkipUnchanged = true
	sync := func() string {
		var out strings.Builder
		res, err := Run(t.Context(), l, again, o, RefreshOptions{}, zerolog.New(&out))
		if err != nil || res.Status != crawl.StatusUnchanged || res.RunID != "" {
			t.Fatalf("scheduled sync with nothing new: %+v, %v", res, err)
		}
		return out.String()
	}
	if log := sync(); !strings.Contains(log, "parsed the new source files") {
		t.Fatalf("the blobs that were left were not parsed, log:\n%s", log)
	}
	seq := l.Current().Seq
	if sync(); l.Current().Seq != seq {
		t.Fatalf("a sync with nothing left published manifest %d, the last was %d", l.Current().Seq, seq)
	}
}

// TestShutdownDoesNotFailTheJob: a gateway that stops cancels the running job. That is not
// a failure: the job is not failed, and the schedule is not delayed by retryAfter.
func TestShutdownDoesNotFailTheJob(t *testing.T) {
	src := threeBlobs(t)
	s := settings(t)
	y := newSyncer(t, s)
	y.AllowLocal(true)
	y.Start()
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone {
		t.Fatalf("add finished as %+v", j)
	}
	repo, err := y.Find(t.Context(), j.Repo)
	if err != nil {
		t.Fatal(err)
	}
	y.write <- struct{}{} // the write slot is taken: the next job waits for it
	sj, err := y.sync(repo, TriggerSchedule)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for y.waiting.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	y.Close() // the shutdown cancels the job
	sj, _ = y.Job(sj.ID)
	if sj.Active() || sj.State != StateFailed || sj.Error != ErrStopped.Error() {
		t.Fatalf("a job cut short by the shutdown is %+v, want a finished job with the stopped error", sj)
	}
	y.mu.Lock()
	_, delayed := y.failed[repo.RepoID]
	y.mu.Unlock()
	if delayed {
		t.Fatal("a shutdown set the retry delay")
	}
}

// TestShutdownInsideAParseSlice: the cancel comes while the parse runs, not while the job
// waits. The job ends with the stopped error and no retry delay; the slices published stay,
// and a sync of the next process finishes the parse.
func TestShutdownInsideAParseSlice(t *testing.T) {
	src := gittest.Init(t)
	for i := range 40 {
		name := "f" + strconv.Itoa(i) + ".go"
		if err := os.WriteFile(filepath.Join(src, name), []byte("package p\n\nfunc F"+strconv.Itoa(i)+"() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, src, "add", "-A")
	gittest.Git(t, src, "commit", "-q", "-m", "c")
	s := settings(t)
	y, err := New(s, Options{Version: "test", Logger: zerolog.Nop(), Tick: time.Hour, LockWait: time.Second, ParseSlice: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(y.Close)
	y.AllowLocal(true)
	j, err := y.Add(AddRequest{URL: src, Interval: new(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	slices := 0
	y.afterSlice = func() { // runs on the job's goroutine, between two slices
		if slices++; slices == 2 {
			y.cancel()
		}
	}
	y.Start()
	y.wg.Wait()
	j, _ = y.Job(j.ID)
	if j.State == StateDone {
		t.Skipf("the parse ended before the cancel could land: %+v", j)
	}
	if j.State != StateFailed || j.Error != ErrStopped.Error() {
		t.Fatalf("job cut inside the parse is %+v, want failed with the stopped error", j)
	}
	y.mu.Lock()
	_, delayed := y.failed[j.Repo]
	y.mu.Unlock()
	if delayed {
		t.Fatal("a shutdown inside the parse set the retry delay")
	}
	if n := parsedBlobs(t, y); n == 0 || n >= 40 {
		t.Fatalf("%d blobs parsed, want some but not all of 40", n)
	}
	y2 := newSyncer(t, s)
	y2.Start()
	sj, err := y2.Sync(t.Context(), j.Repo)
	if err != nil {
		t.Fatal(err)
	}
	if sj = wait(t, y2, sj.ID); sj.State != StateDone || parsedBlobs(t, y2) != 40 {
		t.Fatalf("the next process's sync is %+v with %d blobs parsed, want done and 40", sj, parsedBlobs(t, y2))
	}
}

// TestUnchangedSyncCostWithAParsedSnapshot: once a process has finished the parse of a
// snapshot, an unchanged sync does not list the repository's blobs. On a repository of 3,000
// files the unchanged Run is counted, and timed for the log, with the listing (parse-only
// pass, as in the first version of #1120) and with the mark; only the count is asserted.
func TestUnchangedSyncCostWithAParsedSnapshot(t *testing.T) {
	src := gittest.Init(t)
	const files = 3000
	for i := range files {
		d := filepath.Join(src, "d"+strconv.Itoa(i%30))
		_ = os.MkdirAll(d, 0o750)
		if err := os.WriteFile(filepath.Join(d, "f"+strconv.Itoa(i)+".go"), []byte("package p\n\nfunc F"+strconv.Itoa(i)+"() {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gittest.Git(t, src, "add", "-A")
	gittest.Git(t, src, "commit", "-q", "-m", "c")
	s := settings(t)
	l, err := lake.Open(t.Context(), s, lake.Write)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	in, err := crawl.ResolveInputs(s, []string{src})
	if err != nil {
		t.Fatal(err)
	}
	var marks ParseMarks
	first, err := Run(t.Context(), l, in[0], crawl.Options{}, RefreshOptions{Marks: &marks}, zerolog.Nop())
	if err != nil || !marks.Done(first) {
		t.Fatalf("first run: %+v, %v; want the snapshot marked parsed", first, err)
	}
	_, in2, o, err := Again(l, first.RepoID, "test")
	if err != nil {
		t.Fatal(err)
	}
	o.SkipUnchanged = true
	// run is the best of 5 unchanged syncs; listed counts how often one went on to list
	// the blobs (the parse stage) instead of being skipped by the mark.
	run := func(ro RefreshOptions) (best time.Duration, listed int) {
		ro.beforeRefresh = func() { listed++ }
		for i := range 5 {
			t0 := time.Now()
			if _, err := Run(t.Context(), l, in2, o, ro, zerolog.Nop()); err != nil {
				t.Fatal(err)
			}
			if d := time.Since(t0); i == 0 || d < best {
				best = d
			}
		}
		return best, listed
	}
	list, listedWithout := run(RefreshOptions{})
	mark, listedWith := run(RefreshOptions{Marks: &marks})
	t.Logf("unchanged sync of %d files, best of 5: %s with the listing, %s with the mark", files, list, mark)
	if listedWithout != 5 {
		t.Fatalf("without a mark %d of 5 unchanged syncs listed the blobs, want all 5", listedWithout)
	}
	if listedWith != 0 {
		t.Fatalf("with the mark %d of 5 unchanged syncs still listed the blobs, want none", listedWith)
	}
}

// TestParseErrorOfAScheduledSyncStaysFailed: a real parse error, here the full disk, still
// fails the job and delays its next scheduled run, also when the sync found no new commits.
func TestParseErrorOfAScheduledSyncStaysFailed(t *testing.T) {
	src := threeBlobs(t)
	s := settings(t)
	s.Parse.MinFree = 1 << 60
	y := newSyncer(t, s)
	y.AllowLocal(true)
	y.Start()
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	j = wait(t, y, j.ID)
	repo, err := y.Find(t.Context(), j.Repo)
	if err != nil {
		t.Fatal(err)
	}
	sj, err := y.sync(repo, TriggerSchedule)
	if err != nil {
		t.Fatal(err)
	}
	sj = wait(t, y, sj.ID)
	if sj.State != StateFailed || !strings.Contains(sj.Error, "not enough free disk space") {
		t.Fatalf("scheduled sync finished as %+v, want failed with the disk error", sj)
	}
	y.mu.Lock()
	_, delayed := y.failed[repo.RepoID]
	y.mu.Unlock()
	if !delayed {
		t.Fatal("a failed scheduled sync did not set the retry delay")
	}
}

// TestRemoveForgetsTheParseMark: a repository removed and added again has the same snapshot
// id, so a mark that survived the removal would skip the listing after a re-add whose parse
// stopped.
func TestRemoveForgetsTheParseMark(t *testing.T) {
	src := threeBlobs(t)
	s := settings(t)
	y := newSyncer(t, s)
	y.AllowLocal(true)
	y.Start()
	j, err := y.Add(AddRequest{URL: src})
	if err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone || !y.marks.Done(*j.Result) {
		t.Fatalf("add finished as %+v, marked %v", j, j.Result != nil && y.marks.Done(*j.Result))
	}
	if _, err := y.Remove(t.Context(), j.Repo); err != nil {
		t.Fatal(err)
	}
	if y.marks.Done(*j.Result) {
		t.Fatal("the mark survived the removal")
	}
	// Added again, the repository is marked again only by a parse that finishes.
	if j, err = y.Add(AddRequest{URL: src}); err != nil {
		t.Fatal(err)
	}
	if j = wait(t, y, j.ID); j.State != StateDone || !y.marks.Done(*j.Result) {
		t.Fatalf("re-add finished as %+v", j)
	}
}

// TestStoppedByAnyErrorAfterShutdown: a git child that the shutdown's cancel kills fails with
// its stderr in a plain error, not context.Canceled; the job still ends as stopped, so the
// repository does not read as needing attention (#1149).
func TestStoppedByAnyErrorAfterShutdown(t *testing.T) {
	y := newSyncer(t, settings(t))
	plain := errors.New("git fetch: signal: killed")
	if y.stoppedBy(plain) || y.stoppedBy(nil) {
		t.Fatal("a running gateway's error, or none, is not a stop")
	}
	y.cancel()
	if !y.stoppedBy(plain) || !y.stoppedBy(context.Canceled) {
		t.Fatal("an error after the shutdown is a stop, wrapped or not")
	}
	if y.stoppedBy(nil) {
		t.Fatal("a finished job is not a stop")
	}
}

// TestStoppedTextKeepsTheCause: a real error that races the cancel ends the job as stopped,
// with no retry delay, and its text survives in the job's error.
func TestStoppedTextKeepsTheCause(t *testing.T) {
	if got := stoppedText(context.Canceled); got != ErrStopped.Error() {
		t.Fatalf("a bare cancel reads %q", got)
	}
	real := errors.New("write blob: no space left on device")
	got := stoppedText(real)
	if !IsStopped(got) || !strings.Contains(got, "no space left on device") {
		t.Fatalf("a real error before the cancel reads %q, want the stop and the cause", got)
	}
	if IsStopped("fetch: no route") || !IsStopped(ErrStopped.Error()) {
		t.Fatal("IsStopped must match only stop texts")
	}
}

// TestComing says which commit a sync brings in: from its fetch until a moment after the job, and not after
// a job that failed.
func TestComing(t *testing.T) {
	src := threeBlobs(t)
	y := newSyncer(t, settings(t))
	y.AllowLocal(true)
	y.Start()
	j, err := y.Add(AddRequest{URL: src, Interval: new(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	repo := wait(t, y, j.ID).Repo
	gittest.Commit(t, src, "new.go", "package p\n\nfunc New() {}\n", "new")
	head := git.OID(strings.TrimSpace(gittest.Git(t, src, "rev-parse", "HEAD")))
	sync := func() Job {
		t.Helper()
		j, err := y.Sync(t.Context(), repo)
		if err != nil {
			t.Fatal(err)
		}
		return wait(t, y, j.ID)
	}
	if j := sync(); j.State != StateDone || y.Coming(repo) != head {
		t.Errorf("after the sync: %s %s, coming %q; want %s", j.State, j.Error, y.Coming(repo), head)
	}
	y.mu.Lock()
	y.coming[repo] = coming{head, time.Now().Add(-time.Second)}
	y.mu.Unlock()
	if c := y.Coming(repo); c != "" {
		t.Errorf("long after the sync: coming %s", c)
	}
	y.mu.Lock()
	y.coming[repo] = coming{commit: head}
	y.mu.Unlock()
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}
	if j := sync(); j.State != StateFailed || y.Coming(repo) != "" {
		t.Errorf("after a failed sync: %s, coming %q; want failed and none", j.State, y.Coming(repo))
	}
}

// A sync that finds nothing new brings nothing in, also when an earlier one did.
func TestUnchangedSyncBringsNothing(t *testing.T) {
	src := threeBlobs(t)
	y := newSyncer(t, settings(t))
	y.AllowLocal(true)
	y.Start()
	j, err := y.Add(AddRequest{URL: src, Interval: new(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	repo := wait(t, y, j.ID).Repo
	sync := func() Job {
		t.Helper()
		j, err := y.Sync(t.Context(), repo)
		if err != nil {
			t.Fatal(err)
		}
		return wait(t, y, j.ID)
	}
	if j := sync(); j.State != StateDone || y.Coming(repo) != "" {
		t.Fatalf("control, nothing new after the add: %s, coming %q", j.State, y.Coming(repo))
	}
	gittest.Commit(t, src, "new.go", "package p\n\nfunc New() {}\n", "new")
	head := git.OID(strings.TrimSpace(gittest.Git(t, src, "rev-parse", "HEAD")))
	if j := sync(); j.State != StateDone || y.Coming(repo) != head {
		t.Fatalf("control, a new commit: %s, coming %q", j.State, y.Coming(repo))
	}
	time.Sleep(comingFor + 200*time.Millisecond)
	if c := y.Coming(repo); c != "" {
		t.Fatalf("control, after %s: coming %s", comingFor, c)
	}
	if j := sync(); j.State != StateDone || y.Coming(repo) != "" {
		t.Errorf("a sync that found nothing new: %s, coming %q; want none", j.State, y.Coming(repo))
	}
}
