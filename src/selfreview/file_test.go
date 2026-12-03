package selfreview

import (
	"path/filepath"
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

func ranked(t *testing.T, f *fake) []Ranked {
	t.Helper()
	res, err := Sense(t.Context(), f, "repo", "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	return res.Ranked
}

func open(t *testing.T, tc taskv1.TaskServiceClient, epic string) []*taskv1.Task {
	t.Helper()
	ts, err := openTasks(t.Context(), tc, epic)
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

	one, err := File(t.Context(), tc, "repo", r, 4, now)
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

	two, err := File(t.Context(), tc, "repo", r, 4, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(two.Created) != 0 || len(two.Updated) != 0 || two.Kept != 4 || two.Epic != one.Epic {
		t.Fatalf("re-run = %+v, want everything kept and no duplicate", two)
	}

	// Raising the top to 6 adds only the two new ones.
	three, err := File(t.Context(), tc, "repo", r, 6, now)
	if err != nil || len(three.Created) != 2 || three.Kept != 4 {
		t.Fatalf("top 6 = %+v, %v", three, err)
	}

	// Fix the untested function and the parse error: their signals clear, tasks close.
	f.rows["explain:Untested"] = append(f.rows["explain:Untested"], Row{"section": "test", "name": "TestUntested", "path": "src/a_test.go"})
	f.rows["parse_errors"] = nil
	// A hotspot grows: its score changes, so its task is updated, not duplicated.
	f.rows["hot_files"][0]["commits"] = int64(80)
	r2 := ranked(t, f)
	four, err := File(t.Context(), tc, "repo", r2, 6, now)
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
	if _, err := File(t.Context(), tc, "repo", r, 0, now); err != nil {
		t.Fatal(err)
	}
	res, err := File(t.Context(), tc, "repo", r, 2, now)
	if err != nil || len(res.Closed) != 0 {
		t.Fatalf("top 2 after a full run = %+v, %v; want nothing closed", res, err)
	}
}
