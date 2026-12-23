package task

import (
	"testing"

	"google.golang.org/protobuf/proto"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// The same reads asked short, as the server answers them (with waits_for), and the bytes of each.
func BenchmarkReadTasksView(b *testing.B) {
	s := NewServer(benchStore(b), nil)
	for _, view := range []taskv1.TaskView{taskv1.TaskView_TASK_VIEW_WHOLE, taskv1.TaskView_TASK_VIEW_SHORT} {
		for name, read := range map[string]func() (proto.Message, error){
			"list": func() (proto.Message, error) {
				return s.ListTasks(b.Context(), &taskv1.ListTasksRequest{PageSize: 50, View: view})
			},
			"tree": func() (proto.Message, error) {
				return s.GetTree(b.Context(), &taskv1.GetTreeRequest{View: view})
			},
		} {
			b.Run(name+"/"+view.String(), func(b *testing.B) {
				b.ReportAllocs()
				var m proto.Message
				for b.Loop() {
					var err error
					if m, err = read(); err != nil {
						b.Fatal(err)
					}
				}
				b.ReportMetric(float64(proto.Size(m)), "answer-B")
			})
		}
	}
}
