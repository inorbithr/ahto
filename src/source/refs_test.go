package source

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/git/gittest"
	sourcev1 "github.com/inorbithr/ahto/src/pb/ahto/source/v1"
)

func TestListRefs(t *testing.T) {
	w := fixture(t)
	f := serve(t, w)

	var all sourcev1.ListRefsResponse
	f.rest(t, "/v1/source/refs", url.Values{}, &all)
	byName := map[string]*sourcev1.Ref{}
	for i, r := range all.GetRefs() {
		byName[r.GetName()] = r
		if i > 0 && all.GetRefs()[i-1].GetName() >= r.GetName() {
			t.Errorf("refs are not in name order: %s before %s", all.GetRefs()[i-1].GetName(), r.GetName())
		}
	}
	head := gittest.Git(t, w, "rev-parse", "main")
	if m := byName["refs/heads/main"]; m == nil || m.GetKind() != "branch" || m.GetShortName() != "main" || m.GetCommit() != head || m.GetTarget() != head {
		t.Fatalf("main = %v, want a branch at %s", m, head)
	}
	tagObj := gittest.Git(t, w, "rev-parse", "v1")
	tagCommit := gittest.Git(t, w, "rev-parse", "v1^{commit}")
	if v := byName["refs/tags/v1"]; v == nil || v.GetKind() != "tag" || v.GetTarget() != tagObj || v.GetCommit() != tagCommit || tagObj == tagCommit {
		t.Fatalf("v1 = %v, want an annotated tag %s peeled to %s", v, tagObj, tagCommit)
	}

	var tags sourcev1.ListRefsResponse
	f.rest(t, "/v1/source/refs", url.Values{"kind": {"tag"}}, &tags)
	if len(tags.GetRefs()) == 0 {
		t.Fatal("no tags")
	}
	for _, r := range tags.GetRefs() {
		if r.GetKind() != "tag" || !strings.HasPrefix(r.GetName(), "refs/tags/") {
			t.Errorf("kind=tag returned %s", r.GetName())
		}
	}

	var p1, p2 sourcev1.ListRefsResponse
	f.rest(t, "/v1/source/refs", url.Values{"page_size": {"1"}}, &p1)
	if len(all.GetRefs()) > 1 {
		if len(p1.GetRefs()) != 1 || p1.GetNextPageToken() == "" {
			t.Fatalf("page 1 = %d refs, token %q", len(p1.GetRefs()), p1.GetNextPageToken())
		}
		f.rest(t, "/v1/source/refs", url.Values{"page_size": {"1"}, "page_token": {p1.GetNextPageToken()}}, &p2)
		if p2.GetRefs()[0].GetName() != all.GetRefs()[1].GetName() {
			t.Errorf("page 2 starts at %s, want %s", p2.GetRefs()[0].GetName(), all.GetRefs()[1].GetName())
		}
	}

	for q, name := range map[string]string{"kind=remote": "kind", "page_size=-1": "page_size", "page_token=zz": "page_token"} {
		resp, _ := f.get(t, "/v1/source/refs?"+q)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400 (%s)", q, resp.StatusCode, name)
		}
	}
	if resp, _ := f.get(t, "/v1/source/refs?repo=nope"); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown repo: %d, want 404", resp.StatusCode)
	}
}
