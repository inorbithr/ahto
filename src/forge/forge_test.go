package forge

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

// serve answers path -> body; a path missing from routes is a 404.
func serve(t *testing.T, routes map[string]string, seen *[]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.EscapedPath()
		if q := r.URL.RawQuery; q != "" {
			key += "?" + q
		}
		if seen != nil {
			*seen = append(*seen, key+" auth="+r.Header.Get("Authorization"))
		}
		body, ok := routes[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if strings.Contains(key, "page2") {
			_, _ = w.Write([]byte(body))
			return
		}
		if next, ok := routes["next:"+key]; ok {
			w.Header().Set("Link", `<http://`+r.Host+next+`>; rel="next", <http://x/last>; rel="last"`)
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestGitHubPull(t *testing.T) {
	const base = "/repos/o/r"
	var seen []string
	srv := serve(t, map[string]string{
		base + "/commits/" + sha + "/pulls": `[{"number":7,"html_url":"https://github.com/o/r/pull/7","title":"Add x",
			"state":"closed","merged_at":"2026-11-01T10:00:00Z","merge_commit_sha":"` + sha + `",
			"user":{"login":"ann","email":"ann@example.com"},"body":"why","created_at":"2026-10-30T09:00:00Z","base":{"repo":{"private":false}}}]`,
		base + "/pulls/7/reviews?per_page=100": `[{"user":{"login":"bob"},"state":"COMMENTED","body":"","submitted_at":"2026-10-31T09:00:00Z"},
			{"user":{"login":"bob"},"state":"APPROVED","body":"lgtm","submitted_at":"2026-10-31T10:00:00Z"},
			{"user":{"login":"cy"},"state":"CHANGES_REQUESTED","body":"","submitted_at":"2026-10-31T11:00:00Z"}]`,
		"next:" + base + "/pulls/7/reviews?per_page=100": base + "/pulls/7/reviews?per_page=100&page2",
		base + "/pulls/7/reviews?per_page=100&page2":     `[{"user":{"login":"dee"},"state":"COMMENTED","body":"","submitted_at":"2026-10-31T12:00:00Z"}]`,
		base + "/issues/7/comments?per_page=100":         `[{"user":{"login":"cy"},"body":"ping","created_at":"2026-10-30T12:00:00Z"}]`,
		base + "/pulls/7/comments?per_page=100": `[{"user":{"login":"cy"},"body":"nit","created_at":"2026-10-31T08:00:00Z","path":"a.go","line":null,"original_line":4,"side":"LEFT"},
			{"user":{"login":"bob"},"body":"ok","created_at":"2026-10-31T08:30:00Z","path":"b.go","line":9,"side":"RIGHT"}]`,
	}, &seen)
	c := &Client{HTTP: srv.Client(), GitHubAPI: srv.URL, GitHubToken: "tok"}
	got, err := c.Find(t.Context(), "github.com/o/r", sha, "Add x (#7)\n\nbody")
	if err != nil || got == nil {
		t.Fatalf("Find: %v %v", got, err)
	}
	if got.Kind != "github_pr" || got.Number != 7 || got.State != "merged" || got.Author != "ann" || got.Title != "Add x" {
		t.Errorf("review %+v", got)
	}
	want := []Reviewer{{"bob", "approved"}, {"cy", "changes_requested"}, {"dee", "commented"}}
	if len(got.Reviewers) != len(want) {
		t.Fatalf("reviewers %+v", got.Reviewers)
	}
	for i := range want {
		if got.Reviewers[i] != want[i] {
			t.Errorf("reviewer %d = %+v, want %+v", i, got.Reviewers[i], want[i])
		}
	}
	var bodies []string
	for _, m := range got.Messages {
		bodies = append(bodies, m.Author+":"+m.Body)
	}
	if strings.Join(bodies, ",") != "ann:why,cy:ping,bob:lgtm" {
		t.Errorf("messages %v", bodies)
	}
	if len(got.Comments) != 2 || got.Comments[0] != (Comment{Author: "cy", Time: got.Comments[0].Time, Path: "a.go", Line: 4, Side: "old", Body: "nit"}) ||
		got.Comments[1].Side != "new" || got.Comments[1].Line != 9 {
		t.Errorf("comments %+v", got.Comments)
	}
	if !strings.HasSuffix(seen[0], "auth=Bearer tok") {
		t.Errorf("token not sent: %v", seen[0])
	}
}

func TestGitHubFallbacks(t *testing.T) {
	const base = "/repos/o/r"
	srv := serve(t, map[string]string{
		base + "/commits/" + sha + "/pulls":      `[]`,
		base + "/pulls/9":                        `{"number":9,"title":"t","state":"closed","merged_at":"2026-11-01T10:00:00Z","base":{"repo":{"private":false}}}`,
		base + "/pulls/9/reviews?per_page=100":   `[]`,
		base + "/issues/9/comments?per_page=100": `[]`,
		base + "/pulls/9/comments?per_page=100":  `[]`,
		base + "/pulls/8":                        `{"number":8,"state":"closed","merged_at":null,"base":{"repo":{"private":false}}}`,
	}, nil)
	c := &Client{HTTP: srv.Client(), GitHubAPI: srv.URL, GitHubToken: "x"}
	if got, err := c.Find(t.Context(), "github.com/o/r", sha, "Fix y (#9)"); err != nil || got == nil || got.Number != 9 || got.State != "merged" {
		t.Errorf("subject ref: %+v %v", got, err)
	}
	for _, msg := range []string{"Fix y (#8)", "no ref", "Fix y (#404)"} {
		if got, err := c.Find(t.Context(), "github.com/o/r", sha, msg); err != nil || got != nil {
			t.Errorf("%q: want none, got %+v %v", msg, got, err)
		}
	}
	if got, err := c.Find(t.Context(), "gitlab.com/o/r", sha, "x (#9)"); err != nil || got != nil {
		t.Errorf("other host: %+v %v", got, err)
	}
}

func TestGitHubPrivateAndRateLimit(t *testing.T) {
	srv := serve(t, map[string]string{
		"/repos/o/p/commits/" + sha + "/pulls": `[{"number":1,"merge_commit_sha":"` + sha + `","merged_at":"2026-11-01T10:00:00Z","base":{"repo":{"private":true}}}]`,
	}, nil)
	c := &Client{HTTP: srv.Client(), GitHubAPI: srv.URL, GitHubToken: "x"}
	if got, err := c.Find(t.Context(), "github.com/o/p", sha, ""); err != nil || got != nil {
		t.Errorf("private: %+v %v", got, err)
	}
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-RateLimit-Remaining", "0")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer limited.Close()
	c = &Client{HTTP: limited.Client(), GitHubAPI: limited.URL, GitHubToken: "x"}
	if _, err := c.Find(t.Context(), "github.com/o/r", sha, ""); !errors.Is(err, ErrRateLimited) {
		t.Errorf("rate limit: %v", err)
	}
}

func TestGerritChange(t *testing.T) {
	const id = "/changes/go~712345"
	srv := serve(t, map[string]string{
		id + "/detail": `)]}'
{"subject":"cmd/go: x","status":"MERGED","owner":{"name":"Ann","email":"ann@example.com"},
 "labels":{"Code-Review":{"all":[{"name":"Bob","value":2},{"name":"Cy","value":0}]},"Auto-Submit":{"all":[{"name":"Ann","value":1}]},
  "LUCI-TryBot-Result":{"all":[{"_account_id":7,"name":"ci@bots.example","value":1,"tags":["SERVICE_USER"]}]}},
 "messages":[{"author":{"name":"Bob"},"date":"2026-11-02 10:00:00.000000000","message":"Patch Set 1: Code-Review+2"},
  {"author":{"_account_id":7,"name":"ci@bots.example","display_name":"CI Bot"},"date":"2026-11-02 11:00:00.000000000",
   "message":"Patch Set 1:\n\nDry run.\n\nBot data: {\"action\":\"start\"}"},
  {"author":{"_account_id":8,"name":"Robot"},"date":"2026-11-02 12:00:00.000000000",
   "message":"Patch Set 1: -Commit-Queue\n\n(Performed by <GERRIT_ACCOUNT_7> on behalf of <GERRIT_ACCOUNT_8>)\n(seen by <GERRIT_ACCOUNT_99>)"},
  {"author":{"name":"Ann"},"date":"2026-11-01 09:00:00.000000000","message":"Uploaded patch set 1."}]}`,
		id + "/comments": `)]}'
{"src/a.go":[{"author":{"name":"Bob"},"line":12,"side":"PARENT","message":"why?","updated":"2026-11-01 11:00:00.000000000"},
  {"author":{"name":"Cy"},"line":3,"message":"ok","updated":"2026-11-01 12:00:00.000000000"}],
 "/PATCHSET_LEVEL":[{"author":{"name":"Cy"},"message":"overall fine","updated":"2026-11-01 13:00:00.000000000"}]}`,
	}, nil)
	c := &Client{HTTP: srv.Client(), GerritBase: func(host string) string {
		if host != "go-review.googlesource.com" {
			t.Errorf("host %q", host)
		}
		return srv.URL
	}}
	msg := "cmd/go: x\n\nChange-Id: I1\nReviewed-on: https://go-review.googlesource.com/c/go/+/712345\nReviewed-by: Bob\n"
	got, err := c.Find(t.Context(), "github.com/golang/go", sha, msg)
	if err != nil || got == nil {
		t.Fatalf("Find: %v %v", got, err)
	}
	if got.Kind != "gerrit_change" || got.Number != 712345 || got.State != "merged" || got.Author != "Ann" ||
		got.URL != "https://go-review.googlesource.com/c/go/+/712345" {
		t.Errorf("review %+v", got)
	}
	if len(got.Reviewers) != 3 || got.Reviewers[0] != (Reviewer{"Ann", "Auto-Submit+1"}) || got.Reviewers[1] != (Reviewer{"Bob", "Code-Review+2"}) ||
		got.Reviewers[2] != (Reviewer{"CI Bot", "LUCI-TryBot-Result+1"}) {
		t.Errorf("reviewers %+v", got.Reviewers)
	}
	// A service account's email is never a name; placeholders become names; bot data
	// lines and lines naming unknown accounts go.
	bodies := map[string]string{}
	for _, m := range got.Messages {
		bodies[m.Author] = m.Body
	}
	if bodies["CI Bot"] != "Patch Set 1:\n\nDry run." ||
		bodies["Robot"] != "Patch Set 1: -Commit-Queue\n\n(Performed by CI Bot on behalf of Robot)" {
		t.Errorf("bodies %q", bodies)
	}
	var order []string
	for _, m := range got.Messages {
		order = append(order, m.Author)
	}
	if strings.Join(order, ",") != "Ann,Cy,Bob,CI Bot,Robot" {
		t.Errorf("message order %v", order)
	}
	if len(got.Comments) != 2 || got.Comments[0].Side != "old" || got.Comments[0].Line != 12 || got.Comments[1].Side != "new" {
		t.Errorf("comments %+v", got.Comments)
	}
	// A trailer naming any other host is not followed.
	if got, err := c.Find(t.Context(), "example.com/x", sha, "Reviewed-on: https://evil.example/c/go/+/1"); err != nil || got != nil {
		t.Errorf("other host: %+v %v", got, err)
	}
}

func TestNextLink(t *testing.T) {
	if got := nextLink(`<https://a/x?page=2>; rel="next", <https://a/x?page=5>; rel="last"`); got != "https://a/x?page=2" {
		t.Errorf("next %q", got)
	}
	if got := nextLink(`<https://a/x?page=1>; rel="prev"`); got != "" {
		t.Errorf("no next %q", got)
	}
}

// TestClipRune: a body cut at 64 KiB ends on a rune boundary, so a message never carries
// invalid UTF-8.
func TestClipRune(t *testing.T) {
	body := strings.Repeat("a", 64<<10-1) + "é" + "tail"
	got := clip(body)
	if !utf8.ValidString(got) || len(got) > 64<<10+len("...") {
		t.Errorf("clip gave %d bytes, valid UTF-8 %v", len(got), utf8.ValidString(got))
	}
	if clip("short") != "short" {
		t.Error("a short body changed")
	}
}

// TestStatusErrorCarriesTheCode: a 401 and a 500 are told apart by Code, with the text as before.
func TestStatusErrorCarriesTheCode(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		_, err := GetJSON(context.Background(), srv.Client(), srv.URL+"/user", "tok", nil)
		srv.Close()
		se, ok := errors.AsType[*StatusError](err)
		if !ok || se.Code != code || !strings.Contains(err.Error(), strconv.Itoa(code)) || strings.Contains(err.Error(), "Bearer") {
			t.Errorf("status %d: err = %v", code, err)
		}
	}
}
