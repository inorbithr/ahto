package source

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	sourcev1 "github.com/inorbithr/ahto/src/pb/ahto/source/v1"
)

// GetBlame gives each line of a file the commit, path and line `git blame` gives it, and
// each commit its author and subject; a commit fixes the answer, so it is immutable.
func TestBlameMatchGit(t *testing.T) {
	w := activityFixture(t)
	chain := strings.Split(gittest.Git(t, w, "rev-list", "--first-parent", "main"), "\n")
	f := serveLake(t, w, false)
	var repos sourcev1.ListRepositoriesResponse
	f.rest(t, "/v1/source/repositories", nil, &repos)
	repo := repos.GetRepositories()[0].GetId()

	for _, c := range []string{chain[0], chain[len(chain)/2], chain[len(chain)-1]} {
		for _, p := range []string{"src/main.go", "README.md", "docs/guide.md"} {
			if gittest.Git(t, w, "ls-tree", "--name-only", c, "--", p) == "" {
				continue
			}
			var got sourcev1.GetBlameResponse
			resp := f.rest(t, "/v1/source/blame", url.Values{"repo": {repo}, "commit": {c}, "path": {p}}, &got)
			if resp.Header.Get("Cache-Control") != immutable {
				t.Errorf("blame %s at %s: Cache-Control %q", p, c, resp.Header.Get("Cache-Control"))
			}
			var lines []string
			for _, h := range got.GetHunks() {
				for i := range h.GetLines() {
					lines = append(lines, fmt.Sprintf("%s %s %d %d", h.GetCommit(), h.GetPath(), h.GetOriginalLine()+i, h.GetLine()+i))
				}
			}
			var want []string
			var oid, orig, final, path string
			for l := range strings.Lines(gittest.Git(t, w, "blame", "--line-porcelain", c, "--", p)) {
				l = strings.TrimSuffix(l, "\n")
				switch fields := strings.Fields(l); {
				case strings.HasPrefix(l, "\t"):
					want = append(want, fmt.Sprintf("%s %s %s %s", oid, path, orig, final))
				case strings.HasPrefix(l, "filename "):
					path = strings.TrimPrefix(l, "filename ")
				case len(fields) >= 3 && len(fields[0]) == 40:
					oid, orig, final = fields[0], fields[1], fields[2]
				}
			}
			if !slices.Equal(lines, want) || len(want) == 0 {
				t.Errorf("blame %s at %s:\n%q\nwant\n%q", p, c, lines, want)
			}
			for _, bc := range got.GetCommits() {
				wantC := gittest.Git(t, w, "log", "-1", "--format=%an|%ae|%at|%s", bc.GetCommit())
				if g := fmt.Sprintf("%s|%s|%d|%s", bc.GetAuthor(), bc.GetEmail(), bc.GetAuthorTime().GetSeconds(), bc.GetSubject()); g != wantC {
					t.Errorf("blame commit %s: %s, want %s", bc.GetCommit(), g, wantC)
				}
				if !slices.ContainsFunc(got.GetHunks(), func(h *sourcev1.BlameHunk) bool { return h.GetCommit() == bc.GetCommit() }) {
					t.Errorf("blame commit %s names no hunk", bc.GetCommit())
				}
			}
		}
	}

	for route, code := range map[string]int{
		"commit=main&path=README.md":                            http.StatusBadRequest,
		"commit=" + chain[0] + "&path=src":                      http.StatusBadRequest,
		"commit=" + chain[0] + "&path=../x":                     http.StatusBadRequest,
		"commit=" + chain[0] + "&path=nope.txt":                 http.StatusNotFound,
		"commit=" + strings.Repeat("0", 40) + "&path=README.md": http.StatusNotFound,
	} {
		resp, body := f.get(t, "/v1/source/blame?repo="+url.QueryEscape(repo)+"&"+route)
		if resp.StatusCode != code || resp.Header.Get("Cache-Control") == immutable || strings.Contains(string(body), f.s.Dir) {
			t.Errorf("blame %s: %d %q %s, want %d", route, resp.StatusCode, resp.Header.Get("Cache-Control"), body, code)
		}
	}
}
