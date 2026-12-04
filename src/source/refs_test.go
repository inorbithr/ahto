package source

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/git/gittest"
)

func TestListRefs(t *testing.T) {
	t.Parallel()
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
	if all.GetTotalSize() != int64(len(all.GetRefs())) || all.GetTotalSize() < 2 {
		t.Errorf("total_size = %d for %d refs", all.GetTotalSize(), len(all.GetRefs()))
	}
	head := gittest.Git(t, w, "rev-parse", "main")
	if m := byName["refs/heads/main"]; m == nil || m.GetKind() != "branch" || m.GetShortName() != "main" || m.GetCommit() != head || m.GetTarget() != head || !m.GetSelected() {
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

	if tags.GetTotalSize() != int64(len(tags.GetRefs())) {
		t.Errorf("kind=tag total_size = %d for %d tags", tags.GetTotalSize(), len(tags.GetRefs()))
	}

	var p1, p2 sourcev1.ListRefsResponse
	f.rest(t, "/v1/source/refs", url.Values{"page_size": {"1"}}, &p1)
	if len(all.GetRefs()) > 1 {
		if len(p1.GetRefs()) != 1 || p1.GetNextPageToken() == "" {
			t.Fatalf("page 1 = %d refs, token %q", len(p1.GetRefs()), p1.GetNextPageToken())
		}
		if p1.GetTotalSize() != all.GetTotalSize() {
			t.Errorf("page 1 total_size = %d, want %d", p1.GetTotalSize(), all.GetTotalSize())
		}
		f.rest(t, "/v1/source/refs", url.Values{"page_size": {"1"}, "page_token": {p1.GetNextPageToken()}}, &p2)
		if p2.GetRefs()[0].GetName() != all.GetRefs()[1].GetName() {
			t.Errorf("page 2 starts at %s, want %s", p2.GetRefs()[0].GetName(), all.GetRefs()[1].GetName())
		}
	}

	// Public mode hides emails, not refs: the answer is the same.
	f.srv.SetPublic(true)
	defer f.srv.SetPublic(false)
	var pub sourcev1.ListRefsResponse
	f.rest(t, "/v1/source/refs", url.Values{}, &pub)
	if len(pub.GetRefs()) != len(all.GetRefs()) || pub.GetTotalSize() != all.GetTotalSize() {
		t.Errorf("public mode lists %d refs (total %d), want %d (%d)", len(pub.GetRefs()), pub.GetTotalSize(), len(all.GetRefs()), all.GetTotalSize())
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
