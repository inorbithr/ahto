package forge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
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
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `[{"body":"one"},{"body":"two words\n\n<!-- x -->"}]`)
			return
		}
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
	for text, want := range map[string]bool{"words\n\n<!-- x": true, "three": false} {
		if got, err := c.Commented(context.Background(), "github.com/acme/app", 7, text); err != nil || got != want {
			t.Errorf("Commented(%q) = %v, %v, want %v", text, got, err, want)
		}
	}
	if err := c.CommentIssue(context.Background(), "github.com/acme/app", 7, "hi"); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseIssue(context.Background(), "github.com/acme/app", 7, false); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseIssue(context.Background(), "github.com/acme/app", 7, true); err != nil {
		t.Fatal(err)
	}
	want := []string{`POST {"body":"hi"}`, `PATCH {"state":"closed","state_reason":"not_planned"}`, `PATCH {"state":"closed","state_reason":"completed"}`}
	if !slices.Equal(writes, want) {
		t.Errorf("writes = %q, want %q", writes, want)
	}
	if _, err := c.GetIssue(context.Background(), "gitlab.com/acme/app", 7); err == nil {
		t.Error("a GitLab repository was read as GitHub")
	}
}

// TestFindIssueSurvivesSearchLag: the search index has not seen the new issue yet, the
// scan of recently changed issues has, and a pull request that carries the marker is
// never the answer.
func TestFindIssueSurvivesSearchLag(t *testing.T) {
	const marker = "<!-- ahto-task:01ABC -->"
	var created map[string]any
	var searches, lists int
	mux := http.NewServeMux()
	mux.HandleFunc("/search/issues", func(w http.ResponseWriter, r *http.Request) {
		searches++
		if q := r.URL.Query().Get("q"); !strings.Contains(q, "repo:acme/app") || !strings.Contains(q, "01ABC") {
			t.Errorf("search q = %q", q)
		}
		_, _ = io.WriteString(w, `{"items":[]}`) // the index lags
	})
	mux.HandleFunc("/repos/acme/app/issues", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			_ = json.NewDecoder(r.Body).Decode(&created)
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"number":5,"html_url":"https://github.com/acme/app/issues/5"}`)
			return
		}
		lists++
		if r.URL.Query().Get("since") == "" || r.URL.Query().Get("state") != "all" {
			t.Errorf("list query = %q", r.URL.RawQuery)
		}
		_, _ = io.WriteString(w, `[{"number":4,"html_url":"p","body":"`+marker+`","pull_request":{"url":"x"}},{"number":5,"html_url":"https://github.com/acme/app/issues/5","body":"text\n`+marker+`"}]`)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), GitHubAPI: srv.URL, GitHubToken: "t0ken"}
	n, url, err := c.CreateIssue(context.Background(), "github.com/acme/app", NewIssue{Title: "t", Body: "b", Labels: []string{"docs"}})
	if err != nil || n != 5 || url == "" || created["title"] != "t" || created["labels"] == nil {
		t.Fatalf("create: %d %q %v %v", n, url, err, created)
	}
	n, _, err = c.FindIssue(context.Background(), "github.com/acme/app", marker, "01ABC", time.Now().Add(-time.Hour))
	if err != nil || n != 5 || searches != 1 || lists != 1 {
		t.Errorf("find = %d %v (searches %d, lists %d), want issue 5 through the scan", n, err, searches, lists)
	}
}

// TestSecretHidesItself: a token that reaches a format verb, a Go-syntax print or a JSON
// document by mistake prints as ***.
func TestSecretHidesItself(t *testing.T) {
	s := Secret("ghp_CANARY")
	b, _ := json.Marshal(struct{ T Secret }{s})
	for _, got := range []string{fmt.Sprint(s), fmt.Sprintf("%v %+v %#v %s %q %x", s, s, s, s, s, s), string(b), fmt.Sprint(&s)} {
		if strings.Contains(got, "CANARY") || !strings.Contains(got, "***") {
			t.Errorf("a secret printed as %q", got)
		}
	}
	if s.Reveal() != "ghp_CANARY" {
		t.Error("reveal lost the text")
	}
}

// TestTokenGoesToTheAPIHostOnly: the token is on a request to the API host, a redirect to
// another host is not followed, and a write with no token makes no request.
func TestTokenGoesToTheAPIHostOnly(t *testing.T) {
	var elsewhere, requests int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere++
		if r.Header.Get("Authorization") != "" {
			t.Error("the token reached another host")
		}
	}))
	defer other.Close()
	var auth string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		auth = r.Header.Get("Authorization")
		if strings.HasSuffix(r.URL.Path, "/9") {
			http.Redirect(w, r, other.URL+"/x", http.StatusFound)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/timeline") {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		_, _ = io.WriteString(w, `{"number":7,"state":"open"}`)
	}))
	defer api.Close()
	c := &Client{HTTP: api.Client(), GitHubAPI: api.URL, Token: func(context.Context) string { return "tok" }}
	if _, err := c.GetIssue(context.Background(), "github.com/acme/app", 7); err != nil || auth != "Bearer tok" {
		t.Fatalf("read: %v auth %q", err, auth)
	}
	_, err := c.GetIssue(context.Background(), "github.com/acme/app", 9)
	if err == nil || elsewhere != 0 {
		t.Errorf("redirect: err %v, other host hit %d times", err, elsewhere)
	}
	before := requests
	none := &Client{HTTP: api.Client(), GitHubAPI: api.URL, Token: func(context.Context) string { return "" }}
	if err := none.CloseIssue(context.Background(), "github.com/acme/app", 7, false); !errors.Is(err, ErrNoToken) || requests != before {
		t.Errorf("write with no token: %v, %d requests", err, requests-before)
	}
	if _, _, err := none.CreateIssue(context.Background(), "github.com/acme/app", NewIssue{Title: "t"}); !errors.Is(err, ErrNoToken) {
		t.Errorf("create with no token: %v", err)
	}
}

func TestPullNumber(t *testing.T) {
	for url, want := range map[string]int{
		"https://github.com/acme/app/pull/12":         12,
		"https://github.com/Acme/App/pull/12/":        12,
		"https://github.com/acme/app2/pull/12":        0,
		"https://github.com/acme/other/pull/12":       0,
		"https://github.com/acme/app/issues/12":       0,
		"https://github.com/acme/app/pull/12/more":    0,
		"https://github.com/acme/app/pull/-1":         0,
		"https://github.com/acme/app/pull/":           0,
		"a note, https://github.com/acme/app/pull/12": 0,
		"": 0,
	} {
		if n, ok := PullNumber("github.com/acme/app", url); ok != (want > 0) || ok && n != want {
			t.Errorf("PullNumber(%q) = %d %v, want %d", url, n, ok, want)
		}
	}
	if _, ok := PullNumber("gitlab.com/acme/app", "https://github.com/acme/app/pull/12"); ok {
		t.Error("a pull request of a GitLab repository")
	}
}
