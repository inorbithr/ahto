package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"testing"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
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
	// One message of an open stream: the function is made once, when the stream opens.
	b.Run("stream_message", func(b *testing.B) {
		if err := f.svc.Shares.SetNever(never); err != nil {
			b.Fatal(err)
		}
		edit := f.svc.Redact(&x, rpc("source", src, "WatchSnapshots"))
		rows, m := []*sourcev1.RepositorySnapshot{{Repo: "1"}}, &sourcev1.WatchSnapshotsResponse{}
		b.ReportAllocs()
		for b.Loop() {
			m.Repositories = append(m.Repositories[:0], rows...)
			if err := edit(m); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// BenchmarkRedactTaskList is the filter of one ListTasks answer from a real store: a project of
// tasks spread over parents, each parent looked up once. "store" is the list call itself.
func BenchmarkRedactTaskList(b *testing.B) {
	f, _, admin, _, _ := neverFixture(b)
	st, _ := neverStore(b, f)
	add := func(parent string) string {
		r, err := st.AddTask(b.Context(), &taskv1.AddTaskRequest{ParentId: parent, Title: "t", RepositoryId: "1"})
		if err != nil {
			b.Fatal(err)
		}
		return r.GetTask().GetId()
	}
	list := taskRPC(b, "ListTasks", http.MethodGet)
	for _, size := range [][2]int{{10, 10}, {50, 10}} {
		root := add("")
		for range size[0] {
			parent := add(root)
			for range size[1] - 1 {
				add(parent)
			}
		}
		req := &taskv1.ListTasksRequest{ParentId: root}
		m, err := st.ListTasks(b.Context(), req)
		if err != nil {
			b.Fatal(err)
		}
		name := fmt.Sprintf("tasks=%d/parents=%d", len(m.GetTasks()), size[0]+1)
		b.Run(name+"/store", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := st.ListTasks(b.Context(), req); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(name+"/filter", func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if err := f.svc.Redact(admin, list)(m); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkAuthorizeBlobRead is the check of one picture read by an admin: with a repository on the
// list the store answers which projects hold the blob, with no list it is not asked.
func BenchmarkAuthorizeBlobRead(b *testing.B) {
	f, _, admin, _, _ := neverFixture(b)
	st, ts := neverStore(b, f)
	p, err := st.AddTask(b.Context(), &taskv1.AddTaskRequest{Title: "p", RepositoryId: "1"})
	if err != nil {
		b.Fatal(err)
	}
	data := []byte("\x89PNG\r\n\x1a\nbench")
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	if _, err := st.PutBlob(b.Context(), p.GetTask().GetId(), sha, "image/png", int64(len(data)), 0, data); err != nil {
		b.Fatal(err)
	}
	a, err := ts.Artifacts().CreateArtifact(b.Context(), &artifactv1.CreateArtifactRequest{Project: p.GetTask().GetId(), Title: "a", Kind: "image"})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := ts.Artifacts().AddVersion(b.Context(), &artifactv1.AddVersionRequest{Id: a.GetArtifact().GetId(),
		Body: &artifactv1.AddVersionRequest_Blob{Blob: &artifactv1.BlobRef{Sha256: sha, Bytes: int64(len(data)), MediaType: "image/png"}}}); err != nil {
		b.Fatal(err)
	}
	rpc := readRPC(b, "artifact", artifactv1.File_ahto_artifact_v1_artifact_proto.Services().ByName("ArtifactService").Methods().ByName("GetBlob"))
	req := &artifactv1.GetBlobRequest{Sha256: sha}
	for _, never := range [][]string{{"github.com/other/*"}, nil} {
		b.Run(fmt.Sprintf("never=%d", len(never)), func(b *testing.B) {
			if err := f.svc.Shares.SetNever(never); err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := f.svc.Authorize(admin, rpc, req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
