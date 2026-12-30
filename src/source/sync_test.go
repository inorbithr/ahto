package source

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
	"github.com/inorbithr/ahto/src/syncer"
)

// StatusOf gives the folder refusal its ErrorInfo reason on gRPC; another permission_denied
// (query.ErrDenied) has none (issue 1387).
func TestStatusOfFolderReason(t *testing.T) {
	reason := func(err error) string {
		for _, d := range status.Convert(StatusOf(err)).Details() {
			if info, ok := d.(*errdetails.ErrorInfo); ok {
				return info.GetReason()
			}
		}
		return ""
	}
	if got := reason(syncer.ErrLocalRefused); got != protocol.ReasonFolderOnRemote {
		t.Errorf("folder refusal reason %q, want %s", got, protocol.ReasonFolderOnRemote)
	}
	if st := status.Convert(StatusOf(syncer.ErrLocalRefused)); st.Code() != codes.PermissionDenied || st.Message() != syncer.ErrLocalRefused.Error() {
		t.Errorf("code or message changed: %v", st)
	}
	if got := reason(query.ErrDenied); got != "" {
		t.Errorf("an unrelated permission_denied has reason %q", got)
	}
}

// send calls a REST route with a JSON body and decodes a 200 answer into out; it
// returns the status either way.
func (f *fixtureServer) send(t *testing.T, method, route, body string, out proto.Message) int {
	t.Helper()
	code, b := f.sendAs(t, method, route, "application/json", []byte(body))
	if code == http.StatusOK && out != nil {
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(b, out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, route, err, b)
		}
	}
	return code
}

// sendAs calls a route with a body of any content type and returns the status and the
// answer.
func (f *fixtureServer) sendAs(t *testing.T, method, route, contentType string, body []byte) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, f.url+route, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := fixtureClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b
}

// waitJob polls GetSyncJob until the job is no longer queued or running.
func (f *fixtureServer) waitJob(t *testing.T, id string) *sourcev1.SyncJob {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		var out sourcev1.GetSyncJobResponse
		f.rest(t, "/v1/source/sync-jobs/"+id, nil, &out)
		if s := out.GetJob().GetState(); s != syncer.StateQueued && s != syncer.StateRunning {
			return out.GetJob()
		}
	}
	t.Fatalf("job %s did not finish", id)
	return nil
}

// TestSyncRoutes drives the add, sync, schedule and remove routes over REST.
func TestSyncRoutes(t *testing.T) {
	t.Parallel()
	f := serve(t, fixture(t))
	var list sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &list)
	if len(list.GetRepositories()) != 1 {
		t.Fatalf("repositories = %v", list.GetRepositories())
	}
	first := list.GetRepositories()[0]
	if first.GetLastSyncStatus() != "published" || first.GetLastSyncTime() == nil || first.GetSyncIntervalSeconds() != 300 ||
		!first.GetNextSyncTime().AsTime().Equal(first.GetLastSyncTime().AsTime().Add(5*time.Minute)) {
		t.Fatalf("a crawled repository with no schedule of its own (the 5 minute default) = %v", first)
	}

	var sched sourcev1.SetSyncScheduleResponse
	if code := f.send(t, http.MethodPut, "/v1/source/repositories/"+first.GetId()+"/schedule", `{"interval_seconds": 3600}`, &sched); code != http.StatusOK {
		t.Fatalf("set schedule: %d", code)
	}
	r := sched.GetRepository()
	if r.GetSyncIntervalSeconds() != 3600 || !r.GetNextSyncTime().AsTime().Equal(r.GetLastSyncTime().AsTime().Add(time.Hour)) {
		t.Fatalf("after setting the schedule = %v", r)
	}
	if code := f.send(t, http.MethodPut, "/v1/source/repositories/"+first.GetId()+"/schedule", `{"interval_seconds": 5}`, nil); code != http.StatusBadRequest {
		t.Fatalf("a 5 second schedule: %d, want 400", code)
	}
	if code := f.send(t, http.MethodPost, "/v1/source/repositories/nothing/sync", `{}`, nil); code != http.StatusNotFound {
		t.Fatalf("sync of an unknown repository: %d, want 404", code)
	}
	if code := f.send(t, http.MethodGet, "/v1/source/sync-jobs/nothing", "", nil); code != http.StatusNotFound {
		t.Fatalf("an unknown job: %d, want 404", code)
	}

	src := gittest.Init(t)
	gittest.Commit(t, src, "a.txt", "a\n", "only")
	body := `{"url": "` + src + `", "sync_interval_seconds": 0}`
	code, raw := f.sendAs(t, http.MethodPost, "/v1/source/repositories", "application/json", []byte(body))
	if code != http.StatusForbidden {
		t.Fatalf("a folder while local folders are off: %d, want 403", code)
	}
	if _, info := problem(t, raw); info.Reason != protocol.ReasonFolderOnRemote {
		t.Errorf("the folder refusal carries reason %q, want %s: %s", info.Reason, protocol.ReasonFolderOnRemote, raw)
	}
	f.srv.AllowLocalFolders(true)
	var added sourcev1.AddRepositoryResponse
	if code := f.send(t, http.MethodPost, "/v1/source/repositories", body, &added); code != http.StatusOK {
		t.Fatalf("add: %d", code)
	}
	j := f.waitJob(t, added.GetJob().GetId())
	if j.GetState() != syncer.StateDone || j.GetResult().GetStatus() != "published" || j.GetRepo() == "" || j.GetFinishTime() == nil {
		t.Fatalf("add finished as %v", j)
	}
	newID := j.GetRepo()
	f.rest(t, "/v1/source/repositories", nil, &list)
	for _, r := range list.GetRepositories() {
		if r.GetId() == newID && (r.GetSyncIntervalSeconds() != 0 || r.GetNextSyncTime() != nil) {
			t.Fatalf("added with sync_interval_seconds 0 (off) = %v", r)
		}
	}

	// WatchSyncJobs sends the jobs there are, then each change; its route is not GetSyncJob's.
	next := f.watchRoute(t, "/v1/source/sync-jobs/watch", url.Values{"repo": {newID}})
	var watched sourcev1.WatchSyncJobsResponse
	if name, data := next(&watched); name != "message" || !watched.GetReset_() || len(watched.GetJobs()) != 1 ||
		watched.GetJobs()[0].GetId() != added.GetJob().GetId() || watched.GetJobs()[0].GetState() != syncer.StateDone {
		t.Fatalf("first watch message: %s %s", name, data)
	}

	var synced sourcev1.SyncRepositoryResponse
	if code := f.send(t, http.MethodPost, "/v1/source/repositories/"+newID+"/sync", `{}`, &synced); code != http.StatusOK {
		t.Fatalf("sync: %d", code)
	}
	if j := f.waitJob(t, synced.GetJob().GetId()); j.GetKind() != syncer.KindSync || j.GetResult().GetStatus() != "unchanged" {
		t.Fatalf("sync with nothing new = %v", j)
	}
	for i := 0; ; i++ {
		name, data := next(&watched)
		if name != "message" || watched.GetReset_() || len(watched.GetRemoved()) != 0 || i == 50 {
			t.Fatalf("watch message %d: %s %s", i, name, data)
		}
		if len(watched.GetJobs()) == 1 && watched.GetJobs()[0].GetId() == synced.GetJob().GetId() && watched.GetJobs()[0].GetState() == syncer.StateDone {
			break
		}
	}
	var jobs sourcev1.ListSyncJobsResponse
	f.rest(t, "/v1/source/sync-jobs", url.Values{"repo": {newID}}, &jobs)
	if len(jobs.GetJobs()) != 2 || jobs.GetJobs()[0].GetKind() != syncer.KindSync {
		t.Fatalf("jobs of the new repository, newest first = %v", jobs.GetJobs())
	}
	// per_repo keeps the last finished job: the list and a new watch's first message have the
	// sync alone, and the first watch, which keeps them all, still has both.
	f.rest(t, "/v1/source/sync-jobs", url.Values{"repo": {newID}, "per_repo": {"1"}}, &jobs)
	if len(jobs.GetJobs()) != 1 || jobs.GetJobs()[0].GetId() != synced.GetJob().GetId() {
		t.Fatalf("jobs with per_repo 1 = %v", jobs.GetJobs())
	}
	recent := f.watchRoute(t, "/v1/source/sync-jobs/watch", url.Values{"repo": {newID}, "per_repo": {"1"}})
	if name, data := recent(&watched); name != "message" || !watched.GetReset_() || len(watched.GetJobs()) != 1 ||
		watched.GetJobs()[0].GetId() != synced.GetJob().GetId() {
		t.Fatalf("first watch message with per_repo 1: %s %s", name, data)
	}

	// wait_seconds answers the finished job, and the new commit reads at once.
	gittest.Commit(t, src, "b.txt", "b\n", "second")
	if code := f.send(t, http.MethodPost, "/v1/source/repositories/"+newID+"/sync", `{"wait_seconds": 120}`, &synced); code != http.StatusOK ||
		synced.GetJob().GetState() != syncer.StateDone || synced.GetJob().GetResult().GetStatus() != "published" {
		t.Fatalf("sync and wait: %d %v", code, synced.GetJob())
	}
	var file sourcev1.GetFileResponse
	if code := f.send(t, http.MethodGet, "/v1/source/file?repo="+newID+"&path=b.txt", "", &file); code != http.StatusOK {
		t.Fatalf("the synced commit's file: %d", code)
	}

	var removed sourcev1.RemoveRepositoryResponse
	if code := f.send(t, http.MethodDelete, "/v1/source/repositories/"+newID, "", &removed); code != http.StatusOK || removed.GetId() != newID {
		t.Fatalf("remove: %d %v", code, &removed)
	}
	f.rest(t, "/v1/source/repositories", nil, &list)
	if len(list.GetRepositories()) != 1 || list.GetRepositories()[0].GetId() != first.GetId() {
		t.Fatalf("repositories after remove = %v", list.GetRepositories())
	}
}

func TestSyncJobStep(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 24, 14, 0, 0, 0, time.UTC)
	j := syncJob(syncer.Job{ID: "j", IdentityKey: "file:/r", State: syncer.StateRunning, Stage: "crawling",
		Step: &syncer.Step{Name: "read", Done: 450, Total: 1000, Detail: "commits 12", Started: at}})
	st := j.GetStep()
	if st.GetName() != "read" || st.GetDone() != 450 || st.GetTotal() != 1000 || st.GetDetail() != "commits 12" || !st.GetStartTime().AsTime().Equal(at) {
		t.Fatalf("step = %v", st)
	}
	if j.GetIdentityKey() != "file:/r" {
		t.Errorf("identity key = %q, want the repository's", j.GetIdentityKey())
	}
	if syncJob(syncer.Job{ID: "j", State: syncer.StateDone}).GetStep() != nil {
		t.Fatal("a job with no step has one in the API")
	}
}

// A gateway without a lake lists no repository, and the moment a job reads as done its repository is in the list:
// the first one, which makes the lake, and the next one.
func TestDoneJobIsReadable(t *testing.T) {
	t.Parallel()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	srv, _ := startServer(t, s)
	srv.AllowLocalFolders(true)
	list, err := srv.ListRepositories(t.Context(), &sourcev1.ListRepositoriesRequest{})
	if err != nil || len(list.GetRepositories()) != 0 {
		t.Fatalf("the list without a lake: %v, %v; want an empty one", list, err)
	}
	if _, err := srv.Resolve(t.Context(), &sourcev1.ResolveRequest{}); status.Code(err) != codes.Unavailable {
		t.Errorf("Resolve without a lake: %v, want Unavailable", err)
	}
	for n := range 3 {
		src := gittest.Init(t)
		gittest.Commit(t, src, "a.txt", fmt.Sprint(n), "only")
		added, err := srv.AddRepository(t.Context(), &sourcev1.AddRepositoryRequest{Url: src})
		if err != nil {
			t.Fatal(err)
		}
		j := srv.waitJob(t.Context(), syncer.Job{ID: added.GetJob().GetId()}, 30*time.Second)
		if j.State != syncer.StateDone {
			t.Fatalf("the job of repository %d ended %s: %s", n, j.State, j.Error)
		}
		list, err := srv.ListRepositories(t.Context(), &sourcev1.ListRepositoriesRequest{})
		if err != nil {
			t.Fatal(err)
		}
		if i := slices.IndexFunc(list.GetRepositories(), func(r *sourcev1.Repository) bool { return r.GetId() == j.Repo }); i < 0 {
			t.Errorf("the job is done and the list does not have repository %d", n)
		} else if got := list.GetRepositories()[i].GetLastSyncStatus(); got != crawl.StatusPublished {
			t.Errorf("repository %d after its job: status %q", n, got)
		}
	}
}

// A lake that is there and cannot be read is an error, not an empty list.
func TestUnreadableLakeIsNoEmptyList(t *testing.T) {
	t.Parallel()
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	if err := os.MkdirAll(filepath.Join(s.Dir, "data", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	srv, _ := startServer(t, s)
	if list, err := srv.ListRepositories(t.Context(), &sourcev1.ListRepositoriesRequest{}); err == nil {
		t.Errorf("a lake folder with data and no LAKE file: %v, want an error", list)
	}
}
