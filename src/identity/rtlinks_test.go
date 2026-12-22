package identity

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	depsv1 "github.com/inorbithr/ahto/sdk/go/ahto/deps/v1"
	functionv1 "github.com/inorbithr/ahto/sdk/go/ahto/function/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/protocol/transcode"
	"github.com/inorbithr/ahto/src/task"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// neverStore gives f's never_share list a real task store to judge by, wired as cli/settings.go does.
func neverStore(t testing.TB, f *fixture) (*task.Store, *task.Server) {
	t.Helper()
	st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(t.TempDir(), "tasks.duckdb")}, task.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ts := task.NewServer(st, nil)
	f.svc.TaskRepo, f.svc.TaskRepos = ts.RepositoryOf, ts.RepositoriesOf
	f.svc.ArtifactRepos, f.svc.BlobBarred = ts.ArtifactRepositoriesOf, ts.BlobBarred
	return st, ts
}

// The task "out" belongs to the barred repository 3 (github.com/other/secret), "in" to an open one.
func TestNeverShareTaskEnds(t *testing.T) {
	f, _, admin, _, _ := neverFixture(t)
	repoOf := map[string]string{"in": "1", "out": "3", "none": ""}
	f.svc.TaskRepo = func(id string) (string, bool) { r, ok := repoOf[id]; return r, ok }
	rpc := func(name, verb string) *transcode.Rpc {
		r := rpcOf(t, "task", taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods().ByName(protoreflect.Name(name)))
		r.Bindings = []transcode.Binding{{Verb: verb}}
		return r
	}
	const post, get = http.MethodPost, http.MethodGet
	for _, c := range []struct {
		name, method, verb string
		req                proto.Message
		want               codes.Code
	}{
		{"control: barred id", "GetTask", get, &taskv1.GetTaskRequest{Id: "out"}, codes.PermissionDenied},
		{"control: barred id, write", "SetState", post, &taskv1.SetStateRequest{Id: "out"}, codes.PermissionDenied},
		{"control: open id", "GetTask", get, &taskv1.GetTaskRequest{Id: "in"}, codes.OK},
		{"link to barred", "AddLink", post, &taskv1.AddLinkRequest{FromId: "in", ToId: "out"}, codes.PermissionDenied},
		{"link from barred", "AddLink", post, &taskv1.AddLinkRequest{FromId: "out", ToId: "in"}, codes.PermissionDenied},
		{"unlink barred", "RemoveLink", post, &taskv1.RemoveLinkRequest{FromId: "out", ToId: "in"}, codes.PermissionDenied},
		{"add before barred", "AddTask", post, &taskv1.AddTaskRequest{ParentId: "in", Title: "x", BeforeId: "out"}, codes.PermissionDenied},
		{"move after barred", "MoveTask", post, &taskv1.MoveTaskRequest{Id: "in", ParentId: "in", AfterId: "out"}, codes.PermissionDenied},
		{"issue in barred", "AddTask", post, &taskv1.AddTaskRequest{ParentId: "in", Title: "x", Issue: &taskv1.IssueRef{Kind: "github_issue", Repo: "github.com/other/secret", Number: 1}}, codes.PermissionDenied},
		{"retarget to barred", "UpdateTask", post, &taskv1.UpdateTaskRequest{Id: "in", Task: &taskv1.Task{RepositoryId: "3"}}, codes.PermissionDenied},
		{"role on barred root task", "ClaimRole", post, &taskv1.ClaimRoleRequest{Project: "out", Name: "lead"}, codes.PermissionDenied},
		{"role read on barred root task", "GetRole", get, &taskv1.GetRoleRequest{Project: "out", Name: "lead"}, codes.PermissionDenied},
	} {
		_, err := f.svc.Authorize(admin, rpc(c.method, c.verb), c.req)
		if got := status.Code(err); got != c.want {
			t.Errorf("%s: %s = %v, want %v", c.name, c.method, got, c.want)
		}
	}
	// The answer about an open task must not carry the title and state of a barred one.
	ans := func() *taskv1.GetTaskResponse {
		return &taskv1.GetTaskResponse{Task: &taskv1.Task{Id: "in", RepositoryId: "1"},
			Links: []*taskv1.Link{{FromId: "in", ToId: "out", Title: "LAB_FAKE secret title", State: taskv1.State_STATE_DOING}}}
	}
	m := ans()
	r := f.svc.Redact(admin, rpc("GetTask", get))
	if r == nil {
		t.Fatal("no filter for the admin")
	}
	if err := r(m); err != nil {
		t.Fatal(err)
	}
	if len(m.Links) != 0 {
		t.Errorf("GetTask links: %q of a barred task is served", m.Links[0].Title)
	}
}

// The same through a real store: gate, store, filter, in the order a request meets them.
func TestNeverShareLinkEndToEnd(t *testing.T) {
	f, _, admin, _, visitor := neverFixture(t)
	f.svc.Public = true
	st, _ := neverStore(t, f)
	add := func(title, repo string) string {
		r, err := st.AddTask(t.Context(), &taskv1.AddTaskRequest{Title: title, RepositoryId: repo})
		if err != nil {
			t.Fatal(err)
		}
		return r.GetTask().GetId()
	}
	open, open2, barred := add("open", "1"), add("open two", "1"), add("LAB_FAKE secret title", "3")
	dep := taskv1.LinkKind_LINK_KIND_DEPENDS_ON
	if _, err := st.AddLink(t.Context(), &taskv1.AddLinkRequest{FromId: open, ToId: barred, Kind: dep}); err != nil {
		t.Fatal(err)
	}
	rpc := func(name, verb string) *transcode.Rpc {
		r := rpcOf(t, "task", taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods().ByName(protoreflect.Name(name)))
		r.Bindings = []transcode.Binding{{Verb: verb}}
		return r
	}
	for who, c := range map[string]*protocol.Caller{"admin": admin, "visitor": visitor} {
		get := rpc("GetTask", http.MethodGet)
		if _, err := f.svc.Authorize(c, get, &taskv1.GetTaskRequest{Id: barred}); err == nil {
			t.Errorf("%s: control, the barred task itself is served", who)
		}
		req := &taskv1.GetTaskRequest{Id: open}
		if _, err := f.svc.Authorize(c, get, req); err != nil {
			t.Logf("%s: GetTask of the open task: %v", who, err)
			continue
		}
		m, err := st.GetTask(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.svc.Redact(c, get)(m); err != nil {
			t.Fatal(err)
		}
		for _, l := range m.Links {
			t.Errorf("%s: GetTask(open) serves the barred task: title %q state %v", who, l.Title, l.State)
		}
		w := rpc("AddLink", http.MethodPost)
		areq := &taskv1.AddLinkRequest{FromId: open2, ToId: barred, Kind: dep}
		if _, err := f.svc.Authorize(c, w, areq); err != nil {
			t.Logf("%s: AddLink refused: %v", who, err)
			continue
		}
		a, err := st.AddLink(t.Context(), areq)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.svc.Redact(c, w)(a); err != nil {
			t.Fatal(err)
		}
		t.Errorf("%s: AddLink(open, barred) wrote and answered title %q", who, a.GetLink().GetTitle())
	}
}

// A task that names no repository is judged by the tasks above it: one under a barred project is
// refused and left out of every list, and one under an open project is served.
func TestNeverShareChildTasksEndToEnd(t *testing.T) {
	f, _, admin, _, visitor := neverFixture(t)
	f.svc.Public = true
	st, _ := neverStore(t, f)
	add := func(parent, title, repo string) string {
		r, err := st.AddTask(t.Context(), &taskv1.AddTaskRequest{ParentId: parent, Title: title, RepositoryId: repo})
		if err != nil {
			t.Fatal(err)
		}
		return r.GetTask().GetId()
	}
	open := add("", "open", "1")
	openChild := add(open, "open child", "")
	openLeaf := add(openChild, "open grandchild", "")
	barred := add("", "LAB_FAKE project", "3")
	child := add(barred, "LAB_FAKE child", "")
	leaf := add(child, "LAB_FAKE grandchild", "")
	mixed := add(barred, "LAB_FAKE child about an open repository", "1")
	gone := add("", "LAB_FAKE removed project", "3")
	goneLeaf := add(add(gone, "LAB_FAKE removed child", ""), "LAB_FAKE removed grandchild", "")
	if _, err := st.RemoveTask(t.Context(), &taskv1.RemoveTaskRequest{Id: gone}); err != nil {
		t.Fatal(err)
	}
	rpc := func(name, verb string) *transcode.Rpc {
		r := rpcOf(t, "task", taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods().ByName(protoreflect.Name(name)))
		r.Bindings = []transcode.Binding{{Verb: verb}}
		return r
	}
	for who, c := range map[string]*protocol.Caller{"admin": admin, "visitor": visitor} {
		get := rpc("GetTask", http.MethodGet)
		for _, id := range []string{barred, child, leaf, mixed, goneLeaf} {
			if _, err := f.svc.Authorize(c, get, &taskv1.GetTaskRequest{Id: id}); err == nil {
				t.Errorf("%s: GetTask of a task under a barred project is allowed (%s)", who, id)
			}
		}
		for _, id := range []string{open, openChild, openLeaf} {
			if _, err := f.svc.Authorize(c, get, &taskv1.GetTaskRequest{Id: id}); err != nil {
				t.Errorf("%s: GetTask under the open project: %v", who, err)
			}
		}
		list := rpc("ListTasks", http.MethodGet)
		req := &taskv1.ListTasksRequest{}
		if _, err := f.svc.Authorize(c, list, req); err != nil {
			t.Fatalf("%s: ListTasks: %v", who, err)
		}
		m, err := st.ListTasks(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(m.GetTasks()); n != 7 {
			t.Fatalf("control: the store lists %d tasks, want 7", n)
		}
		if err := filterAnswer(t, f, c, list, m); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, k := range m.GetTasks() {
			got = append(got, k.GetId())
		}
		if want := []string{open, openChild, openLeaf}; !slices.Equal(got, want) {
			t.Errorf("%s: ListTasks serves %d tasks, want the 3 of the open project: %v", who, len(got), m.GetTasks())
		}
	}
	// A miss holds only a part of its task, and is judged by the tasks above it all the same.
	for _, id := range []string{leaf, openLeaf} {
		if _, err := st.UpdateTask(t.Context(), &taskv1.UpdateTaskRequest{Id: id, Task: &taskv1.Task{DueOn: "2020-01-01"},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"due_on"}}}); err != nil {
			t.Fatal(err)
		}
	}
	late, err := st.ListLate(t.Context(), &taskv1.ListLateRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(late.GetTasks()); n != 2 {
		t.Fatalf("control: the store lists %d late tasks, want 2", n)
	}
	if err := filterAnswer(t, f, admin, rpc("ListLate", http.MethodGet), late); err != nil {
		t.Fatal(err)
	}
	if got := late.GetTasks(); len(got) != 1 || got[0].GetTask().GetId() != openLeaf {
		t.Errorf("ListLate serves %v, want only the task of the open project", got)
	}
	w := rpc("SetState", http.MethodPost)
	if _, err := f.svc.Authorize(admin, w, &taskv1.SetStateRequest{Id: leaf}); status.Code(err) != codes.PermissionDenied {
		t.Errorf("SetState under a barred project = %v, want PermissionDenied", err)
	}
	if _, err := f.svc.Authorize(admin, w, &taskv1.SetStateRequest{Id: openLeaf}); err != nil {
		t.Errorf("SetState under the open project: %v", err)
	}
}

// The history of a barred task: live (control), deleted, and barred only by its issue link.
func TestNeverShareHistoryEndToEnd(t *testing.T) {
	f, _, _, _, visitor := neverFixture(t)
	f.svc.Public = true
	st, _ := neverStore(t, f)
	add := func(req *taskv1.AddTaskRequest) string {
		req.Title, req.Body = "LAB_FAKE title", "LAB_FAKE body"
		r, err := st.AddTask(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		return r.GetTask().GetId()
	}
	issue := &taskv1.IssueRef{Kind: "github_issue", Repo: "github.com/other/secret", Number: 1}
	live, gone, linked := add(&taskv1.AddTaskRequest{RepositoryId: "3"}), add(&taskv1.AddTaskRequest{RepositoryId: "3"}), add(&taskv1.AddTaskRequest{Issue: issue})
	if _, err := st.RemoveTask(t.Context(), &taskv1.RemoveTaskRequest{Id: gone}); err != nil {
		t.Fatal(err)
	}
	md := taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods()
	for _, c := range []struct{ name, id string }{{"live (control)", live}, {"deleted", gone}, {"issue link only", linked}} {
		for _, m := range []string{"ListHistory", "GetTask"} {
			r := rpcOf(t, "task", md.ByName(protoreflect.Name(m)))
			r.Bindings = []transcode.Binding{{Verb: http.MethodGet}}
			var req, resp proto.Message
			var err error
			if m == "GetTask" {
				q := &taskv1.GetTaskRequest{Id: c.id}
				req = q
				resp, err = st.GetTask(t.Context(), q)
			} else {
				q := &taskv1.ListHistoryRequest{TaskId: c.id}
				req = q
				resp, err = st.ListHistory(t.Context(), q)
			}
			if err != nil {
				t.Logf("%s %s: store: %v", c.name, m, err)
				continue
			}
			if _, err := f.svc.Authorize(visitor, r, req); err != nil {
				t.Logf("%s %s: refused %v", c.name, m, status.Code(err))
				continue
			}
			if err := f.svc.Redact(visitor, r)(resp); err != nil {
				t.Logf("%s %s: filtered %v", c.name, m, status.Code(err))
				continue
			}
			if h, ok := resp.(*taskv1.ListHistoryResponse); ok && len(h.GetOps()) == 0 {
				t.Logf("%s %s: no rows", c.name, m)
				continue
			}
			b, _ := protojson.Marshal(resp)
			t.Errorf("%s %s is served; it holds the title %v, the body %v", c.name, m, strings.Contains(string(b), "LAB_FAKE title"), strings.Contains(string(b), "LAB_FAKE body"))
		}
	}
}

// Every read of an artifact, through a real store: what belongs to a barred project never leaves
// (artifact, versions, comments, ops, the watch feed, the blob's bytes), and the same reads of an
// open project are served whole.
func TestNeverShareArtifactsEndToEnd(t *testing.T) {
	f, _, admin, _, visitor := neverFixture(t)
	f.svc.Public = true
	st, ts := neverStore(t, f)
	as := ts.Artifacts()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	type made struct{ project, id, sha, mark string }
	build := func(mark string, req *taskv1.AddTaskRequest) made {
		req.Title = mark
		p, err := st.AddTask(ctx, req)
		must(err)
		m := made{project: p.GetTask().GetId(), mark: mark}
		data := []byte("\x89PNG\r\n\x1a\n" + mark)
		sum := sha256.Sum256(data)
		m.sha = hex.EncodeToString(sum[:])
		_, err = st.PutBlob(ctx, m.project, m.sha, "image/png", int64(len(data)), 0, data)
		must(err)
		a, err := as.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: m.project, Title: mark, Kind: "image"})
		must(err)
		m.id = a.GetArtifact().GetId()
		v, err := as.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: m.id, Note: mark, Body: &artifactv1.AddVersionRequest_Blob{
			Blob: &artifactv1.BlobRef{Sha256: m.sha, Bytes: int64(len(data)), MediaType: "image/png"}}})
		must(err)
		_, err = as.AddComment(ctx, &artifactv1.AddCommentRequest{Id: m.id, VersionId: v.GetOp().GetId(), Text: mark})
		must(err)
		return m
	}
	open := build("LAB_OPEN", &taskv1.AddTaskRequest{RepositoryId: "1"})
	barred := []made{
		build("LAB_FAKE own", &taskv1.AddTaskRequest{RepositoryId: "3"}),
		build("LAB_FAKE issue", &taskv1.AddTaskRequest{Issue: &taskv1.IssueRef{Kind: "github_issue", Repo: "github.com/other/secret", Number: 1}}),
	}
	gone := build("LAB_FAKE removed", &taskv1.AddTaskRequest{RepositoryId: "3"})
	_, err := st.RemoveTask(ctx, &taskv1.RemoveTaskRequest{Id: gone.project})
	must(err)
	barred = append(barred, gone)

	// serve is what a caller gets: the gate, the store, the filter. "" when it is refused.
	serve := func(c *protocol.Caller, name string, req proto.Message, call func() (proto.Message, error)) string {
		t.Helper()
		r := readRPC(t, "artifact", artifactv1.File_ahto_artifact_v1_artifact_proto.Services().ByName("ArtifactService").Methods().ByName(protoreflect.Name(name)))
		if _, err := f.svc.Authorize(c, r, req); err != nil {
			return ""
		}
		m, err := call()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := f.svc.Redact(c, r)(m); err != nil {
			return ""
		}
		if b, ok := m.(*artifactv1.GetBlobResponse); ok {
			return string(b.GetData())
		}
		return answerText(t, m)
	}
	reads := func(c *protocol.Caller, m made) map[string]string {
		get, list := &artifactv1.GetArtifactRequest{Id: m.id}, &artifactv1.ListArtifactsRequest{Project: m.project}
		vers, comm := &artifactv1.ListVersionsRequest{Id: m.id}, &artifactv1.ListCommentsRequest{Id: m.id}
		ops, blob := &artifactv1.ListArtifactOpsRequest{Id: m.id}, &artifactv1.GetBlobRequest{Sha256: m.sha}
		out := map[string]string{
			"GetArtifact":     serve(c, "GetArtifact", get, func() (proto.Message, error) { return as.GetArtifact(ctx, get) }),
			"ListArtifacts":   serve(c, "ListArtifacts", list, func() (proto.Message, error) { return as.ListArtifacts(ctx, list) }),
			"ListVersions":    serve(c, "ListVersions", vers, func() (proto.Message, error) { return as.ListVersions(ctx, vers) }),
			"ListComments":    serve(c, "ListComments", comm, func() (proto.Message, error) { return as.ListComments(ctx, comm) }),
			"ListArtifactOps": serve(c, "ListArtifactOps", ops, func() (proto.Message, error) { return as.ListArtifactOps(ctx, ops) }),
			"GetBlob":         serve(c, "GetBlob", blob, func() (proto.Message, error) { return as.GetBlob(ctx, blob) }),
		}
		all, err := st.ListArtifactOps(ctx, m.id, true)
		must(err)
		for _, w := range []*artifactv1.WatchArtifactsRequest{{}, {Artifact: m.id}, {Project: m.project}} {
			for _, op := range all {
				resp := &artifactv1.WatchArtifactsResponse{Op: &artifactv1.ArtifactOp{Id: op.ID, Kind: op.Kind, ArtifactId: m.id, Body: m.mark}}
				out["WatchArtifacts"] += serve(c, "WatchArtifacts", w, func() (proto.Message, error) { return resp, nil })
			}
		}
		return out
	}
	for who, c := range map[string]*protocol.Caller{"admin": admin, "visitor": visitor} {
		for _, m := range barred {
			for name, got := range reads(c, m) {
				if strings.Contains(got, "LAB_FAKE") || strings.Contains(got, m.id) {
					t.Errorf("%s: %s serves %q of a barred project", who, name, m.mark)
				}
			}
		}
		every := &artifactv1.ListArtifactsRequest{}
		got := serve(c, "ListArtifacts", every, func() (proto.Message, error) { return as.ListArtifacts(ctx, every) })
		if !strings.Contains(got, "LAB_OPEN") || strings.Contains(got, "LAB_FAKE") {
			t.Errorf("%s: the list of every project's artifacts: %s", who, got)
		}
	}
	for name, got := range reads(admin, open) {
		if !strings.Contains(got, "LAB_OPEN") {
			t.Errorf("control: %s of an open project answers %q", name, got)
		}
	}
}

// An open and a barred project can hold the same bytes: the open one keeps them, and a hash only a
// barred project holds cannot be named, or read, through an open one.
func TestNeverShareSharedBlob(t *testing.T) {
	f, _, admin, _, visitor := neverFixture(t)
	f.svc.Public = true
	st, ts := neverStore(t, f)
	as := ts.Artifacts()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	project := func(repo string) string {
		p, err := st.AddTask(ctx, &taskv1.AddTaskRequest{Title: "p", RepositoryId: repo})
		must(err)
		return p.GetTask().GetId()
	}
	open, barred := project("1"), project("3")
	picture := func(mark string) ([]byte, *artifactv1.BlobRef) {
		data := []byte("\x89PNG\r\n\x1a\n" + mark)
		sum := sha256.Sum256(data)
		return data, &artifactv1.BlobRef{Sha256: hex.EncodeToString(sum[:]), Bytes: int64(len(data)), MediaType: "image/png"}
	}
	put := func(project string, data []byte, r *artifactv1.BlobRef) {
		t.Helper()
		_, err := st.PutBlob(ctx, project, r.Sha256, r.MediaType, r.Bytes, 0, data)
		must(err)
	}
	artifact := func(project, kind string) string {
		a, err := as.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: project, Title: "a", Kind: kind})
		must(err)
		return a.GetArtifact().GetId()
	}
	blobVersion := func(id string, r *artifactv1.BlobRef) *artifactv1.AddVersionRequest {
		return &artifactv1.AddVersionRequest{Id: id, Body: &artifactv1.AddVersionRequest_Blob{Blob: r}}
	}
	refused := func(c *protocol.Caller, name, verb string, req proto.Message) bool {
		t.Helper()
		md := artifactv1.File_ahto_artifact_v1_artifact_proto.Services().ByName("ArtifactService").Methods().ByName(protoreflect.Name(name))
		r := readRPC(t, "artifact", md)
		if verb == http.MethodPost {
			r = rpcOf(t, "artifact", md)
			r.Bindings = []transcode.Binding{{Verb: verb}}
		}
		_, err := f.svc.Authorize(c, r, req)
		return status.Code(err) == codes.PermissionDenied
	}

	both, bothRef := picture("both")
	put(barred, both, bothRef)
	if !refused(admin, "GetBlob", http.MethodGet, &artifactv1.GetBlobRequest{Sha256: bothRef.Sha256}) {
		t.Error("a blob only a barred project holds is served")
	}
	upload := &artifactv1.PutBlobRequest{Project: open, Sha256: bothRef.Sha256, MediaType: bothRef.MediaType, Bytes: bothRef.Bytes, Data: both}
	if refused(admin, "PutBlob", http.MethodPost, upload) {
		t.Error("an upload to an open project is refused for what a barred one holds")
	}
	upload.Project = barred
	if !refused(admin, "PutBlob", http.MethodPost, upload) {
		t.Error("an upload to a barred project is served")
	}
	put(open, both, bothRef)
	openID := artifact(open, "image")
	if refused(admin, "AddVersion", http.MethodPost, blobVersion(openID, bothRef)) {
		t.Error("an open artifact cannot name a picture its project was sent")
	}
	for _, p := range []string{openID, artifact(barred, "image")} {
		_, err := as.AddVersion(ctx, blobVersion(p, bothRef))
		must(err)
	}
	for who, c := range map[string]*protocol.Caller{"admin": admin, "visitor": visitor} {
		if refused(c, "GetBlob", http.MethodGet, &artifactv1.GetBlobRequest{Sha256: bothRef.Sha256}) {
			t.Errorf("%s: the picture of an open project is refused for a barred one that holds it too", who)
		}
	}

	hidden, hiddenRef := picture("hidden")
	put(barred, hidden, hiddenRef)
	for what, req := range map[string]*artifactv1.AddVersionRequest{
		"a blob": blobVersion(openID, hiddenRef),
		"code":   {Id: openID, Body: &artifactv1.AddVersionRequest_Code{Code: &artifactv1.CodeBody{Blob: hiddenRef}}},
		"a site": {Id: openID, Body: &artifactv1.AddVersionRequest_Site{Site: &artifactv1.SiteBody{Files: []*artifactv1.SiteFile{{Path: "ok", Blob: bothRef}, {Path: "x", Blob: hiddenRef}}}}},
	} {
		if !refused(admin, "AddVersion", http.MethodPost, req) {
			t.Errorf("an open artifact can name a barred project's hash as %s", what)
		}
	}
	// A version alone is no proof of the bytes: named by the owner here, or by a peer.
	_, err := as.AddVersion(ctx, blobVersion(openID, hiddenRef))
	must(err)
	if !refused(admin, "GetBlob", http.MethodGet, &artifactv1.GetBlobRequest{Sha256: hiddenRef.Sha256}) {
		t.Error("a version of an open artifact opens a barred project's blob")
	}

	must(st.Close()) // what cannot be read counts as barred
	for name, req := range map[string]proto.Message{
		"GetBlob": &artifactv1.GetBlobRequest{Sha256: bothRef.Sha256}, "GetArtifact": &artifactv1.GetArtifactRequest{Id: openID}, "ListArtifacts": &artifactv1.ListArtifactsRequest{Project: open},
	} {
		if !refused(admin, name, http.MethodGet, req) {
			t.Errorf("%s is served when the store cannot say whose it is", name)
		}
	}
}

// Only the open projects of a shared picture open it: one was sent the bytes, and one, the same or
// another, shows it to the caller. A private copy in an open project does not open it because a
// barred one shares it. The picture of an MCP answer goes by the same rule.
func TestNeverShareBlobOpenHolders(t *testing.T) {
	f, _, admin, _, visitor := neverFixture(t)
	f.svc.Public = true
	st, ts := neverStore(t, f)
	own := task.NewServer(st, nil).Artifacts() // the owner's own calls
	ts.WithRoleView(func(ctx context.Context) bool { return f.svc.MayWriteTask(ctx, "") }).WithBlobView(f.svc.MayReadBlob)
	as := ts.Artifacts()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	project := func(repo string) string {
		p, err := st.AddTask(ctx, &taskv1.AddTaskRequest{Title: "p", RepositoryId: repo})
		must(err)
		return p.GetTask().GetId()
	}
	open, open2, barred := project("1"), project("2"), project("3")
	calls := artifactv1.File_ahto_artifact_v1_artifact_proto.Services().ByName("ArtifactService").Methods()
	getBlob, getArtifact := readRPC(t, "artifact", calls.ByName("GetBlob")), readRPC(t, "artifact", calls.ByName("GetArtifact"))
	put := rpcOf(t, "artifact", calls.ByName("PutBlob"))
	put.Bindings = []transcode.Binding{{Verb: http.MethodPost}}
	// add stores a picture in a project: only its bytes, or also a version of an artifact. It
	// answers the artifact's id.
	add := func(project string, data []byte, r *artifactv1.BlobRef, upload, version, private bool) string {
		t.Helper()
		if upload {
			_, err := st.PutBlob(ctx, project, r.Sha256, r.MediaType, r.Bytes, 0, data)
			must(err)
		}
		if !version {
			return ""
		}
		a, err := own.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: project, Title: "a", Kind: "image", Private: private})
		must(err)
		_, err = own.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: a.GetArtifact().GetId(), Body: &artifactv1.AddVersionRequest_Blob{Blob: r}})
		must(err)
		return a.GetArtifact().GetId()
	}
	for _, c := range []struct {
		what                     string
		upload, version, private bool // the open project's copy
		barred                   bool // the barred project shares the picture too
		visitor, admin           bool // served
		flip                     bool // the open copy is shared, or made private, after its version is written
		split                    bool // the version is in a second open project
	}{
		{"an open private copy, a barred shared one", true, true, true, true, false, true, false, false},
		{"an open upload, a barred shared one", true, false, false, true, false, true, false, false},
		{"an open shared copy, a barred shared one", true, true, false, true, true, true, false, false},
		{"an open version without the bytes, a barred shared one", false, true, false, true, false, false, false, false},
		{"an open shared copy alone", true, true, false, false, true, true, false, false},
		{"an open copy made private, a barred shared one", true, true, false, true, false, true, true, false},
		{"an open version from before it was shared, a barred shared one", true, true, true, true, false, true, true, false},
		{"an upload and a shared version in two open projects", true, true, false, false, true, true, false, true},
		{"an upload and a shared version in two open projects, a barred shared one", true, true, false, true, true, true, false, true},
		{"an upload and a private version in two open projects, a barred shared one", true, true, true, true, false, true, false, true},
	} {
		data := []byte("\x89PNG\r\n\x1a\n" + c.what)
		sum := sha256.Sum256(data)
		r := &artifactv1.BlobRef{Sha256: hex.EncodeToString(sum[:]), Bytes: int64(len(data)), MediaType: "image/png"}
		if c.barred {
			add(barred, data, r, true, true, false)
		}
		in := open
		if c.split {
			add(open, data, r, c.upload, false, false)
			in = open2
		}
		id := add(in, data, r, c.upload && !c.split, c.version, c.private)
		if c.flip {
			_, err := own.SetArtifactPrivate(ctx, &artifactv1.SetArtifactPrivateRequest{Id: id, Private: !c.private})
			must(err)
		}
		var answer []byte // the JSON of GetArtifact, as the MCP result hook is given it
		if id != "" {
			a, err := own.GetArtifact(ctx, &artifactv1.GetArtifactRequest{Id: id})
			must(err)
			answer, err = protojson.MarshalOptions{UseProtoNames: true}.Marshal(a)
			must(err)
		}
		for who, x := range map[string]struct {
			c    *protocol.Caller
			want bool
		}{"visitor": {visitor, c.visitor}, "admin": {admin, c.admin}} {
			_, err := f.svc.Authorize(x.c, getBlob, &artifactv1.GetBlobRequest{Sha256: r.Sha256})
			if x.want && err != nil || !x.want && status.Code(err) != codes.PermissionDenied {
				t.Errorf("%s: %s: GetBlob = %v, served should be %v", c.what, who, err, x.want)
			}
			if id == "" {
				continue
			}
			_, extra := as.MCPResult(protocol.WithCaller(ctx, x.c), getArtifact, answer)
			if got := len(extra) == 1; got != x.want {
				t.Errorf("%s: %s: the picture is in the MCP answer: %v, want %v", c.what, who, got, x.want)
			}
		}
		// An upload is judged by its project alone: the answer never tells what a barred one holds.
		if _, err := f.svc.Authorize(admin, put, &artifactv1.PutBlobRequest{Project: open, Sha256: r.Sha256, MediaType: r.MediaType, Bytes: r.Bytes, Data: data}); err != nil {
			t.Errorf("%s: an upload to the open project: %v", c.what, err)
		}
	}
	// The store's answer to a first chunk is the same for bytes a barred project holds and for new ones.
	held, fresh := []byte("\x89PNG\r\n\x1a\nheld"), []byte("\x89PNG\r\n\x1a\nnew!")
	var got [2]task.BlobPut
	for i, data := range [][]byte{held, fresh} {
		sum := sha256.Sum256(data)
		sha := hex.EncodeToString(sum[:])
		if i == 0 {
			_, err := st.PutBlob(ctx, barred, sha, "image/png", int64(len(data)), 0, data)
			must(err)
		}
		p, err := st.PutBlob(ctx, open, sha, "image/png", int64(len(data)), 0, data[:4])
		must(err)
		got[i] = p
	}
	if got[0].Complete != got[1].Complete || got[0].Received != got[1].Received {
		t.Errorf("a first chunk answers %+v for held bytes, %+v for new ones", got[0], got[1])
	}
}

// A request is judged by every name it holds, at any depth, and a search by a commit alone is
// about the one repository that has it.
func TestNeverShareRequestNames(t *testing.T) {
	f, _, admin, _, _ := neverFixture(t)
	// "far" is about an issue of a repository on the list that was never in this lake.
	reposOf := map[string][]string{"in": {"1"}, "out": {"3"}, "far": {"github.com/other/never-added"}}
	f.svc.TaskRepos = func(id string) ([]string, error) { return reposOf[id], nil }
	calls := functionv1.File_ahto_function_v1_service_proto.Services().ByName("FunctionService").Methods()
	secret := &taskv1.IssueRef{Kind: "github_issue", Repo: "github.com/other/secret", Number: 1}
	public := &taskv1.IssueRef{Kind: "github_issue", Repo: "github.com/acme/x", Number: 1}
	tasks := taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods()
	deps := depsv1.File_ahto_deps_v1_deps_proto.Services().ByName("DepsService").Methods()
	source := sourcev1.File_ahto_source_v1_source_proto.Services().ByName("SourceService").Methods()
	for _, c := range []struct {
		what, backend string
		md            protoreflect.MethodDescriptor
		verb          string
		req           proto.Message
		refused       bool
	}{
		{"an issue of a barred repository", "task", tasks.ByName("AddTask"), http.MethodPost, &taskv1.AddTaskRequest{Title: "t", Issue: secret}, true},
		{"an issue of an open one", "task", tasks.ByName("AddTask"), http.MethodPost, &taskv1.AddTaskRequest{Title: "t", Issue: public}, false},
		{"an issue inside the task", "task", tasks.ByName("UpdateTask"), http.MethodPost, &taskv1.UpdateTaskRequest{Task: &taskv1.Task{Id: "in", Issue: secret}}, true},
		{"the task inside the request", "task", tasks.ByName("UpdateTask"), http.MethodPost, &taskv1.UpdateTaskRequest{Task: &taskv1.Task{Id: "out"}}, true},
		{"an open task", "task", tasks.ByName("UpdateTask"), http.MethodPost, &taskv1.UpdateTaskRequest{Task: &taskv1.Task{Id: "in"}}, false},
		{"a task of a repository not in the lake", "task", tasks.ByName("UpdateTask"), http.MethodPost, &taskv1.UpdateTaskRequest{Task: &taskv1.Task{Id: "far"}}, true},
		{"a role under one of a barred project", "task", tasks.ByName("ClaimRole"), http.MethodPost, &taskv1.ClaimRoleRequest{Project: "in", Parent: "out/lead"}, true},
		{"a role under one of an open project", "task", tasks.ByName("ClaimRole"), http.MethodPost, &taskv1.ClaimRoleRequest{Project: "in", Parent: "in/lead"}, false},
		{"a call over a barred repository", "function", calls.ByName("Call"), http.MethodPost, &functionv1.CallRequest{Name: "f", Repositories: []string{"github.com/acme/x", "github.com/other/secret"}}, true},
		{"a call over an open one", "function", calls.ByName("Call"), http.MethodPost, &functionv1.CallRequest{Name: "f", Repositories: []string{"github.com/acme/x"}}, false},
		{"a barred neighbour before", "task", tasks.ByName("MoveTask"), http.MethodPost, &taskv1.MoveTaskRequest{Id: "in", BeforeId: "out"}, true},
		{"a barred neighbour after", "task", tasks.ByName("MoveTask"), http.MethodPost, &taskv1.MoveTaskRequest{Id: "in", AfterId: "out"}, true},
		{"open neighbours", "task", tasks.ByName("MoveTask"), http.MethodPost, &taskv1.MoveTaskRequest{Id: "in", AfterId: "in"}, false},
		{"a version sync of a barred repository", "deps", deps.ByName("SyncVersions"), http.MethodPost, &depsv1.SyncVersionsRequest{Repos: []string{"github.com/acme/x", "github.com/other/secret"}}, true},
		{"a version sync of an open one", "deps", deps.ByName("SyncVersions"), http.MethodPost, &depsv1.SyncVersionsRequest{Repos: []string{"github.com/acme/x"}}, false},
		{"a search by a commit alone", "source", source.ByName("Search"), http.MethodGet, &sourcev1.SearchRequest{Text: "x", Commit: strings.Repeat("a", 40)}, true},
		{"a search by a commit of an open repository", "source", source.ByName("Search"), http.MethodGet, &sourcev1.SearchRequest{Text: "x", Repo: "github.com/acme/x", Commit: strings.Repeat("a", 40)}, false},
		{"a search at the head", "source", source.ByName("Search"), http.MethodGet, &sourcev1.SearchRequest{Text: "x", Commit: "HEAD"}, false},
	} {
		r := rpcOf(t, c.backend, c.md)
		r.Bindings = []transcode.Binding{{Verb: c.verb}}
		if _, err := f.svc.Authorize(admin, r, c.req); (err != nil) != c.refused {
			t.Errorf("%s: %v, want refused %v", c.what, err, c.refused)
		}
	}
	r := rpcOf(t, "deps", deps.ByName("SyncVersions"))
	r.Bindings = []transcode.Binding{{Verb: http.MethodPost}}
	resp := &depsv1.SyncVersionsResponse{Skipped: []string{"github.com/other/secret: no head", "github.com/acme/x: no head"}}
	if err := f.svc.Redact(admin, r)(resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Skipped) != 1 || !strings.HasPrefix(resp.Skipped[0], "github.com/acme/x") {
		t.Errorf("skipped kept %q", resp.Skipped)
	}
}
