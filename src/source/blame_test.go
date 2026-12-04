package source

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"google.golang.org/protobuf/proto"
)

// GetBlame gives each line of a file the commit, path and line `git blame` gives it, and
// each commit its author and subject; a commit fixes the answer, so it is immutable.
func TestBlameMatchGit(t *testing.T) {
	t.Parallel()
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
			if int(got.GetTotalLines()) != len(want) {
				t.Errorf("blame %s at %s: %d lines, want %d", p, c, got.GetTotalLines(), len(want))
			}
			// authors_only counts the lines each author last changed, most first, with no hunks.
			var sum sourcev1.GetBlameResponse
			f.rest(t, "/v1/source/blame", url.Values{"repo": {repo}, "commit": {c}, "path": {p}, "authors_only": {"true"}}, &sum)
			wantBy := map[string]int{}
			for _, l := range want {
				wantBy[gittest.Git(t, w, "log", "-1", "--format=%ae", strings.Fields(l)[0])]++
			}
			gotBy, total := map[string]int{}, 0
			for i, a := range sum.GetAuthors() {
				gotBy[a.GetEmail()] = int(a.GetLines())
				total += int(a.GetLines())
				if i > 0 && a.GetLines() > sum.GetAuthors()[i-1].GetLines() {
					t.Errorf("blame %s at %s: authors not by most lines first: %v", p, c, sum.GetAuthors())
				}
				if a.GetCommits() < 1 || a.GetAuthor() == "" {
					t.Errorf("blame %s at %s: author %v", p, c, a)
				}
			}
			if !maps.Equal(gotBy, wantBy) || total != len(want) || len(sum.GetHunks()) > 0 || len(sum.GetCommits()) > 0 || int(sum.GetAuthorsTotal()) != len(wantBy) {
				t.Errorf("blame %s at %s authors_only: %v (%d hunks, %d in all), want %v", p, c, gotBy, len(sum.GetHunks()), sum.GetAuthorsTotal(), wantBy)
			}
			// A limit keeps the authors with the most lines and still counts them all.
			var top sourcev1.GetBlameResponse
			f.rest(t, "/v1/source/blame", url.Values{"repo": {repo}, "commit": {c}, "path": {p}, "authors_only": {"true"}, "limit": {"1"}}, &top)
			if len(top.GetAuthors()) != 1 || top.GetAuthors()[0].GetLines() != sum.GetAuthors()[0].GetLines() || int(top.GetAuthorsTotal()) != len(wantBy) {
				t.Errorf("blame %s at %s authors_only limit 1: %v (%d in all), want the first of %v", p, c, top.GetAuthors(), top.GetAuthorsTotal(), sum.GetAuthors())
			}
			// A range is the same lines, cut at both ends, with only the commits it names.
			if len(want) >= 3 {
				var part sourcev1.GetBlameResponse
				f.rest(t, "/v1/source/blame", url.Values{"repo": {repo}, "commit": {c}, "path": {p}, "start_line": {"2"}, "end_line": {"3"}}, &part)
				var got []string
				for _, h := range part.GetHunks() {
					for i := range h.GetLines() {
						got = append(got, fmt.Sprintf("%s %s %d %d", h.GetCommit(), h.GetPath(), h.GetOriginalLine()+i, h.GetLine()+i))
					}
				}
				if !slices.Equal(got, want[1:3]) || len(part.GetCommits()) > len(part.GetHunks()) || part.GetTotalLines() != lake.Int32(len(want)) {
					t.Errorf("blame %s at %s lines 2 to 3: %q, want %q", p, c, got, want[1:3])
				}
			}
		}
	}
	if resp, _ := f.get(t, "/v1/source/blame?repo="+url.QueryEscape(repo)+"&commit="+chain[0]+"&path=README.md&start_line=9999"); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("blame past the last line: %d", resp.StatusCode)
	}

	// A branch, a short id or no commit is the commit it names now: the same answer, never
	// cached as immutable.
	var head sourcev1.GetBlameResponse
	f.rest(t, "/v1/source/blame", url.Values{"repo": {repo}, "commit": {chain[0]}, "path": {"README.md"}}, &head)
	for _, c := range []string{"main", chain[0][:7], ""} {
		var got sourcev1.GetBlameResponse
		f.rest(t, "/v1/source/blame", url.Values{"repo": {repo}, "commit": {c}, "path": {"README.md"}}, &got)
		if !proto.Equal(&got, &head) {
			t.Errorf("blame at %q is not the blame at the head", c)
		}
	}

	for route, code := range map[string]int{
		"commit=main&path=README.md":                            http.StatusOK,
		"commit=" + chain[0][:7] + "&path=README.md":            http.StatusOK,
		"path=README.md":                                        http.StatusOK,
		"commit=nope&path=README.md":                            http.StatusNotFound,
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

// An authors_only blame of a file with more authors than the MCP default answers every
// author for limit 0, as gRPC and REST say, and the first limit of them otherwise;
// authors_total counts them all either way.
func TestBlameAuthorsLimit(t *testing.T) {
	t.Parallel()
	b := &sourcev1.GetBlameResponse{TotalLines: 78}
	for i := range 12 {
		c := fmt.Sprintf("c%02d", i)
		b.Commits = append(b.Commits, &sourcev1.BlameCommit{Commit: c, Author: fmt.Sprintf("a%02d", i), Email: c + "@x"})
		b.Hunks = append(b.Hunks, &sourcev1.BlameHunk{Commit: c, Line: int32(i*10 + 1), Lines: int32(12 - i)})
	}
	for limit, want := range map[int]int{0: 12, 3: 3, 50: 12} {
		got := blameAuthors(b, limit)
		if len(got.GetAuthors()) != want || got.GetAuthorsTotal() != 12 || got.GetAuthors()[0].GetLines() != 12 {
			t.Errorf("limit %d: %d authors of %d, first %v, want %d of 12", limit, len(got.GetAuthors()), got.GetAuthorsTotal(), got.GetAuthors()[0], want)
		}
	}
}
