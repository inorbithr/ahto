package source

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/crawl"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/query"
)

// errorInfo is the ErrorInfo detail of a gateway error body.
type errorInfo struct {
	Reason   string            `json:"reason"`
	Metadata map[string]string `json:"metadata"`
}

// problem decodes the body of an error answer and its first detail.
func problem(t *testing.T, body []byte) (protocol.Problem, errorInfo) {
	t.Helper()
	var p protocol.Problem
	if err := json.Unmarshal(body, &p); err != nil {
		t.Fatalf("error body %s: %v", body, err)
	}
	var info errorInfo
	if len(p.Details) > 0 {
		if err := json.Unmarshal(p.Details[0], &info); err != nil {
			t.Fatalf("detail %s: %v", p.Details[0], err)
		}
	}
	return p, info
}

// A path that is not in the snapshot is refused the same way by stats, file, tree and (when
// no commit ever changed it) authors and upkeep, naming the whole path and saying it is the
// path, not the repository, that was not found. A deleted path keeps its history. Source:
// issue 993 (2026-12-06).
func TestMissingPath(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	gittest.Commit(t, w, "keep/a.txt", "a\n", "add a")
	gittest.Commit(t, w, "gone/b.txt", "b\n", "add b")
	gittest.Git(t, w, "rm", "-q", "-r", "gone")
	gittest.Git(t, w, "commit", "-q", "-m", "delete gone")
	gittest.Git(t, w, "tag", "-a", "-m", "release", "v1")
	head := gittest.Git(t, w, "rev-parse", "HEAD")
	f := serve(t, w)

	for _, route := range []string{"files/stats", "tree", "file", "authors", "upkeep"} {
		q := url.Values{"commit": {head}, "path": {"nope/x"}}.Encode()
		resp, body := f.get(t, "/v1/source/"+route+"?"+q)
		p, info := problem(t, body)
		if resp.StatusCode != http.StatusNotFound || p.Code != "not_found" {
			t.Errorf("%s: %d %s, want 404 not_found", route, resp.StatusCode, body)
			continue
		}
		if info.Reason != "path_not_found" || info.Metadata["path"] != "nope/x" || info.Metadata["commit"] != head {
			t.Errorf("%s: detail %+v, want reason path_not_found for nope/x at %s", route, info, head)
		}
		if !strings.Contains(p.Message, `"nope/x"`) || !strings.Contains(p.Message, "path") {
			t.Errorf("%s: message %q does not name the whole path", route, p.Message)
		}
	}

	// History, activity and the MCP activity tool refuse a path no commit ever changed and
	// that is not in the snapshot, as the others do (issue 1007).
	for _, route := range []string{"history", "activity", "authors"} {
		q := url.Values{"commit": {head}, "path": {"nope/x"}}.Encode()
		resp, body := f.get(t, "/v1/source/"+route+"?"+q)
		if _, info := problem(t, body); resp.StatusCode != http.StatusNotFound || info.Reason != "path_not_found" || info.Metadata["path"] != "nope/x" {
			t.Errorf("%s of a path that never existed: %d %s, want 404 path_not_found", route, resp.StatusCode, body)
		}
	}
	if resp, body := f.get(t, "/v1/source/history/stream?"+url.Values{"commit": {head}, "path": {"nope/x"}}.Encode()); resp.StatusCode == http.StatusOK && !strings.Contains(string(body), "not_found") {
		t.Errorf("history stream of a path that never existed: %d %s, want not_found", resp.StatusCode, body)
	}
	if _, err := callBuiltin(t, f.srv.Builtins(), "", "activity", map[string]string{"path": "nope/x"}); status.Code(err) != codes.NotFound {
		t.Errorf("activity tool of a path that never existed: %v, want not found", err)
	}

	// A path that exists but has no rows in the window is a real empty answer, 200.
	future := "2999-01-01T00:00:00Z"
	for _, route := range []string{"history", "activity", "authors"} {
		for _, p := range []string{"keep", "keep/a.txt", "gone/b.txt"} {
			resp, body := f.get(t, "/v1/source/"+route+"?"+url.Values{"commit": {head}, "path": {p}, "since": {future}}.Encode())
			if resp.StatusCode != http.StatusOK {
				t.Errorf("%s %q since %s: %d %s, want 200 with no rows", route, p, future, resp.StatusCode, body)
			}
		}
	}
	for _, p := range []string{"keep", "keep/a.txt"} {
		for _, tool := range []string{"hot_files", "activity"} {
			if rows, err := callBuiltin(t, f.srv.Builtins(), "", tool, map[string]string{"path": p, "since": future}); err != nil || len(rows) != 0 {
				t.Errorf("%s of %q since %s: %v, %v, want no rows and no error", tool, p, future, rows, err)
			}
		}
	}

	// A file used as a directory is the same refusal, naming the path asked for.
	_, body := f.get(t, "/v1/source/files/stats?"+url.Values{"commit": {head}, "path": {"keep/a.txt/deeper"}}.Encode())
	if _, info := problem(t, body); info.Reason != "path_not_found" || info.Metadata["path"] != "keep/a.txt/deeper" {
		t.Errorf("a file as a directory: %s", body)
	}

	// A path in the snapshot, and the root, still answer.
	for _, route := range []string{"files/stats", "tree", "authors", "history", "activity"} {
		for _, p := range []string{"", "keep"} {
			if resp, body := f.get(t, "/v1/source/"+route+"?"+url.Values{"commit": {head}, "path": {p}}.Encode()); resp.StatusCode != http.StatusOK {
				t.Errorf("%s %q: %d %s, want 200", route, p, resp.StatusCode, body)
			}
		}
	}

	// A deleted path is not in the snapshot but has history: the history routes answer it,
	// the snapshot routes refuse it.
	for _, route := range []string{"history", "authors", "activity", "upkeep"} {
		resp, body := f.get(t, "/v1/source/"+route+"?"+url.Values{"commit": {head}, "path": {"gone/b.txt"}}.Encode())
		if resp.StatusCode != http.StatusOK || strings.Contains(string(body), `"commits":[]`) || strings.Contains(string(body), `"authors":[]`) {
			t.Errorf("%s of a deleted path: %d %s, want 200 with rows", route, resp.StatusCode, body)
		}
	}
	for _, route := range []string{"files/stats", "tree"} {
		if resp, _ := f.get(t, "/v1/source/"+route+"?"+url.Values{"commit": {head}, "path": {"gone"}}.Encode()); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s of a deleted path: %d, want 404", route, resp.StatusCode)
		}
	}

	// An unknown repository is not_found too, with its own reason, so a program can tell
	// the two apart.
	resp, body := f.get(t, "/v1/source/files/stats?"+url.Values{"repo": {"nope/repo"}, "commit": {head}, "path": {"keep"}}.Encode())
	p, info := problem(t, body)
	if resp.StatusCode != http.StatusNotFound || p.Code != "not_found" || info.Reason != "repository_not_found" || info.Metadata["repo"] != "nope/repo" {
		t.Errorf("unknown repository: %d %s, want 404 repository_not_found", resp.StatusCode, body)
	}
	if !strings.Contains(p.Message, "repository") {
		t.Errorf("unknown repository message %q does not say repository", p.Message)
	}

	// The MCP tools over StatsQuery refuse a missing path as the routes do.
	_, err := callBuiltin(t, f.srv.Builtins(), "", "hot_files", map[string]string{"path": "nope/x"})
	if status.Code(err) != codes.NotFound || !strings.Contains(err.Error(), `"nope/x"`) {
		t.Errorf("hot_files of a missing path: %v, want not found naming nope/x", err)
	}
	if _, err := callBuiltin(t, f.srv.Builtins(), "", "hot_files", map[string]string{"path": "keep"}); err != nil {
		t.Errorf("hot_files of keep: %v", err)
	}
}

// A name that matches more than one repository or revision is an invalid argument with the
// reason ambiguous and the candidates in the details, not a not_found; the test is on the
// error's type and reason, not its message (issue 1021).
func TestAmbiguousName(t *testing.T) {
	t.Parallel()
	err := repoStatus(crawl.AmbiguousError{Name: "x/y", Candidates: []string{"a", "b"}}, "x/y")
	st := status.Convert(err)
	if st.Code() != codes.InvalidArgument {
		t.Fatalf("ambiguous repository: %v, want InvalidArgument", err)
	}
	info := st.Details()[0].(*errdetails.ErrorInfo)
	if info.GetReason() != query.Ambiguous || info.GetMetadata()["candidates"] != "a,b" || info.GetMetadata()["repo"] != "x/y" {
		t.Errorf("ambiguous repository detail: %v", info)
	}
	err = StatusOf(fmt.Errorf("wrapped: %w", query.AmbiguousError{Name: "abcd", Repo: "r", Candidates: []string{"abcd1", "abcd2"}}))
	st = status.Convert(err)
	if st.Code() != codes.InvalidArgument || st.Details()[0].(*errdetails.ErrorInfo).GetMetadata()["candidates"] != "abcd1,abcd2" {
		t.Errorf("ambiguous revision: %v", err)
	}
	if code := status.Code(repoStatus(errors.New("no repository"), "z")); code != codes.NotFound {
		t.Errorf("unknown repository: %v, want NotFound", code)
	}
}

// The error of a call that names no repository lists the ones there are by name. Its detail holds
// the id of each, so the gateway can judge an error by what its text says.
func TestNoNameListsIDs(t *testing.T) {
	t.Parallel()
	gone := "1"
	rows := []lake.RepositoryRow{
		{RepoID: "2", IdentityKey: "github.com/acme/web", DisplayName: "github.com/acme/web"},
		{RepoID: "1", IdentityKey: "github.com/acme/api", DisplayName: "github.com/acme/api"},
		{RepoID: "3", IdentityKey: "github.com/acme/old", DisplayName: "github.com/acme/old", RemovedRun: &gone},
	}
	_, err := crawl.NewCatalog(rows...).Select("", "repo")
	st := status.Convert(repoStatus(err, ""))
	if st.Code() != codes.NotFound || st.Message() != "the lake has 2 repositories; name one with repo: github.com/acme/api, github.com/acme/web" {
		t.Fatalf("no name: %v", st)
	}
	if info := st.Details()[0].(*errdetails.ErrorInfo); info.GetReason() != query.RepositoryNotFound || info.GetMetadata()["candidates"] != "1,2" {
		t.Errorf("no name, detail: %v", info)
	}
	// Too many to list: the text names none, so the detail does not either.
	rows = nil
	for i := range 21 {
		k := fmt.Sprintf("github.com/acme/r%d", i)
		rows = append(rows, lake.RepositoryRow{RepoID: k, IdentityKey: k, DisplayName: k})
	}
	_, err = crawl.NewCatalog(rows...).Select("", "repo")
	st = status.Convert(repoStatus(err, ""))
	if _, has := st.Details()[0].(*errdetails.ErrorInfo).GetMetadata()["candidates"]; has || st.Message() != "the lake has 21 repositories; name one with repo" {
		t.Errorf("21 repositories: %v", st)
	}
}
