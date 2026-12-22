package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	depsv1 "github.com/inorbithr/ahto/sdk/go/ahto/deps/v1"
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
)

// neverStore gives f's never_share list a real task store to judge by, wired as cli/settings.go does.
func neverStore(t *testing.T, f *fixture) (*task.Store, *task.Server) {
	t.Helper()
	st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(t.TempDir(), "tasks.duckdb")}, task.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	ts := task.NewServer(st, nil)
	f.svc.TaskRepo, f.svc.TaskRepos = ts.RepositoryOf, ts.RepositoriesOf
	f.svc.ArtifactRepos, f.svc.BlobRepos = ts.ArtifactRepositoriesOf, ts.BlobRepositoriesOf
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

// A request is judged by every name it holds, at any depth, and a search by a commit alone is
// about the one repository that has it.
func TestNeverShareRequestNames(t *testing.T) {
	f, _, admin, _, _ := neverFixture(t)
	repoOf := map[string]string{"in": "1", "out": "3"}
	f.svc.TaskRepo = func(id string) (string, bool) { r, ok := repoOf[id]; return r, ok }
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
