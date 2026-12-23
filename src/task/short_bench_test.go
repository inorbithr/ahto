package task

import (
	"fmt"
	"strings"
	"testing"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// The reads of a list and a tree of 50 real-sized tasks, whole (the API's default).
func BenchmarkReadTasks(b *testing.B) {
	st := benchStore(b)
	b.Run("list", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := st.ListTasks(b.Context(), &taskv1.ListTasksRequest{PageSize: 50}); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("tree", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := st.GetTree(b.Context(), &taskv1.GetTreeRequest{}); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func benchStore(b *testing.B) *Store {
	st := openStore(b)
	root := add(b, st, "", "Root of the benchmark").GetId()
	for i := range 49 {
		add(b, st, root, fmt.Sprintf("Task %02d of the benchmark", i), func(r *taskv1.AddTaskRequest) {
			r.Body = strings.Repeat("Why this matters and what was measured before. ", 22+i%3*21)
			for c := range 5 {
				r.Acceptance = append(r.Acceptance, fmt.Sprintf("Criterion %d holds and a test proves it on a real store", c))
			}
		})
	}
	return st
}
