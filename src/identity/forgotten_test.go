package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"testing"

	artifactv1 "github.com/inorbithr/ahto/sdk/go/ahto/artifact/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake/laketest"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/task"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// A task, an artifact and a picture name their repository by its id. Removing the repository and
// collecting it changes neither answer: what was barred stays barred and what was open stays open.
// Free SQL is refused only while the lake still holds the rows of a barred one.
func TestNeverShareAfterGC(t *testing.T) {
	f, rpc, admin, owner, visitor := neverFixture(t)
	f.svc.Public = true
	st, _ := neverStore(t, f)
	own := task.NewServer(st, nil).Artifacts() // the owner's own calls
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	l := laketest.TempLake(t)
	var cat scopeRepos
	load := func() {
		t.Helper()
		c, err := crawl.LoadCatalog(l)
		must(err)
		cat = scopeRepos{c}
		f.svc.Resolve, f.svc.AnyRepoKey = cat.resolve, cat.c.AnyKey
	}
	src := map[string]string{"barred": gittest.Init(t), "open": gittest.Init(t), "kept": gittest.Init(t)}
	ids := map[string]string{"unknown": "0123456789abcdef"}
	crawlOne := func(name string) {
		t.Helper()
		in, err := crawl.ResolveInputs(l.Settings(), []string{src[name]})
		must(err)
		res, err := crawl.Crawl(ctx, l, in[0], crawl.Options{})
		must(err)
		ids[name] = res.RepoID
	}
	for name, dir := range src {
		gittest.Commit(t, dir, name, name+"\n", name)
		crawlOne(name)
	}
	load()
	_, key, ok := cat.resolve(ids["barred"])
	if !ok {
		t.Fatal("the crawled repository does not resolve")
	}
	must(f.svc.Shares.SetNever([]string{key}))

	reads := map[string]map[string]proto.Message{}
	for name, repo := range ids {
		p, err := st.AddTask(ctx, &taskv1.AddTaskRequest{Title: name, RepositoryId: repo})
		must(err)
		project := p.GetTask().GetId()
		data := []byte("\x89PNG\r\n\x1a\n" + name)
		sum := sha256.Sum256(data)
		r := &artifactv1.BlobRef{Sha256: hex.EncodeToString(sum[:]), Bytes: int64(len(data)), MediaType: "image/png"}
		_, err = st.PutBlob(ctx, project, r.Sha256, r.MediaType, r.Bytes, 0, data)
		must(err)
		a, err := own.CreateArtifact(ctx, &artifactv1.CreateArtifactRequest{Project: project, Title: "a", Kind: "image"})
		must(err)
		_, err = own.AddVersion(ctx, &artifactv1.AddVersionRequest{Id: a.GetArtifact().GetId(), Body: &artifactv1.AddVersionRequest_Blob{Blob: r}})
		must(err)
		reads[name] = map[string]proto.Message{
			"GetTask":     &taskv1.GetTaskRequest{Id: project},
			"GetArtifact": &artifactv1.GetArtifactRequest{Id: a.GetArtifact().GetId()},
			"GetBlob":     &artifactv1.GetBlobRequest{Sha256: r.Sha256},
		}
	}
	tasks := taskv1.File_ahto_task_v1_task_proto.Services().ByName("TaskService").Methods()
	artifacts := artifactv1.File_ahto_artifact_v1_artifact_proto.Services().ByName("ArtifactService").Methods()
	check := func(stage string, sql codes.Code) {
		t.Helper()
		for name, rs := range reads {
			for method, req := range rs {
				backend, ms := "artifact", artifacts
				if method == "GetTask" {
					backend, ms = "task", tasks
				}
				call := readRPC(t, backend, ms.ByName(protoreflect.Name(method)))
				for who, c := range map[string]*protocol.Caller{"admin": admin, "visitor": visitor, "owner": owner} {
					want := codes.OK
					if name == "barred" && who != "owner" {
						want = codes.PermissionDenied
					}
					if _, err := f.svc.Authorize(c, call, req); status.Code(err) != want {
						t.Errorf("%s: %s: %s of the %s repository = %v, want %v", stage, who, method, name, err, want)
					}
				}
			}
		}
		if _, err := f.svc.Authorize(admin, rpc("RunQuery"), &sourcev1.RunQueryRequest{Sql: "SELECT 1"}); status.Code(err) != sql {
			t.Errorf("%s: free SQL = %v, want %v", stage, err, sql)
		}
	}
	check("crawled", codes.PermissionDenied)
	for _, name := range []string{"barred", "open"} {
		_, err := crawl.Remove(ctx, l, ids[name])
		must(err)
	}
	load()
	check("removed", codes.PermissionDenied)
	got, err := query.GC(ctx, l)
	must(err)
	if len(got.Repos) != 2 || !slices.Contains(got.Repos, ids["barred"]) {
		t.Fatalf("gc took out %v", got.Repos)
	}
	load()
	check("collected", codes.OK)

	// The list still decides: taken off it, the collected repository is served again.
	must(f.svc.Shares.SetNever([]string{"file:/nowhere"}))
	if _, err := f.svc.Authorize(admin, readRPC(t, "task", tasks.ByName("GetTask")), reads["barred"]["GetTask"]); err != nil {
		t.Errorf("a collected repository taken off the list: %v", err)
	}
	must(f.svc.Shares.SetNever([]string{key}))

	// Crawled again it is an ordinary repository of the lake, still on the list.
	crawlOne("barred")
	load()
	check("crawled again", codes.PermissionDenied)
}
