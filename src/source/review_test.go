package source

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/git/gittest"
)

type noNet struct{ calls *int }

func (n noNet) RoundTrip(*http.Request) (*http.Response, error) {
	*n.calls++
	return nil, errors.New("no network in tests")
}

// A commit of a repository on no known forge, with no Reviewed-on trailer, has no review,
// asks no one, and answers on REST too.
func TestGetReviewNone(t *testing.T) {
	t.Parallel()
	f := serve(t, fixture(t))
	calls := 0
	f.srv.forge = &forge.Client{HTTP: &http.Client{Transport: noNet{&calls}}}
	head := gittest.Git(t, f.w, "rev-parse", "main")
	got, err := f.srv.GetReview(t.Context(), &sourcev1.GetReviewRequest{Commit: head})
	if err != nil || got.GetReview() != nil {
		t.Fatalf("GetReview: %v %v, want an empty answer", got, err)
	}
	var rest sourcev1.GetReviewResponse
	f.rest(t, "/v1/source/review", url.Values{"commit": {head}}, &rest)
	if rest.GetReview() != nil || calls != 0 {
		t.Errorf("REST review %v, %d forge calls; want none", rest.GetReview(), calls)
	}
}

// In public mode every name and text of a review loses its email addresses.
func TestReviewOfHidesEmails(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	rv := &forge.Review{Kind: "gerrit_change", Number: 1, Title: "x by a@b.example", Author: "a@b.example",
		Reviewers: []forge.Reviewer{{Name: "c@d.example", Verdict: "Code-Review+2"}},
		Messages:  []forge.Message{{Author: "Ann", Time: at, Body: "mail c@d.example"}},
		Comments:  []forge.Comment{{Author: "Bob", Time: at, Path: "a.go", Line: 3, Side: "new", Body: "see a@b.example"}}}
	out := reviewOf(rv, true, at)
	if s := out.String(); strings.Contains(s, "@b.example") || strings.Contains(s, "@d.example") {
		t.Errorf("public review carries an email: %s", s)
	}
	if out.GetComments()[0].GetLine() != 3 || out.GetMessages()[0].GetTime().AsTime() != at {
		t.Errorf("review fields: %v", out)
	}
	if open := reviewOf(rv, false, at); open.GetAuthor() != "a@b.example" {
		t.Errorf("outside public mode the author is %q", open.GetAuthor())
	}
}
