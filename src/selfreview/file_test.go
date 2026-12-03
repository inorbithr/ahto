package selfreview

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/inproc"
	"github.com/inorbithr/ahto/src/task"
)

func taskClient(t *testing.T) taskv1.TaskServiceClient {
	t.Helper()
	st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(t.TempDir(), "tasks.duckdb")}, task.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	p, err := inproc.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	taskv1.RegisterTaskServiceServer(p, task.NewServer(st, nil))
	p.Serve()
	return taskv1.NewTaskServiceClient(p.Direct)
}

func sense(t *testing.T, f *fake) Result {
	t.Helper()
	res, err := Sense(t.Context(), f, "repo", "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func ranked(t *testing.T, f *fake) []Ranked { return sense(t, f).Ranked }

// allDone marks every signal complete, as a clean run does.
var allDone = map[Signal]bool{Hotspot: true, Duplicate: true, WeakTest: true, Risk: true}

func open(t *testing.T, tc taskv1.TaskServiceClient, epic string) []*taskv1.Task {
	t.Helper()
	return openIn(t, tc, epic, "repo")
}

func openIn(t *testing.T, tc taskv1.TaskServiceClient, epic, repo string) []*taskv1.Task {
	t.Helper()
	ts, err := openTasks(t.Context(), tc, epic, repo)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

// A first run files the top N under one epic; a re-run changes nothing (no duplicates);
// when a signal clears its task is closed with evidence, and a changed score updates in place.
func TestFileUpsertsAndReconciles(t *testing.T) {
	tc := taskClient(t)
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	f := fixture()
	r := ranked(t, f)

	one, err := File(t.Context(), tc, "repo", r, allDone, 4, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(one.Created) != 4 || one.Epic == "" || len(one.Closed) != 0 {
		t.Fatalf("first run = %+v, want 4 created", one)
	}
	tasks := open(t, tc, one.Epic)
	if len(tasks) != 4 {
		t.Fatalf("open tasks = %d, want 4", len(tasks))
	}
	for _, tk := range tasks {
		if tk.GetState() != taskv1.State_STATE_READY || len(tk.GetEvidence()) < 2 || keyOf(tk) == "" || len(tk.GetAcceptance()) != 1 {
			t.Errorf("task %q not filed ready with evidence, key and acceptance: %+v", tk.GetTitle(), tk)
		}
	}

	two, err := File(t.Context(), tc, "repo", r, allDone, 4, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(two.Created) != 0 || len(two.Updated) != 0 || two.Kept != 4 || two.Epic != one.Epic {
		t.Fatalf("re-run = %+v, want everything kept and no duplicate", two)
	}

	// Raising the top to 6 adds only the two new ones.
	three, err := File(t.Context(), tc, "repo", r, allDone, 6, now)
	if err != nil || len(three.Created) != 2 || three.Kept != 4 {
		t.Fatalf("top 6 = %+v, %v", three, err)
	}

	// Fix the untested function and the parse error: their signals clear, tasks close.
	f.rows["explain:Untested"] = append(f.rows["explain:Untested"], Row{"section": "test", "name": "TestUntested", "path": "src/a_test.go"})
	f.rows["parse_errors"] = nil
	// A hotspot grows: its score changes, so its task is updated, not duplicated.
	f.rows["hot_files"][0]["commits"] = int64(80)
	r2 := ranked(t, f)
	four, err := File(t.Context(), tc, "repo", r2, allDone, 6, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(four.Closed) == 0 {
		t.Fatalf("run after the fix = %+v, want closed tasks", four)
	}
	if len(four.Updated) == 0 {
		t.Errorf("run after the fix = %+v, want the grown hotspot updated in place", four)
	}
	for _, id := range four.Closed {
		got, err := tc.GetTask(t.Context(), &taskv1.GetTaskRequest{Id: id})
		if err != nil {
			t.Fatal(err)
		}
		tk := got.GetTask()
		if tk.GetState() != taskv1.State_STATE_DONE || len(tk.GetEvidence()) == 0 {
			t.Errorf("closed task = %v %v, want done with evidence", tk.GetState(), tk.GetEvidence())
		}
	}
	for _, tk := range open(t, tc, one.Epic) {
		if k := keyOf(tk); k == "selfreview:weak-test:src/a.go:Untested" || k == "selfreview:risk:src/broken.go:parse-error" {
			t.Errorf("cleared signal %s is still open", k)
		}
	}
}

// A task below the top N is left alone while its signal stands; it is not closed for ranking lower.
func TestFileDoesNotCloseWhatMerelyRanksLower(t *testing.T) {
	tc := taskClient(t)
	now := time.Now()
	r := ranked(t, fixture())
	if _, err := File(t.Context(), tc, "repo", r, allDone, 0, now); err != nil {
		t.Fatal(err)
	}
	res, err := File(t.Context(), tc, "repo", r, allDone, 2, now)
	if err != nil || len(res.Closed) != 0 {
		t.Fatalf("top 2 after a full run = %+v, %v; want nothing closed", res, err)
	}
}

// A pass that failed (or hit a cap) cannot prove a finding gone: its tasks stay open (#513).
func TestFileKeepsTasksOfAnIncompletePass(t *testing.T) {
	tc := taskClient(t)
	now := time.Now()
	f := fixture()
	first := sense(t, f)
	if _, err := File(t.Context(), tc, "repo", first.Ranked, first.Complete, 0, now); err != nil {
		t.Fatal(err)
	}

	// The hotspot pass now fails: its findings vanish from the run, but nothing was fixed.
	f.errs = map[string]error{"hot_files": errors.New("boom")}
	failed := sense(t, f)
	if failed.Complete[Hotspot] {
		t.Fatal("a failed pass must not be complete")
	}
	res, err := File(t.Context(), tc, "repo", failed.Ranked, failed.Complete, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Closed) != 0 || res.Held == 0 {
		t.Fatalf("failed pass: %+v, want nothing closed and some held", res)
	}

	// The weak-test pass hits its cap: unprobed symbols are not proven clear either.
	f.errs = nil
	capped, err := Sense(t.Context(), f, "repo", "", Options{TestCap: 1})
	if err != nil {
		t.Fatal(err)
	}
	if capped.Complete[WeakTest] {
		t.Fatal("a capped pass must not be complete")
	}
	res, err = File(t.Context(), tc, "repo", capped.Ranked, capped.Complete, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range res.Closed {
		got, _ := tc.GetTask(t.Context(), &taskv1.GetTaskRequest{Id: id})
		if signalOf(got.GetTask()) == WeakTest {
			t.Errorf("a weak-test task was closed by a capped pass: %v", got.GetTask().GetTitle())
		}
	}

	// A complete run with the problem really gone does close.
	f.rows["parse_errors"] = nil
	done := sense(t, f)
	res, err = File(t.Context(), tc, "repo", done.Ranked, done.Complete, 0, now)
	if err != nil || len(res.Closed) != 1 {
		t.Fatalf("complete run = %+v, %v; want the parse-error task closed", res, err)
	}
}

// Two findings with one key fail loudly instead of sharing a task.
func TestFileRejectsDuplicateKeys(t *testing.T) {
	tc := taskClient(t)
	a := Ranked{Finding: Finding{Signal: Risk, File: "x.go", Line: 1, Symbol: "FIXME", Detail: "a", Call: "c"}}
	b := a
	b.Line = 2
	if _, err := File(t.Context(), tc, "repo", []Ranked{a, b}, allDone, 0, time.Now()); err == nil || !strings.Contains(err.Error(), "duplicate key") {
		t.Fatalf("err = %v, want a duplicate key error", err)
	}
}

// A task done earlier whose problem returns is filed again as a fresh open task.
func TestFileReopensAReturnedProblemAsANewTask(t *testing.T) {
	tc := taskClient(t)
	now := time.Now()
	f := fixture()
	f.rows["parse_errors"] = nil
	first := sense(t, f)
	if _, err := File(t.Context(), tc, "repo", first.Ranked, first.Complete, 0, now); err != nil {
		t.Fatal(err)
	}
	// The weak test is fixed and its task closes.
	f.rows["explain:Untested"] = append(f.rows["explain:Untested"], Row{"section": "test", "name": "TestUntested", "path": "src/a_test.go"})
	fixed := sense(t, f)
	closed, err := File(t.Context(), tc, "repo", fixed.Ranked, fixed.Complete, 0, now)
	if err != nil || len(closed.Closed) != 1 {
		t.Fatalf("fix run = %+v, %v", closed, err)
	}
	// It breaks again.
	f.rows["explain:Untested"] = f.rows["explain:Untested"][:2]
	back := sense(t, f)
	again, err := File(t.Context(), tc, "repo", back.Ranked, back.Complete, 0, now)
	if err != nil || len(again.Created) != 1 {
		t.Fatalf("return run = %+v, %v; want one new task", again, err)
	}
	for _, tk := range open(t, tc, again.Epic) {
		if keyOf(tk) == "selfreview:weak-test:src/a.go:Untested" && tk.GetId() == closed.Closed[0] {
			t.Error("the done task was reused instead of a new one filed")
		}
	}
}

// Raising another finding's raw score moves every normalized score, but a finding whose own
// facts are unchanged is left alone: the score is not in the body.
func TestFileIgnoresScoreOnlyChanges(t *testing.T) {
	tc := taskClient(t)
	now := time.Now()
	f := fixture()
	first := sense(t, f)
	if _, err := File(t.Context(), tc, "repo", first.Ranked, first.Complete, 0, now); err != nil {
		t.Fatal(err)
	}
	f.rows["hot_files"][1]["commits"] = int64(500) // b.go grows; the hotspot scale shifts for a.go too
	next := sense(t, f)
	res, err := File(t.Context(), tc, "repo", next.Ranked, next.Complete, 0, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Updated) != 1 { // only b.go's own detail changed
		t.Fatalf("run = %+v, want exactly the grown hotspot updated", res)
	}
}

// Two repositories share one epic and can share file paths: filing for B must leave A's open
// tasks open and unchanged, and B gets its own task for the same key.
func TestFileIsScopedToTheRepository(t *testing.T) {
	tc := taskClient(t)
	now := time.Now()
	f := fixture()
	a := sense(t, f)
	fa, err := File(t.Context(), tc, "repo-a", a.Ranked, a.Complete, 0, now)
	if err != nil || len(fa.Created) == 0 {
		t.Fatalf("file A = %+v, %v", fa, err)
	}
	before := len(openIn(t, tc, fa.Epic, "repo-a"))
	// Repo B has no findings at all: nothing of A may be closed, and B files nothing.
	fb, err := File(t.Context(), tc, "repo-b", nil, allDone, 0, now)
	if err != nil || len(fb.Closed) != 0 || len(fb.Created) != 0 {
		t.Fatalf("file B (empty) = %+v, %v", fb, err)
	}
	if got := len(openIn(t, tc, fa.Epic, "repo-a")); got != before {
		t.Fatalf("A has %d open tasks after B's run, want %d", got, before)
	}
	// Repo B with the same paths files its own tasks, not updates of A's.
	fb, err = File(t.Context(), tc, "repo-b", a.Ranked, a.Complete, 0, now)
	if err != nil || len(fb.Created) != len(fa.Created) || len(fb.Updated) != 0 {
		t.Fatalf("file B = %+v, %v; want %d new tasks", fb, err, len(fa.Created))
	}
	if got := len(openIn(t, tc, fa.Epic, "repo-a")); got != before {
		t.Fatalf("A has %d open tasks after B filed, want %d", got, before)
	}
}
