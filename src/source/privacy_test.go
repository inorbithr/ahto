package source

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
)

// In public mode no answer carries an email address: not a commit's author or committer,
// not its message (a sign-off line), not blame, the authors, the upkeep or a file's
// owners. Outside public mode GetCommit still has them, so the check can fail.
func TestPublicHidesEmails(t *testing.T) {
	t.Parallel()
	w := searchFixture(t)
	if err := os.WriteFile(filepath.Join(w, "net", "openConn.go"), []byte("package net\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "commit", "-q", "-am", "net: trim\n\nSigned-off-by: Di <di@signoff.example>", "--author", "Di <di@signoff.example>")
	// Some authors put an address in the name field too, and git keeps it (2026-11-25).
	if err := os.WriteFile(filepath.Join(w, "net", "openConn.go"), []byte("package net\n\nvar x = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gittest.Git(t, w, "commit", "-q", "-am", "net: tidy for namemail@inname.example", "--author", "namemail@inname.example <nm@inname.example>")
	f := serve(t, w)
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()
	head := gittest.Git(t, w, "rev-parse", "HEAD")
	di := gittest.Git(t, w, "rev-parse", "HEAD~1")
	routes := []string{
		"/v1/source/commit?" + url.Values{"repo": {repo}, "commit": {di}}.Encode(),
		"/v1/source/commit?" + url.Values{"repo": {repo}, "commit": {head}}.Encode(),
		"/v1/source/history?" + url.Values{"repo": {repo}, "commit": {head}}.Encode(),
		"/v1/source/history/stream?" + url.Values{"repo": {repo}, "commit": {head}}.Encode(),
		"/v1/source/timelapse/stream?" + url.Values{"repo": {repo}, "commit": {head}, "bucket": {"day"}}.Encode(),
		"/v1/source/activity/stream?" + url.Values{"repo": {repo}, "commit": {head}, "paths": {"", "net"}}.Encode(),
		"/v1/source/upkeep/stream?" + url.Values{"repo": {repo}, "commit": {head}, "paths": {"", "net"}}.Encode(),
		"/v1/source/tree?" + url.Values{"repo": {repo}, "commit": {head}, "path": {"net"}}.Encode(),
		"/v1/source/file?" + url.Values{"repo": {repo}, "commit": {head}, "path": {"net/openConn.go"}}.Encode(),
		"/v1/source/authors?" + url.Values{"repo": {repo}, "commit": {head}}.Encode(),
		"/v1/source/upkeep?" + url.Values{"repo": {repo}, "commit": {head}}.Encode(),
		"/v1/source/blame?" + url.Values{"repo": {repo}, "commit": {head}, "path": {"net/reconnect.go"}}.Encode(),
		"/v1/source/search?" + url.Values{"text": {"tidy"}}.Encode(),
		"/v1/source/search?" + url.Values{"text": {"namemail"}}.Encode(),
		"/v1/source/query/stream?" + url.Values{"sql": {"SELECT * FROM commits"}}.Encode(),
	}
	leaks := []string{"secretmail", "hiddenhost", "signoff.example", "inname.example"}
	get := func(route string) string {
		t.Helper()
		resp, body := f.get(t, route)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", route, resp.StatusCode, body)
		}
		return string(body)
	}
	// Outside public mode, and cached: public mode must not take these answers.
	for _, r := range routes {
		get(r)
	}
	if body := get(routes[0]); !strings.Contains(body, "di@signoff.example") {
		t.Fatalf("GetCommit outside public mode has no email: %s", body)
	}
	f.srv.SetPublic(true)
	defer f.srv.SetPublic(false)
	for _, r := range routes {
		body := get(r)
		for _, leak := range leaks {
			if strings.Contains(body, leak) {
				t.Errorf("%s in public mode carries %q: %s", r, leak, body)
			}
		}
	}
	if body := get(routes[0]); !strings.Contains(body, "Signed-off-by: Di <[email hidden]>") || !strings.Contains(body, `"name":"Di"`) {
		t.Errorf("GetCommit in public mode lost the name or the sign-off line: %s", body)
	}
}
