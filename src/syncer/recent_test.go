package syncer

import (
	"fmt"
	"testing"
)

// Recent keeps every active job and the last n finished ones of each repository, in the
// order it was given; an add with no repository yet counts under its input.
func TestRecent(t *testing.T) {
	jobs := []Job{
		{ID: "a5", Repo: "a", State: StateRunning},
		{ID: "a4", Repo: "a", State: StateDone},
		{ID: "b3", Repo: "b", State: StateFailed},
		{ID: "a3", Repo: "a", State: StateDone},
		{ID: "x2", Input: "x", State: StateDone},
		{ID: "a2", Repo: "a", State: StateQueued},
		{ID: "x1", Input: "x", State: StateDone},
		{ID: "b1", Repo: "b", State: StateDone},
	}
	ids := func(js []Job) string {
		var out []string
		for _, j := range js {
			out = append(out, j.ID)
		}
		return fmt.Sprint(out)
	}
	for n, want := range map[int]string{
		0: "[a5 a4 b3 a3 x2 a2 x1 b1]",
		1: "[a5 a4 b3 x2 a2]",
		2: "[a5 a4 b3 a3 x2 a2 x1 b1]",
	} {
		if got := ids(Recent(jobs, n)); got != want {
			t.Errorf("Recent(%d) = %s, want %s", n, got, want)
		}
	}
}
