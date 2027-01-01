package source

import (
	"context"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	depsv1 "github.com/inorbithr/ahto/sdk/go/ahto/deps/v1"
	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/deps"
	"github.com/inorbithr/ahto/src/depwatch"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
)

// fakeRegistry is a reader with fixed releases, by package.
type fakeRegistry struct {
	eco  string
	rels map[string][]depwatch.Release
}

func (f *fakeRegistry) Ecosystem() string { return f.eco }
func (f *fakeRegistry) Source() string    { return "fake" }
func (f *fakeRegistry) Releases(_ context.Context, q depwatch.Query) ([]depwatch.Release, error) {
	return f.rels[q.Name], nil
}

// TestDepsRoutes syncs a repository's dependencies from fake registries over REST, lists
// the updates ahto would propose with and without the pending ones, and checks the
// refusals.
func TestDepsRoutes(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	ago := func(days int) time.Time { return now.AddDate(0, 0, -days) }
	readers := []depwatch.Reader{
		&fakeRegistry{eco: deps.Go, rels: map[string][]depwatch.Release{"example.com/fetch": {
			{Version: "v1.4.0", Published: ago(90)}, {Version: "v1.5.0", Published: ago(30)}, {Version: "v1.6.0", Published: ago(2)},
		}}},
		&fakeRegistry{eco: deps.Actions, rels: map[string][]depwatch.Release{"actions/checkout": {
			{Version: "v4"}, {Version: "v4.2.0"}, {Version: "v5"}, {Version: "v5.0.0"},
		}}},
		&fakeRegistry{eco: deps.Mise, rels: map[string][]depwatch.Release{"go": {
			{Version: "1.25.0"}, {Version: "1.25.5"},
		}}},
	}

	w0 := fixture(t)
	gittest.Commit(t, w0, "go.mod", "module x\n\ngo 1.25\n\nrequire example.com/fetch v1.4.0\n", "go")
	gittest.Commit(t, w0, ".github/workflows/ci.yml", "on: push\njobs:\n  b:\n    runs-on: ubuntu-latest\n    steps:\n      - uses: actions/checkout@v4\n", "ci")
	gittest.Commit(t, w0, "mise.toml", "[tools]\ngo = \"1.25.0\"\n", "mise")
	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w0, false)
	f := serveWith(t, w0, s, func(src *Server) ([]protocol.Local, []protocol.Surface) {
		d := src.Deps()
		d.Readers, d.Now = readers, func() time.Time { return now }
		local, err := d.Local()
		if err != nil {
			t.Fatal(err)
		}
		return []protocol.Local{local}, nil
	})

	// Before a sync every dependency is unknown.
	var before depsv1.ListOutdatedResponse
	f.rest(t, "/v1/deps/outdated", nil, &before)
	if len(before.GetRepos()) != 1 || len(before.GetRepos()[0].GetUpdates()) != 0 || len(before.GetRepos()[0].GetUnknown()) != 3 {
		t.Fatalf("before a sync = %v", &before)
	}

	f.srv.SetPublic(true)
	code, body := f.sendAs(t, http.MethodPost, "/v1/deps/sync", "application/json", []byte(`{}`))
	f.srv.SetPublic(false)
	if code != http.StatusForbidden {
		t.Fatalf("a sync in public mode: %d %s", code, body)
	}
	if code, body := f.sendAs(t, http.MethodPost, "/v1/deps/sync", "application/json", []byte(`{"repos":["nope"]}`)); code != http.StatusNotFound {
		t.Fatalf("an unknown repository: %d %s", code, body)
	}
	if code, body := f.get(t, "/v1/deps/outdated?commit=HEAD"); code.StatusCode != http.StatusBadRequest {
		t.Fatalf("a commit without a repository: %d %s", code.StatusCode, body)
	}

	code, body = f.sendAs(t, http.MethodPost, "/v1/deps/sync", "application/json", []byte(`{}`))
	if code != http.StatusOK {
		t.Fatalf("sync: %d %s", code, body)
	}
	var sync depsv1.SyncVersionsResponse
	if err := protojson.Unmarshal(body, &sync); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	if len(sync.GetEcosystems()) != 3 || sync.GetVersions() != 9 || sync.GetProposed() == 0 || sync.GetManifestSeq() == 0 {
		t.Fatalf("sync = %v", &sync)
	}

	var ready depsv1.ListOutdatedResponse
	f.rest(t, "/v1/deps/outdated", nil, &ready)
	if len(ready.GetRepos()) != 1 {
		t.Fatalf("outdated = %v", &ready)
	}
	plan := ready.GetRepos()[0]
	got := map[string]*depsv1.Update{}
	for _, u := range plan.GetUpdates() {
		if u.GetPending() {
			t.Errorf("a pending update without pending: %v", u)
		}
		got[u.GetEcosystem()+" "+u.GetName()] = u
	}
	if u := got["Go example.com/fetch"]; u.GetTo() != "v1.5.0" || u.GetLatest() != "v1.6.0" || u.GetKind() != "minor" ||
		u.GetEligibleAt() == nil || u.GetCooldownDays() != 7 || len(u.GetPaths()) != 1 {
		t.Errorf("Go update = %v", u)
	}
	if len(got) != 1 {
		t.Errorf("ready updates = %v", got)
	}
	if len(plan.GetUnknown()) != 0 || plan.GetCommit() == "" || ready.GetManifestSeq() < sync.GetManifestSeq() {
		t.Errorf("plan = %v", plan)
	}

	// With pending, the action and the mise tool show too: their registries give no dates,
	// so their cooldown runs from the sync that first saw them.
	var all depsv1.ListOutdatedResponse
	f.rest(t, "/v1/deps/outdated", url.Values{"repo": {plan.GetRepo()}, "pending": {"true"}}, &all)
	var pending []string
	for _, u := range all.GetRepos()[0].GetUpdates() {
		if u.GetPending() {
			pending = append(pending, u.GetName()+"@"+u.GetTo()+" "+u.GetKind()+" "+u.GetEligibleAt().AsTime().Format(time.DateOnly))
		}
	}
	week := now.AddDate(0, 0, 7).Format(time.DateOnly)
	if want := "actions/checkout@v5 major " + week + ",go@1.25.5 patch " + week; strings.Join(pending, ",") != want {
		t.Errorf("pending = %v, want %s", pending, want)
	}
}

// TestGetFileManifestCounts reads manifests with content and checks the package counts
// GetFile attaches: a go.mod's requires, direct and indirect, a replace to a local folder
// included (the project still requires it); a package-lock's direct packages from its
// package.json; none on other files.
func TestGetFileManifestCounts(t *testing.T) {
	t.Parallel()
	w := fixture(t)
	gittest.Commit(t, w, "go.mod", "module x\n\ngo 1.25\n\nrequire (\n\texample.com/a v1.0.0\n\texample.com/b v1.1.0\n"+
		"\texample.com/local v0.0.0\n\texample.com/c v0.1.0 // indirect\n)\n\nreplace example.com/local => ../local\n", "go")
	gittest.Commit(t, w, "web/package.json", `{"dependencies":{"lodash":"^4"}}`, "npm")
	head := gittest.Commit(t, w, "web/package-lock.json",
		`{"lockfileVersion":3,"packages":{"":{"dependencies":{"lodash":"^4"}},"node_modules/lodash":{"version":"4.17.20"},"node_modules/ms":{"version":"2.1.3"}}}`, "lock")
	big := `{"dependencies":{"lodash":"^4"}}`
	gittest.Commit(t, w, "big/package.json", big+strings.Repeat(" ", int(deps.MaxBytes("package.json"))), "npm: a large project file")
	gittest.Commit(t, w, "big/package-lock.json", gittest.Git(t, w, "show", "HEAD:web/package-lock.json"), "npm: its lock")
	// Without a project file the lock names its direct packages itself, up to the size that ahto reads.
	lockText := gittest.Git(t, w, "show", "HEAD:web/package-lock.json")
	most := lockText + strings.Repeat("\n", int(deps.MaxBytes("package-lock.json"))-len(lockText))
	gittest.Commit(t, w, "alone/package-lock.json", lockText, "npm: alone")
	gittest.Commit(t, w, "most/package-lock.json", most, "npm: as large as may be")
	gittest.Commit(t, w, "over/package-lock.json", most+"\n", "npm: a byte more")
	later := gittest.Commit(t, w, "web/package.json", `{"dependencies":{"lodash":"^4","ms":"^2"}}`, "npm: ms")
	f := serve(t, w)
	ctx := context.Background()
	for _, c := range []struct {
		path string
		want *sourcev1.ManifestCounts
	}{
		{"go.mod", &sourcev1.ManifestCounts{Ecosystem: deps.Go, Direct: 3, Indirect: 1}},
		{"web/package-lock.json", &sourcev1.ManifestCounts{Ecosystem: deps.NPM, Direct: 1, Indirect: 1}},
		{"README.md", nil},
	} {
		file, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: head, Path: c.path, Content: true})
		if err != nil {
			t.Fatalf("GetFile %s: %v", c.path, err)
		}
		if got := file.GetManifest(); !proto.Equal(got, c.want) {
			t.Errorf("GetFile %s manifest = %v, want %v", c.path, got, c.want)
		}
	}

	// The same lock file beside another project file is counted anew. The counts take a place for manifests: with none
	// free the text comes at once without them, and with those that are kept.
	lock := func(commit string) *sourcev1.GetFileResponse {
		t.Helper()
		start := time.Now()
		file, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: commit, Path: "web/package-lock.json", Content: true})
		if err != nil || file.GetText() == "" || time.Since(start) > 10*time.Second {
			t.Fatalf("GetFile at %s: %d bytes in %v, %v", commit, len(file.GetText()), time.Since(start), err)
		}
		return file
	}
	for range cap(f.srv.manifests) {
		f.srv.manifests <- struct{}{}
	}
	if got := lock(later).GetManifest(); got != nil {
		t.Errorf("counted without a place: %v", got)
	}
	if got := lock(head).GetManifest(); got.GetDirect() != 1 || got.GetIndirect() != 1 {
		t.Errorf("the kept counts: %v", got)
	}
	for range cap(f.srv.manifests) {
		<-f.srv.manifests
	}
	if got := lock(later).GetManifest(); got.GetDirect() != 2 || got.GetIndirect() != 0 {
		t.Errorf("counts beside the later package.json: %v", got)
	}
	for _, c := range []struct {
		folder string
		want   *sourcev1.ManifestCounts
	}{
		{"alone", &sourcev1.ManifestCounts{Ecosystem: deps.NPM, Direct: 1, Indirect: 1}},
		{"most", &sourcev1.ManifestCounts{Ecosystem: deps.NPM, Direct: 1, Indirect: 1}},
		{"over", nil},
		{"big", nil}, // beside a project file that was not read
	} {
		file, err := f.srv.GetFile(ctx, &sourcev1.GetFileRequest{Commit: later, Path: c.folder + "/package-lock.json", Content: true})
		if err != nil || file.GetText() == "" || !proto.Equal(file.GetManifest(), c.want) {
			t.Errorf("%s: %d bytes of text, counts %v, want %v, %v", c.folder, len(file.GetText()), file.GetManifest(), c.want, err)
		}
	}
	if n := len(f.srv.manifests); n != 0 {
		t.Errorf("%d places not given back", n)
	}
}
