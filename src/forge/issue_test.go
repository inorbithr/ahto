package forge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseIssueRef(t *testing.T) {
	for in, want := range map[string]string{
		"acme/app#12":                              "github.com/acme/app#12",
		"github.com/acme/app#12":                   "github.com/acme/app#12",
		"https://github.com/acme/app/issues/12":    "github.com/acme/app#12",
		"https://github.com/acme/app/issues/12/":   "github.com/acme/app#12",
		"https://github.com/acme/app/issues/12#c1": "github.com/acme/app#12",
	} {
		repo, n, err := ParseIssueRef(in)
		if err != nil || repo+"#"+itoa(n) != want {
			t.Errorf("%q = %q %d %v, want %s", in, repo, n, err, want)
		}
	}
	for _, bad := range []string{"", "acme/app", "acme#1", "acme/app#0", "acme/app#x", "https://github.com/acme/app/pull/3", "https://gitlab.com/a/b/issues/1", "a/b/c#1"} {
		if _, _, err := ParseIssueRef(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestGetIssueAndWrites(t *testing.T) {
	var writes []string
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/acme/app/issues/7", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch {
			b, _ := io.ReadAll(r.Body)
			writes = append(writes, "PATCH "+string(b))
			return
		}
		_, _ = io.WriteString(w, `{"number":7,"html_url":"https://github.com/acme/app/issues/7","title":"t","state":"closed","state_reason":"completed"}`)
	})
	mux.HandleFunc("/repos/acme/app/issues/7/timeline", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `[
			{"event":"labeled"},
			{"event":"cross-referenced","source":{"issue":{"number":8,"html_url":"https://github.com/acme/app/pull/8","state":"closed","pull_request":{"merged_at":"2026-12-01T00:00:00Z"},"repository":{"full_name":"acme/app"}}}},
			{"event":"cross-referenced","source":{"issue":{"number":9,"html_url":"https://github.com/acme/app/issues/9","state":"open","repository":{"full_name":"acme/app"}}}},
			{"event":"cross-referenced","source":{"issue":{"number":3,"html_url":"https://github.com/other/x/pull/3","state":"open","pull_request":{},"repository":{"full_name":"other/x"}}}}]`)
	})
	mux.HandleFunc("/repos/acme/app/issues/7/comments", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		writes = append(writes, r.Method+" "+string(b))
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{}`)
	})
	mux.HandleFunc("/repos/acme/app/issues/8", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"number":8,"state":"open","pull_request":{"url":"x"}}`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), GitHubAPI: srv.URL, GitHubToken: "t0ken"}

	is, err := c.GetIssue(context.Background(), "github.com/acme/app", 7)
	if err != nil {
		t.Fatal(err)
	}
	if is.State != "closed_completed" || len(is.Pulls) != 1 || is.Pulls[0].Number != 8 || is.Pulls[0].State != "merged" {
		t.Errorf("issue = %+v: want closed_completed and the one merged pull of this repository", is)
	}
	if _, err := c.GetIssue(context.Background(), "github.com/acme/app", 8); !errors.Is(err, ErrNotFound) {
		t.Errorf("a pull request read as an issue: %v, want ErrNotFound", err)
	}
	if err := c.CommentIssue(context.Background(), "github.com/acme/app", 7, "hi"); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseIssueNotPlanned(context.Background(), "github.com/acme/app", 7); err != nil {
		t.Fatal(err)
	}
	want := []string{`POST {"body":"hi"}`, `PATCH {"state":"closed","state_reason":"not_planned"}`}
	if len(writes) != 2 || writes[0] != want[0] || writes[1] != want[1] {
		t.Errorf("writes = %q, want %q", writes, want)
	}
	if _, err := c.GetIssue(context.Background(), "gitlab.com/acme/app", 7); err == nil {
		t.Error("a GitLab repository was read as GitHub")
	}
}
