package identity

import (
	"net/http"
	"strconv"
	"testing"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// BenchmarkRedact is the never_share filter of one remote call, its setup included: a node
// without a list, a list answer of 100 records with none and with ten barred, and one record.
func BenchmarkRedact(b *testing.B) {
	f := newFixture(b)
	f.svc.Resolve = scopeCatalog().resolve
	f.svc.Network = "acme"
	f.svc.Shares = p2p.NewShares(nil)
	x := *caller(b, f.session(b, f.person(b, "p2", RoleAdmin, "")))
	x.Loopback = false
	rpc := func(backend string, sd protoreflect.ServiceDescriptor, name string) *transcode.Rpc {
		return &transcode.Rpc{Backend: backend, Method: sd.Methods().ByName(protoreflect.Name(name)), Bindings: []transcode.Binding{{Verb: http.MethodGet}}}
	}
	src := sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService")
	task := taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService")
	repos := func(barred int) []*sourcev1.Repository {
		out := make([]*sourcev1.Repository, 100)
		for i := range out {
			out[i] = &sourcev1.Repository{Id: strconv.Itoa(i), IdentityKey: "github.com/acme/r" + strconv.Itoa(i)}
			if i < barred {
				out[i].IdentityKey = "github.com/other/r" + strconv.Itoa(i)
			}
		}
		return out
	}
	tasks := make([]*taskv1.Task, 100)
	for i := range tasks {
		tasks[i] = &taskv1.Task{Id: strconv.Itoa(i), RepositoryId: strconv.Itoa(1 + i%2)}
	}
	run := func(name string, never []string, rpc *transcode.Rpc, answer func() proto.Message) {
		b.Run(name, func(b *testing.B) {
			if err := f.svc.Shares.SetNever(never); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				m := answer()
				if edit := f.svc.Redact(&x, rpc); edit != nil {
					if err := edit(m); err != nil {
						b.Fatal(err)
					}
				}
			}
		})
	}
	never := []string{"github.com/other/*"}
	list := &sourcev1.ListRepositoriesResponse{}
	open, some := repos(0), repos(10)
	fill := func(from []*sourcev1.Repository) func() proto.Message {
		return func() proto.Message {
			list.Repositories = append(list.Repositories[:0], from...)
			return list
		}
	}
	tl, one := &taskv1.ListTasksResponse{Tasks: tasks}, &taskv1.GetTaskResponse{Task: tasks[0]}
	run("no_list", nil, rpc("source", src, "ListRepositories"), fill(open))
	run("repositories_100", never, rpc("source", src, "ListRepositories"), fill(open))
	run("repositories_100_drop_10", never, rpc("source", src, "ListRepositories"), fill(some))
	run("tasks_100", never, rpc("task", task, "ListTasks"), func() proto.Message { return tl })
	run("task", never, rpc("task", task, "GetTask"), func() proto.Message { return one })
}
