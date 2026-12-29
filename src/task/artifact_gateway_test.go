package task_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol/gatewaytest"
	"github.com/inorbithr/ahto/src/task"
	"github.com/inorbithr/ahto/src/testmcp"
)

const picture = `{"kind":"diagram","title":"t","nodes":[{"id":"a","name":"A","x":0,"y":0,"w":10,"h":10},{"id":"b","name":"B","x":20,"y":0,"w":10,"h":10}],"edges":[{"from":"a","to":"b"}]}`

func code(err error) string { return status.Code(err).String() + ": " + status.Convert(err).Message() }

// Every ArtifactService rpc round-trips through the gateway: over gRPC the writes and the
// reads with their paging, and a refusal keeps its stable code.
func TestArtifactServiceGRPC(t *testing.T) {
	t.Parallel()
	addr, _ := gatewaytest.TaskGateway(t)
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx := t.Context()
	tasks, c := taskv1.NewTaskServiceClient(conn), artifactv1.NewArtifactServiceClient(conn)
	proj, err := tasks.AddTask(ctx, &taskv1.AddTaskRequest{Title: "p"})
	if err != nil {
		t.Fatal(err)
	}
	project := proj.GetTask().GetId()

	made, err := c.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: project, Title: "design", Kind: "picture"})
	if err != nil {
		t.Fatal(err)
	}
	id := made.GetArtifact().GetId()
	if id == "" || made.GetOp().GetKind() != "artifact.create" || made.GetOp().GetLocal() || made.GetArtifact().GetProject() != project {
		t.Fatalf("create: %v", made)
	}
	pic, err := structpb.NewStruct(mustMap(t, picture))
	if err != nil {
		t.Fatal(err)
	}
	v1, err := c.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: id, Note: "first", Body: &artifactv1.AddVersionRequest_Picture{Picture: pic}})
	if err != nil {
		t.Fatal(err)
	}
	v2, err := c.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: id, Parents: []string{v1.GetOp().GetId()}, Body: &artifactv1.AddVersionRequest_Picture{Picture: pic}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.GetArtifact(ctx, &artifactv1.GetArtifactRequest{Id: id})
	if err != nil || got.GetArtifact().GetVersions() != 2 || len(got.GetArtifact().GetHeads()) != 1 || got.GetArtifact().GetHeads()[0] != v2.GetOp().GetId() {
		t.Fatalf("get: %v, %v", got, err)
	}
	vs, err := c.ListVersions(ctx, &artifactv1.ListVersionsRequest{Id: id, PageSize: 1})
	if err != nil || len(vs.GetVersions()) != 1 || vs.GetTotal() != 2 || vs.GetNextPageToken() == "" || vs.GetVersions()[0].GetBody().GetFields()["kind"].GetStringValue() != "diagram" {
		t.Fatalf("versions page 1: %v, %v", vs, err)
	}
	vs2, err := c.ListVersions(ctx, &artifactv1.ListVersionsRequest{Id: id, PageSize: 1, PageToken: vs.GetNextPageToken()})
	if err != nil || len(vs2.GetVersions()) != 1 || vs2.GetNextPageToken() != "" || vs2.GetVersions()[0].GetId() == vs.GetVersions()[0].GetId() {
		t.Fatalf("versions page 2: %v, %v", vs2, err)
	}

	com, err := c.AddComment(ctx, &artifactv1.AddCommentRequest{Id: id, VersionId: v2.GetOp().GetId(), Text: "move it", Element: &artifactv1.Element{Kind: "edge", Id: "a->b"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.AddComment(ctx, &artifactv1.AddCommentRequest{Id: id, VersionId: v2.GetOp().GetId(), Text: "x", Element: &artifactv1.Element{Kind: "node", Id: "zz"}}); !strings.HasPrefix(code(err), "InvalidArgument: bad_element") {
		t.Errorf("unknown element: %s", code(err))
	}
	if _, err := c.ResolveComment(ctx, &artifactv1.ResolveCommentRequest{Id: id, CommentId: com.GetOp().GetId(), Resolved: true}); err != nil {
		t.Fatal(err)
	}
	cs, err := c.ListComments(ctx, &artifactv1.ListCommentsRequest{Id: id})
	if err != nil || len(cs.GetComments()) != 1 || !cs.GetComments()[0].GetResolved() || cs.GetComments()[0].GetElement().GetId() != "a->b" {
		t.Fatalf("comments: %v, %v", cs, err)
	}

	// Term's kinds: stored, read back as ops, never folded.
	if _, err := c.ApproveVersion(ctx, &artifactv1.ApproveVersionRequest{Id: id, VersionId: v2.GetOp().GetId(), Verdict: "run", ShadowDigest: strings.Repeat("a", 64)}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CosignVersion(ctx, &artifactv1.CosignVersionRequest{Id: id, VersionId: v2.GetOp().GetId()}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetArtifactRole(ctx, &artifactv1.SetArtifactRoleRequest{Id: id, Member: "peer-b", Role: "viewer"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SetMigrateFloor(ctx, &artifactv1.SetMigrateFloorRequest{Id: id, Contract: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RetitleArtifact(ctx, &artifactv1.RetitleArtifactRequest{Id: id, Title: "design 2"}); err != nil {
		t.Fatal(err)
	}
	ops, err := c.ListArtifactOps(ctx, &artifactv1.ListArtifactOpsRequest{Id: id})
	if err != nil || ops.GetTotal() != 10 {
		t.Fatalf("ops: %v, %v", ops, err)
	}
	// A private artifact's ops go to the node-local chain.
	priv, err := c.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: project, Title: "mine", Kind: "picture", Private: true})
	if err != nil || !priv.GetOp().GetLocal() || !priv.GetArtifact().GetPrivate() {
		t.Fatalf("private: %v, %v", priv, err)
	}
	if _, err := c.SetArtifactPrivate(ctx, &artifactv1.SetArtifactPrivateRequest{Id: id, Private: true}); err != nil {
		t.Fatal(err)
	}

	list, err := c.ListArtifacts(ctx, &artifactv1.ListArtifactsRequest{Project: project, PageSize: 1})
	if err != nil || list.GetTotal() != 2 || len(list.GetArtifacts()) != 1 || list.GetNextPageToken() == "" {
		t.Fatalf("list: %v, %v", list, err)
	}
	if _, err := c.RemoveArtifact(ctx, &artifactv1.RemoveArtifactRequest{Id: id}); err != nil {
		t.Fatal(err)
	}
	if list, err = c.ListArtifacts(ctx, &artifactv1.ListArtifactsRequest{Project: project}); err != nil || list.GetTotal() != 1 {
		t.Fatalf("list after remove: %v, %v", list, err)
	}
	if list, err = c.ListArtifacts(ctx, &artifactv1.ListArtifactsRequest{Project: project, IncludeRemoved: true}); err != nil || list.GetTotal() != 2 {
		t.Fatalf("list with removed: %v, %v", list, err)
	}

	// Refusals keep their stable code; a missing artifact is not found.
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"bad kind":     {errOf(c.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: project, Title: "t", Kind: "video"})), "InvalidArgument: bad_body"},
		"svg":          {errOf(c.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: priv.GetArtifact().GetId(), Body: &artifactv1.AddVersionRequest_Blob{Blob: &artifactv1.BlobRef{Sha256: strings.Repeat("a", 64), Bytes: 5, MediaType: "image/svg+xml"}}})), "InvalidArgument: bad_media_type"},
		"too large":    {errOf(c.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: priv.GetArtifact().GetId(), Body: &artifactv1.AddVersionRequest_Blob{Blob: &artifactv1.BlobRef{Sha256: strings.Repeat("a", 64), Bytes: 33 << 20, MediaType: "application/json"}}})), "ResourceExhausted: too_large"},
		"no version":   {errOf(c.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: priv.GetArtifact().GetId()})), "InvalidArgument: bad_body"},
		"not found":    {errOf(c.GetArtifact(ctx, &artifactv1.GetArtifactRequest{Id: "nope"})), "NotFound"},
		"removed":      {errOf(c.RetitleArtifact(ctx, &artifactv1.RetitleArtifactRequest{Id: id, Title: "x"})), "NotFound"},
		"list of none": {errOf(c.ListVersions(ctx, &artifactv1.ListVersionsRequest{Id: "nope"})), "NotFound"},
	} {
		if !strings.HasPrefix(code(tc.err), tc.want) {
			t.Errorf("%s: %s, want %s", name, code(tc.err), tc.want)
		}
	}
	if _, err := c.ListVersions(ctx, &artifactv1.ListVersionsRequest{Id: priv.GetArtifact().GetId(), PageToken: "junk"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a token this server did not give: %v", err)
	}
}

func errOf[T any](_ T, err error) error { return err }

func mustMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// The same service over REST, with the routes of the proto, and as MCP tools.
func TestArtifactServiceRESTAndMCP(t *testing.T) {
	t.Parallel()
	addr, _ := gatewaytest.TaskGateway(t)
	base := "http://" + addr
	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: %s", method, path, raw)
		}
		return res.StatusCode, out
	}
	// The write token a loopback gateway with identity off wants is the gateway's rule for
	// every write, tasks included; the test gateway has none.
	_, added := call(http.MethodPost, "/v1/tasks", `{"title":"p"}`)
	project := added["task"].(map[string]any)["id"].(string)

	code, made := call(http.MethodPost, "/v1/artifacts", `{"project":"`+project+`","title":"design","kind":"picture"}`)
	if code != http.StatusOK {
		t.Fatalf("create: %d %v", code, made)
	}
	id := made["artifact"].(map[string]any)["id"].(string)
	code, ver := call(http.MethodPost, "/v1/artifacts/"+id+"/versions", `{"picture":`+picture+`}`)
	if code != http.StatusOK {
		t.Fatalf("version: %d %v", code, ver)
	}
	vid := ver["op"].(map[string]any)["id"].(string)
	if code, out := call(http.MethodPost, "/v1/artifacts/"+id+"/comments", `{"version_id":"`+vid+`","text":"hi","element":{"kind":"node","id":"a"}}`); code != http.StatusOK {
		t.Fatalf("comment: %d %v", code, out)
	}
	if code, out := call(http.MethodPost, "/v1/artifacts/"+id+"/versions", `{"note":"empty"}`); code != http.StatusBadRequest || !strings.Contains(mustString(t, out), "bad_body") {
		t.Fatalf("no body: %d %v", code, out)
	}
	for _, path := range []string{"/v1/artifacts?project=" + project, "/v1/artifacts/" + id, "/v1/artifacts/" + id + "/versions", "/v1/artifacts/" + id + "/comments", "/v1/artifacts/" + id + "/ops"} {
		if code, out := call(http.MethodGet, path, ""); code != http.StatusOK || !strings.Contains(mustString(t, out), id) {
			t.Fatalf("GET %s: %d %v", path, code, out)
		}
	}
	if code, out := call(http.MethodPatch, "/v1/artifacts/"+id, `{"title":"design 2"}`); code != http.StatusOK {
		t.Fatalf("retitle: %d %v", code, out)
	}
	if code, out := call(http.MethodDelete, "/v1/artifacts/"+id, ""); code != http.StatusOK {
		t.Fatalf("remove: %d %v", code, out)
	}

	// MCP: every rpc is a tool; the writes carry their need and the reads theirs.
	s := testmcp.Session(t, base+"/mcp?tools=full", nil)
	list, err := s.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]*mcp.Tool{}
	for _, tool := range list.Tools {
		have[tool.Name] = tool
	}
	for _, name := range []string{"artifact_create_artifact", "artifact_list_artifacts", "artifact_get_artifact", "artifact_retitle_artifact", "artifact_set_artifact_private",
		"artifact_remove_artifact", "artifact_add_version", "artifact_list_versions", "artifact_add_comment", "artifact_resolve_comment", "artifact_list_comments",
		"artifact_approve_version", "artifact_cosign_version", "artifact_set_artifact_role", "artifact_set_migrate_floor", "artifact_list_artifact_ops", "artifact_watch_artifacts"} {
		if have[name] == nil {
			t.Errorf("tool %s is not listed", name)
		}
	}
	res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: "artifact_list_artifacts", Arguments: map[string]any{"project": project, "include_removed": true}})
	if err != nil || res.IsError {
		t.Fatalf("artifact_list_artifacts: %+v, %v", res, err)
	}
	var text bytes.Buffer
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	if !strings.Contains(text.String(), id) {
		t.Errorf("the tool answer lacks the artifact: %s", text.String())
	}
	for _, c := range res.Content {
		if _, ok := c.(*mcp.ImageContent); ok {
			t.Error("a list answers image content")
		}
	}
}

func mustString(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A public gateway refuses every artifact rpc, reads included: the test walks the service
// descriptor's own method list, so an rpc added later is covered.
func TestArtifactServicePublicRefusesEverything(t *testing.T) {
	t.Parallel()
	st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(t.TempDir(), "tasks.duckdb")}, task.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	srv := task.NewServer(st, nil)
	srv.SetPublic(true)
	desc := artifactv1.ArtifactService_ServiceDesc
	if want := artifactv1.File_ahto_artifact_v1_artifact_proto.Services().ByName("ArtifactService").Methods().Len(); len(desc.Methods)+len(desc.Streams) != want {
		t.Fatalf("%d unary methods and %d streams of %d: a kind of rpc is not walked", len(desc.Methods), len(desc.Streams), want)
	}
	for _, m := range desc.Streams {
		err := m.Handler(srv.Artifacts(), &fakeStream{ctx: t.Context()})
		if status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "this gateway is public") {
			t.Errorf("%s: %v, want PermissionDenied (public)", m.StreamName, err)
		}
	}
	for _, m := range desc.Methods {
		_, err := m.Handler(srv.Artifacts(), t.Context(), func(any) error { return nil }, nil)
		if status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "this gateway is public") {
			t.Errorf("%s: %v, want PermissionDenied (public)", m.MethodName, err)
		}
	}
}

// fakeStream is the server side of a stream for a handler called directly: it reads an empty
// request and collects what is sent.
type fakeStream struct {
	grpc.ServerStream
	ctx  context.Context
	sent chan *artifactv1.WatchArtifactsResponse
}

func (f *fakeStream) Context() context.Context                        { return f.ctx }
func (f *fakeStream) RecvMsg(any) error                               { return nil }
func (f *fakeStream) Send(m *artifactv1.WatchArtifactsResponse) error { return f.SendMsg(m) }
func (f *fakeStream) SendMsg(m any) error {
	if f.sent != nil {
		f.sent <- m.(*artifactv1.WatchArtifactsResponse)
	}
	return nil
}

// WatchArtifacts over gRPC and REST: a live op arrives through the gateway, and a caller
// without the unscoped write view is not sent a private artifact's ops.
func TestWatchArtifactsGateway(t *testing.T) {
	t.Parallel()
	addr, _ := gatewaytest.TaskGateway(t)
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	tasks, c := taskv1.NewTaskServiceClient(conn), artifactv1.NewArtifactServiceClient(conn)
	proj, err := tasks.AddTask(ctx, &taskv1.AddTaskRequest{Title: "p"})
	if err != nil {
		t.Fatal(err)
	}
	project := proj.GetTask().GetId()
	stream, err := c.WatchArtifacts(ctx, &artifactv1.WatchArtifactsRequest{Project: project})
	if err != nil {
		t.Fatal(err)
	}
	// REST: the same stream on GET /v1/artifacts/watch (the route is not taken by {id}).
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/v1/artifacts/watch?project="+project, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("REST watch: %v %v", res, err)
	}
	t.Cleanup(func() { _ = res.Body.Close() })
	made, err := c.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: project, Title: "design", Kind: "picture"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := stream.Recv()
	if err != nil || got.GetOp().GetKind() != "artifact.create" || got.GetOp().GetArtifactId() != made.GetArtifact().GetId() || got.GetOp().GetHlc() != made.GetOp().GetHlc() {
		t.Fatalf("gRPC frame: %v, %v", got, err)
	}
	// The SSE stream opens with a comment line, then one data frame per op.
	sc := bufio.NewScanner(res.Body)
	var frame string
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "data:") {
			frame = sc.Text()
			break
		}
	}
	if !strings.Contains(frame, made.GetArtifact().GetId()) || !strings.Contains(frame, "artifact.create") {
		t.Fatalf("REST frame: %q, %v", frame, sc.Err())
	}
	// An unknown artifact is refused with its code.
	bad, err := c.WatchArtifacts(ctx, &artifactv1.WatchArtifactsRequest{Artifact: "nope"})
	if err == nil {
		_, err = bad.Recv()
	}
	if status.Code(err) != codes.NotFound {
		t.Errorf("unknown artifact: %v", err)
	}
}

// A caller outside the role view (no unscoped tasks.write) is sent the shared ops and none of a
// private artifact's.
func TestWatchArtifactsPrivateByCaller(t *testing.T) {
	t.Parallel()
	st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(t.TempDir(), "tasks.duckdb")}, task.Options{Network: "studio"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	var owner atomic.Bool
	srv := task.NewServer(st, nil).WithRoleView(func(context.Context) bool { return owner.Load() })
	ctx := t.Context()
	proj, err := st.AddTask(ctx, &taskv1.AddTaskRequest{Title: "p"})
	if err != nil {
		t.Fatal(err)
	}
	art := srv.Artifacts()
	watch := func() *fakeStream {
		fs := &fakeStream{ctx: ctx, sent: make(chan *artifactv1.WatchArtifactsResponse, 16)}
		go func() { _ = art.WatchArtifacts(&artifactv1.WatchArtifactsRequest{}, fs) }()
		time.Sleep(100 * time.Millisecond)
		return fs
	}
	reader := watch()
	owner.Store(true)
	mine := watch()
	for _, priv := range []bool{false, true} {
		if _, err := art.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: proj.GetTask().GetId(), Title: "t", Kind: "picture", Private: priv}); err != nil {
			t.Fatal(err)
		}
	}
	for i, fs := range []*fakeStream{reader, mine} {
		want := 1 + i
		for range want {
			select {
			case <-fs.sent:
			case <-time.After(5 * time.Second):
				t.Fatalf("watcher %d: missing an op", i)
			}
		}
		select {
		case o := <-fs.sent:
			t.Fatalf("watcher %d: extra op %v", i, o)
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// Every read applies the rule of WatchArtifacts: a caller outside the role view does not see a
// private artifact (not found, as an unknown id), its blob only when a shared artifact names
// it too, and the ops from before an artifact was made private; the full role sees all.
func TestArtifactReadsPrivateByCaller(t *testing.T) {
	t.Parallel()
	st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(t.TempDir(), "tasks.duckdb")}, task.Options{Network: "studio"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	var owner atomic.Bool
	srv := task.NewServer(st, nil).WithRoleView(func(context.Context) bool { return owner.Load() })
	ctx := t.Context()
	proj, err := st.AddTask(ctx, &taskv1.AddTaskRequest{Title: "p"})
	if err != nil {
		t.Fatal(err)
	}
	project := proj.GetTask().GetId()
	art := srv.Artifacts()
	owner.Store(true)
	blob := func(id string, data []byte) string {
		t.Helper()
		h := sha256.Sum256(data)
		sum := hex.EncodeToString(h[:])
		if _, err := art.PutBlob(ctx, &artifactv1.PutBlobRequest{Project: project, Sha256: sum, MediaType: "application/json", Bytes: int64(len(data)), Data: data}); err != nil {
			t.Fatal(err)
		}
		ref := &artifactv1.BlobRef{Sha256: sum, Bytes: int64(len(data)), MediaType: "application/json"}
		if _, err := art.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: id, Body: &artifactv1.AddVersionRequest_Blob{Blob: ref}}); err != nil {
			t.Fatal(err)
		}
		return sum
	}
	var versions map[string]string
	create := func(private bool) string {
		t.Helper()
		r, err := art.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: project, Title: "t", Kind: "picture", Private: private})
		if err != nil {
			t.Fatal(err)
		}
		id := r.GetArtifact().GetId()
		pic, err := structpb.NewStruct(mustMap(t, picture))
		if err != nil {
			t.Fatal(err)
		}
		v, err := art.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: id, Body: &artifactv1.AddVersionRequest_Picture{Picture: pic}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := art.AddComment(ctx, &artifactv1.AddCommentRequest{Id: id, VersionId: v.GetOp().GetId(), Text: "note"}); err != nil {
			t.Fatal(err)
		}
		versions[id] = v.GetOp().GetId()
		return id
	}
	versions = map[string]string{}
	shared, private, later := create(false), create(true), create(false)
	onlyPrivate := blob(private, []byte(`{"only":"private"}`))
	both := []byte(`{"in":"both"}`)
	inBoth := blob(private, both)
	blob(shared, both)
	if _, err := art.SetArtifactPrivate(ctx, &artifactv1.SetArtifactPrivateRequest{Id: later, Private: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := art.AddComment(ctx, &artifactv1.AddCommentRequest{Id: later, VersionId: versions[later], Text: "after the switch"}); err != nil {
		t.Fatal(err)
	}

	reads := map[string]func(id string) error{
		"GetArtifact": func(id string) error {
			_, err := art.GetArtifact(ctx, &artifactv1.GetArtifactRequest{Id: id})
			return err
		},
		"ListVersions": func(id string) error {
			_, err := art.ListVersions(ctx, &artifactv1.ListVersionsRequest{Id: id})
			return err
		},
		"ListComments": func(id string) error {
			_, err := art.ListComments(ctx, &artifactv1.ListCommentsRequest{Id: id})
			return err
		},
		"ListArtifactOps": func(id string) error {
			_, err := art.ListArtifactOps(ctx, &artifactv1.ListArtifactOpsRequest{Id: id})
			return err
		},
	}
	getBlob := func(sum string) error {
		_, err := art.GetBlob(ctx, &artifactv1.GetBlobRequest{Sha256: sum})
		return err
	}
	// The full role reads everything.
	for name, read := range reads {
		if err := read(private); err != nil {
			t.Errorf("full role, %s: %v", name, err)
		}
	}
	if err := getBlob(onlyPrivate); err != nil {
		t.Errorf("full role, GetBlob: %v", err)
	}
	// A reader outside the role view does not.
	owner.Store(false)
	for name, read := range reads {
		if err := read(private); status.Code(err) != codes.NotFound {
			t.Errorf("reader, %s on a private artifact: %v", name, err)
		}
		if err := read(shared); err != nil {
			t.Errorf("reader, %s on a shared artifact: %v", name, err)
		}
	}
	if err := getBlob(onlyPrivate); status.Code(err) != codes.NotFound {
		t.Errorf("reader, a blob only a private artifact names: %v", err)
	}
	if err := getBlob(inBoth); err != nil {
		t.Errorf("reader, a blob a shared artifact also names: %v", err)
	}
	// An upload no version names yet: not for the reader, yes for the full view; named by a shared version: both.
	upload := []byte(`{"only":"uploaded"}`)
	uh := sha256.Sum256(upload)
	uploaded := hex.EncodeToString(uh[:])
	owner.Store(true)
	if _, err := art.PutBlob(ctx, &artifactv1.PutBlobRequest{Project: project, Sha256: uploaded, MediaType: "application/json", Bytes: int64(len(upload)), Data: upload}); err != nil {
		t.Fatal(err)
	}
	if err := getBlob(uploaded); err != nil {
		t.Errorf("full role, an upload no version names: %v", err)
	}
	owner.Store(false)
	if err := getBlob(uploaded); status.Code(err) != codes.NotFound {
		t.Errorf("reader, an upload no version names: %v", err)
	}
	owner.Store(true)
	ref := &artifactv1.BlobRef{Sha256: uploaded, Bytes: int64(len(upload)), MediaType: "application/json"}
	if _, err := art.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: shared, Body: &artifactv1.AddVersionRequest_Blob{Blob: ref}}); err != nil {
		t.Fatal(err)
	}
	if err := getBlob(uploaded); err != nil {
		t.Errorf("full role, a blob a shared version names: %v", err)
	}
	owner.Store(false)
	if err := getBlob(uploaded); err != nil {
		t.Errorf("reader, a blob a shared version names: %v", err)
	}
	list, err := art.ListArtifacts(ctx, &artifactv1.ListArtifactsRequest{Project: project})
	if err != nil || list.GetTotal() != 1 || list.GetArtifacts()[0].GetId() != shared {
		t.Errorf("reader, ListArtifacts: %v, %v", list, err)
	}
	// The ops from before the switch stay, as in WatchArtifacts: the create, the version, the comment, and the op that made it private.
	ops, err := art.ListArtifactOps(ctx, &artifactv1.ListArtifactOpsRequest{Id: later})
	if err != nil || len(ops.GetOps()) != 4 || ops.GetOps()[0].GetKind() != "artifact.create" || ops.GetOps()[3].GetKind() != "artifact.private" {
		t.Errorf("reader, ops of an artifact made private: %v, %v", ops, err)
	}
	if err := reads["GetArtifact"](later); status.Code(err) != codes.NotFound {
		t.Errorf("reader, GetArtifact of an artifact made private: %v", err)
	}
	// Private, then a version, then shared again: the reader lists and fetches the same
	// versions, the ones that went on the network chain; the full view lists both.
	owner.Store(true)
	reshared := create(true)
	hidden := blob(reshared, []byte(`{"era":"private"}`))
	if _, err := art.SetArtifactPrivate(ctx, &artifactv1.SetArtifactPrivateRequest{Id: reshared, Private: false}); err != nil {
		t.Fatal(err)
	}
	seen := blob(reshared, []byte(`{"era":"shared"}`))
	full, err := art.ListVersions(ctx, &artifactv1.ListVersionsRequest{Id: reshared})
	if err != nil || len(full.GetVersions()) != 3 {
		t.Fatalf("full role, versions of a re-shared artifact: %v, %v", full, err)
	}
	owner.Store(false)
	part, err := art.ListVersions(ctx, &artifactv1.ListVersionsRequest{Id: reshared})
	if err != nil || len(part.GetVersions()) != 1 {
		t.Fatalf("reader, versions of a re-shared artifact: %v, %v", part, err)
	}
	if err := getBlob(seen); err != nil {
		t.Errorf("reader, the blob of a listed version: %v", err)
	}
	if err := getBlob(hidden); status.Code(err) != codes.NotFound {
		t.Errorf("reader, the blob of a version not on the chain: %v", err)
	}
	got, err := art.GetArtifact(ctx, &artifactv1.GetArtifactRequest{Id: reshared})
	if err != nil || got.GetArtifact().GetVersions() != 1 || got.GetArtifact().GetComments() != 0 || len(got.GetArtifact().GetHeads()) != 1 || got.GetArtifact().GetHeads()[0] != part.GetVersions()[0].GetId() {
		t.Errorf("reader, GetArtifact of a re-shared artifact: %v, %v", got, err)
	}
	if cs, err := art.ListComments(ctx, &artifactv1.ListCommentsRequest{Id: reshared}); err != nil || cs.GetTotal() != 0 {
		t.Errorf("reader, comments of a re-shared artifact: %v, %v", cs, err)
	}
	// A title set while the artifact was private never left the node: the reader gets the one a peer holds.
	owner.Store(true)
	titled := create(false)
	for _, step := range []func() error{
		func() error {
			_, err := art.SetArtifactPrivate(ctx, &artifactv1.SetArtifactPrivateRequest{Id: titled, Private: true})
			return err
		},
		func() error {
			_, err := art.RetitleArtifact(ctx, &artifactv1.RetitleArtifactRequest{Id: titled, Title: "private title"})
			return err
		},
		func() error {
			_, err := art.SetArtifactPrivate(ctx, &artifactv1.SetArtifactPrivateRequest{Id: titled, Private: false})
			return err
		},
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if g, err := art.GetArtifact(ctx, &artifactv1.GetArtifactRequest{Id: titled}); err != nil || g.GetArtifact().GetTitle() != "private title" {
		t.Errorf("full role, title: %v, %v", g, err)
	}
	owner.Store(false)
	if g, err := art.GetArtifact(ctx, &artifactv1.GetArtifactRequest{Id: titled}); err != nil || g.GetArtifact().GetTitle() != "t" {
		t.Errorf("reader, GetArtifact title after a private retitle: %v, %v", g, err)
	}
	if l, err := art.ListArtifacts(ctx, &artifactv1.ListArtifactsRequest{Project: project}); err != nil {
		t.Error(err)
	} else {
		for _, a := range l.GetArtifacts() {
			if a.GetId() == titled && a.GetTitle() != "t" {
				t.Errorf("reader, ListArtifacts title after a private retitle: %q", a.GetTitle())
			}
		}
	}
	owner.Store(true)
	if list, err = art.ListArtifacts(ctx, &artifactv1.ListArtifactsRequest{Project: project}); err != nil || list.GetTotal() != 5 {
		t.Errorf("full role, ListArtifacts: %v, %v", list, err)
	}
}

// Blobs through the gateway: REST carries the bytes as base64 and answers a read with the
// attachment headers, whatever the type (code and site types included); a refusal keeps its
// stable code; MCP sends a bounded raster as image content and never bytes in text.
func TestArtifactBlobsGatewayRESTAndMCP(t *testing.T) {
	t.Parallel()
	addr, _ := gatewaytest.TaskGateway(t)
	base := "http://" + addr
	type reply struct { // the parts of a response the test reads, once its body is closed
		StatusCode int
		Header     http.Header
	}
	do := func(method, path, body string) (reply, map[string]any) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s %s: %s", method, path, raw)
		}
		return reply{res.StatusCode, res.Header}, out
	}
	_, added := do(http.MethodPost, "/v1/tasks", `{"title":"p"}`)
	project := added["task"].(map[string]any)["id"].(string)
	blob := func(media string, n int) (sum string, data []byte) {
		data = bytes.Repeat([]byte(media+"|"), n)[:n] // each type has its own bytes: one hash names one blob
		h := sha256.Sum256(data)
		return hex.EncodeToString(h[:]), data
	}
	put := func(sum, media string, data []byte) (reply, map[string]any) {
		return do(http.MethodPost, "/v1/artifacts/blobs", `{"project":"`+project+`","sha256":"`+sum+`","media_type":"`+media+`","bytes":`+strconv.Itoa(len(data))+`,"data":"`+base64.StdEncoding.EncodeToString(data)+`"}`)
	}

	// Every allowed type is stored and served as an attachment with nosniff and a sandbox policy.
	for _, media := range []string{"image/png", "text/html", "text/javascript", "text/css", "application/wasm", "application/json", "video/mp4"} {
		sum, data := blob(media, 500)
		if res, out := put(sum, media, data); res.StatusCode != http.StatusOK || out["complete"] != true {
			t.Fatalf("put %s: %d %v", media, res.StatusCode, out)
		}
		res, out := do(http.MethodGet, "/v1/artifacts/blobs/"+sum+"?offset=100&length=50", "")
		got, _ := base64.StdEncoding.DecodeString(out["data"].(string))
		if res.StatusCode != http.StatusOK || !bytes.Equal(got, data[100:150]) || out["media_type"] != media || out["disposition"] != "attachment" || out["bytes"] != "500" {
			t.Fatalf("get %s: %d %v", media, res.StatusCode, out)
		}
		if h := res.Header; h.Get("Content-Disposition") != "attachment" || h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Content-Security-Policy") != "sandbox" || h.Get("Content-Type") != "application/json" {
			t.Errorf("get %s headers: %v", media, h)
		}
	}
	// Refusals keep their codes.
	sum, data := blob("image/png", 300)
	if res, out := put(sum, "image/svg+xml", data); res.StatusCode != http.StatusBadRequest || !strings.Contains(mustString(t, out), "bad_media_type") {
		t.Errorf("svg: %d %v", res.StatusCode, out)
	}
	if res, out := put(strings.Repeat("0", 64), "image/png", data); res.StatusCode != http.StatusBadRequest || !strings.Contains(mustString(t, out), "bad_hash") {
		t.Errorf("bad hash: %d %v", res.StatusCode, out)
	}
	if res, out := do(http.MethodGet, "/v1/artifacts/blobs/"+strings.Repeat("1", 64), ""); res.StatusCode != http.StatusNotFound || !strings.Contains(mustString(t, out), "blob_not_found") {
		t.Errorf("unknown: %d %v", res.StatusCode, out)
	}

	// An image artifact with a small and a large raster version.
	_, made := do(http.MethodPost, "/v1/artifacts", `{"project":"`+project+`","title":"shot","kind":"image"}`)
	id := made["artifact"].(map[string]any)["id"].(string)
	version := func(sum string, n int) {
		t.Helper()
		body := `{"blob":{"sha256":"` + sum + `","bytes":` + strconv.Itoa(n) + `,"media_type":"image/png"}}`
		if res, out := do(http.MethodPost, "/v1/artifacts/"+id+"/versions", body); res.StatusCode != http.StatusOK {
			t.Fatalf("version: %d %v", res.StatusCode, out)
		}
	}
	small, smallData := blob("image/png", 2000)
	put(small, "image/png", smallData)
	version(small, 2000)

	s := testmcp.Session(t, base+"/mcp?tools=full", nil)
	call := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %+v, %v", name, res, err)
		}
		return res
	}
	images := func(res *mcp.CallToolResult) (n int, img *mcp.ImageContent, text string) {
		for _, c := range res.Content {
			switch c := c.(type) {
			case *mcp.ImageContent:
				n, img = n+1, c
			case *mcp.TextContent:
				text += c.Text
			}
		}
		return
	}
	n, img, text := images(call("artifact_get_artifact", map[string]any{"id": id}))
	if n != 1 || img.MIMEType != "image/png" || !bytes.Equal(img.Data, smallData) || strings.Contains(text, base64.StdEncoding.EncodeToString(smallData[:64])) {
		t.Fatalf("get of a small image: %d parts, %v, text %.80s", n, img, text)
	}
	n, img, text = images(call("artifact_get_blob", map[string]any{"sha256": small, "length": 5000}))
	var meta map[string]any
	if err := json.Unmarshal([]byte(text), &meta); err != nil {
		t.Fatal(err)
	}
	if _, has := meta["data"]; has || n != 1 || !bytes.Equal(img.Data, smallData) || meta["media_type"] != "image/png" {
		t.Fatalf("blob read of a small image: %d parts, text %s", n, text)
	}
	// Bytes are never in text: not for a code blob, nor for a range of a raster.
	js, jsData := blob("text/javascript", 400)
	put(js, "text/javascript", jsData)
	n, _, text = images(call("artifact_get_blob", map[string]any{"sha256": js}))
	if n != 0 || strings.Contains(text, base64.StdEncoding.EncodeToString(jsData[:48])) || !strings.Contains(text, "data_omitted") {
		t.Fatalf("code blob over MCP: %d parts, %s", n, text)
	}
	n, _, text = images(call("artifact_get_blob", map[string]any{"sha256": small, "offset": 10, "length": 100}))
	if n != 0 || strings.Contains(text, base64.StdEncoding.EncodeToString(smallData[10:58])) {
		t.Fatalf("a raster range over MCP: %d parts, %s", n, text)
	}
	// A raster over the 1 MiB bound is text only.
	bigData := bytes.Repeat([]byte{7}, MCPImageMaxForTest+1)
	h := sha256.Sum256(bigData)
	big := hex.EncodeToString(h[:])
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	c := artifactv1.NewArtifactServiceClient(conn)
	for off := 0; off < len(bigData); off += task.MaxBlobChunk {
		end := min(off+task.MaxBlobChunk, len(bigData))
		if _, err := c.PutBlob(t.Context(), &artifactv1.PutBlobRequest{Project: project, Sha256: big, MediaType: "image/png", Bytes: int64(len(bigData)), Offset: int64(off), Data: bigData[off:end]}); err != nil {
			t.Fatal(err)
		}
	}
	version(big, len(bigData))
	n, _, text = images(call("artifact_get_artifact", map[string]any{"id": id}))
	if n != 0 || !strings.Contains(text, id) {
		t.Fatalf("get with an oversize head: %d image parts", n)
	}
	// A code artifact never sends image content.
	if n, _, _ = images(call("artifact_get_blob", map[string]any{"sha256": big, "length": 100})); n != 0 {
		t.Errorf("a range of the big raster was sent as an image")
	}
}

// MCPImageMaxForTest is the bound of the MCP image part, 1 MiB.
const MCPImageMaxForTest = 1 << 20
