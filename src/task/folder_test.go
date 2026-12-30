package task

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// fp makes a test path of the platform: with a drive on Windows, slashes as the system has them.
func fp(slashed string) string {
	if runtime.GOOS == "windows" {
		slashed = "C:" + slashed
	}
	return filepath.FromSlash(slashed)
}

func titles(ts []*taskv1.Task) []string {
	out := make([]string, 0, len(ts))
	for _, k := range ts {
		out = append(out, k.GetTitle())
	}
	return out
}

// TestFolderScope (owner ask 2026-12-14): an agent in a folder that is no git repository
// lists the open work of the project bound to that folder, not every project's.
func TestFolderScope(t *testing.T) {
	t.Parallel()
	st := openStore(t)
	ctx := t.Context()
	ahto := add(t, st, "", "ahto", func(r *taskv1.AddTaskRequest) { r.Folders = []string{fp("/x/ahto/")} })
	add(t, st, ahto.GetId(), "ahto step", func(r *taskv1.AddTaskRequest) { r.State = taskv1.State_STATE_READY })
	croai := add(t, st, "", "croai")
	plan := add(t, st, croai.GetId(), "croai plan")
	add(t, st, plan.GetId(), "croai step", func(r *taskv1.AddTaskRequest) { r.State = taskv1.State_STATE_READY })
	add(t, st, "", "other")

	if got := ahto.GetFolders(); !slices.Equal(got, []string{fp("/x/ahto")}) {
		t.Errorf("folders = %v, want cleaned [/x/ahto]", got)
	}
	// Bind croai with UpdateTask, the way an agent binds an existing project.
	up, err := st.UpdateTask(ctx, &taskv1.UpdateTaskRequest{Id: croai.GetId(),
		Task: &taskv1.Task{Folders: []string{fp("/x/croai"), fp("/x/croai/./")}}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"folders"}}})
	if err != nil || !slices.Equal(up.GetTask().GetFolders(), []string{fp("/x/croai")}) {
		t.Fatalf("update folders: %v %v", up.GetTask().GetFolders(), err)
	}

	list := func(req *taskv1.ListTasksRequest) *taskv1.ListTasksResponse {
		t.Helper()
		resp, err := st.ListTasks(ctx, req)
		if err != nil {
			t.Fatalf("list %v: %v", req, err)
		}
		return resp
	}
	got := list(&taskv1.ListTasksRequest{Folder: fp("/x/croai/presenter")})
	if want := []string{"croai", "croai plan", "croai step"}; !slices.Equal(titles(got.GetTasks()), want) || got.GetTotal() != 3 || got.GetHint() != "" {
		t.Errorf("folder /x/croai/presenter = %v (total %d, hint %q), want %v", titles(got.GetTasks()), got.GetTotal(), got.GetHint(), want)
	}
	if got := list(&taskv1.ListTasksRequest{Folder: fp("/x/croai"), Depth: 1}); !slices.Equal(titles(got.GetTasks()), []string{"croai", "croai plan"}) {
		t.Errorf("folder with depth 1 = %v", titles(got.GetTasks()))
	}
	ready := list(&taskv1.ListTasksRequest{Folder: fp("/x/croai"), States: []taskv1.State{taskv1.State_STATE_READY}})
	if !slices.Equal(titles(ready.GetTasks()), []string{"croai step"}) {
		t.Errorf("folder with state = %v", titles(ready.GetTasks()))
	}

	// A nested binding wins over its parent folder: the longest path.
	add(t, st, croai.GetId(), "presenter", func(r *taskv1.AddTaskRequest) { r.Folders = []string{fp("/x/croai/presenter")} })
	if got := list(&taskv1.ListTasksRequest{Folder: fp("/x/croai/presenter/src")}); !slices.Equal(titles(got.GetTasks()), []string{"presenter"}) {
		t.Errorf("nested binding = %v", titles(got.GetTasks()))
	}

	// /x/croai does not hold /x/croaix: whole path segments only.
	miss := list(&taskv1.ListTasksRequest{Folder: fp("/x/croaix")})
	if len(miss.GetTasks()) != 0 || !strings.Contains(miss.GetHint(), "No project is bound to "+fp("/x/croaix")) || !strings.Contains(miss.GetHint(), "folders") {
		t.Errorf("folder /x/croaix = %v, hint %q", titles(miss.GetTasks()), miss.GetHint())
	}

	for name, req := range map[string]*taskv1.ListTasksRequest{
		"parent_id": {Folder: fp("/x/croai"), ParentId: croai.GetId()},
		"roots":     {Folder: fp("/x/croai"), Roots: true},
		"relative":  {Folder: "croai"},
	} {
		if _, err := st.ListTasks(ctx, req); status.Code(err) != codes.InvalidArgument {
			t.Errorf("list with %s: %v, want INVALID_ARGUMENT", name, err)
		}
	}
	if _, err := st.AddTask(ctx, &taskv1.AddTaskRequest{Title: "rel", Folders: []string{"x/rel"}}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("add with a relative folder: %v, want INVALID_ARGUMENT", err)
	}
	if _, err := st.UpdateTask(ctx, &taskv1.UpdateTaskRequest{Id: ahto.GetId(), Task: &taskv1.Task{Folders: []string{""}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"folders"}}}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("update with an empty folder: %v, want INVALID_ARGUMENT", err)
	}

	// ListNext scopes the same way.
	next, err := st.ListNext(ctx, &taskv1.ListNextRequest{Folder: fp("/x/croai/presenter/../notes")})
	if err != nil || !slices.Equal(titles(next.GetTasks()), []string{"croai step"}) {
		t.Errorf("next for /x/croai/notes = %v, %v", titles(next.GetTasks()), err)
	}
	if next, err := st.ListNext(ctx, &taskv1.ListNextRequest{Folder: fp("/x/croaix")}); err != nil || len(next.GetTasks()) != 0 || !strings.Contains(next.GetHint(), "No project is bound") {
		t.Errorf("next for /x/croaix = %v, hint %q, %v", titles(next.GetTasks()), next.GetHint(), err)
	}
	if _, err := st.ListNext(ctx, &taskv1.ListNextRequest{Folder: fp("/x/croai"), ParentId: croai.GetId()}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("next with folder and parent_id: %v, want INVALID_ARGUMENT", err)
	}

	// Folders travel in the op log: an export imported on another node binds the same.
	ex, err := st.Export(ctx, &taskv1.ExportRequest{})
	if err != nil {
		t.Fatal(err)
	}
	dst := openStore(t)
	if _, err := dst.Import(ctx, &taskv1.ImportRequest{Export: ex.GetExport()}); err != nil {
		t.Fatal(err)
	}
	moved, err := dst.ListTasks(ctx, &taskv1.ListTasksRequest{Folder: fp("/x/ahto")})
	if err != nil || !slices.Equal(titles(moved.GetTasks()), []string{"ahto", "ahto step"}) || !slices.Equal(moved.GetTasks()[0].GetFolders(), []string{fp("/x/ahto")}) {
		t.Errorf("after import, folder /x/ahto = %v, %v", titles(moved.GetTasks()), err)
	}
}

// BenchmarkListTasksFolder lists one project of five (200 tasks each). ParentID is the
// existing scoped list (main's path); Folder is the same list found by the folder bound to
// the project, so the difference is the cost of finding the project.
func BenchmarkListTasksFolder(b *testing.B) {
	st := openStore(b)
	var target string
	for p := range 5 {
		root := add(b, st, "", "project", func(r *taskv1.AddTaskRequest) {
			if p == 3 {
				r.Folders = []string{fp("/x/proj3")}
			}
		})
		if p == 3 {
			target = root.GetId()
		}
		for range 200 {
			add(b, st, root.GetId(), "step")
		}
	}
	for name, req := range map[string]*taskv1.ListTasksRequest{
		"ParentID": {ParentId: target, PageSize: 50},
		"Folder":   {Folder: fp("/x/proj3/sub"), PageSize: 50},
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := st.ListTasks(b.Context(), req); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
