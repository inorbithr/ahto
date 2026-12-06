package source

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/protocol"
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

	// History and activity keep answering for a path that never existed: empty, not refused.
	for _, route := range []string{"history", "activity"} {
		if resp, body := f.get(t, "/v1/source/"+route+"?"+url.Values{"commit": {head}, "path": {"nope/x"}}.Encode()); resp.StatusCode != http.StatusOK {
			t.Errorf("%s of a path that never existed: %d %s, want 200", route, resp.StatusCode, body)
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
