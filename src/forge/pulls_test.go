package forge

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const onePull = `{"number":7,"url":"https://github.com/o/r/pull/7","state":"MERGED","mergeCommit":{"oid":"aaa"},
"mergedAt":"2026-10-05T10:00:00Z","closedAt":"2026-10-05T10:00:00Z","headRefName":"feat/x\ny","baseRefName":"main","headRefOid":"bbb",
"isDraft":false,"mergeable":"UNKNOWN",
"commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"FAILURE","contexts":{"totalCount":3,"nodes":[
{"name":"build","conclusion":"SUCCESS"},{"name":"test","conclusion":"FAILURE"},{"context":"legacy","state":"ERROR"}]}}}}]},
"latestReviews":{"nodes":[{"id":"R1","author":{"login":"rev"},"state":"APPROVED","commit":{"oid":"bbb"},"submittedAt":"2026-10-05T09:00:00Z"},
{"id":"R2","author":null,"state":"PENDING"}]}}`

// fakeGitHub answers every GraphQL request with answer and keeps the query it was asked.
func fakeGitHub(t *testing.T, status int, header http.Header, answer string, query *string) *Client {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var in struct{ Query string }
		if err := json.Unmarshal(b, &in); err != nil || r.URL.Path != "/graphql" || strings.Contains(in.Query, "mutation") {
			t.Errorf("not a GraphQL query: %s %s", r.URL.Path, b)
		}
		if query != nil {
			*query = in.Query
		}
		for k, v := range header {
			w.Header()[k] = v
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(s.Close)
	return &Client{GitHubAPI: s.URL, GitHubToken: "made-up"}
}

func TestPullStates(t *testing.T) {
	old := strings.NewReplacer(`"number":7`, `"number":2`, "2026-10-05T10", "2020-10-01T10").Replace(onePull)
	var query string
	c := fakeGitHub(t, 200, nil, `{"data":{"repository":{"nameWithOwner":"o/renamed",
		"open":{"nodes":[]},"closed":{"nodes":[`+onePull+`,`+old+`]},"n2":`+old+`,"n9":null}},
		"errors":[{"type":"NOT_FOUND","message":"no","path":["repository","n9"]}]}`, &query)
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	got, err := c.PullStates(t.Context(), "o", "r", true, []int{2, 9}, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"open: pullRequests(states: [OPEN], first: 50", "closed: pullRequests(states: [CLOSED, MERGED]", "n2: pullRequest(number: 2)", "n9: pullRequest(number: 9)", "statusCheckRollup", "latestReviews", "mergeCommit"} {
		if !strings.Contains(query, want) {
			t.Errorf("the query lacks %q: %s", want, query)
		}
	}
	// 2 ended years ago: not in the list, answered because it was named. 9 is no pull request.
	if got.Repo != "o/renamed" || len(got.Listed) != 1 || got.Listed[0] != 7 || len(got.Pulls) != 2 {
		t.Fatalf("%q: listed %v, %d pulls", got.Repo, got.Listed, len(got.Pulls))
	}
	p := got.Pulls[7]
	if p.State != PullMerged || p.MergeCommit != "aaa" || p.Branch != "feat/x y" || p.Base != "main" || p.Head != "bbb" || p.Conflict != nil || p.EndedAt.IsZero() {
		t.Errorf("pull = %+v", p)
	}
	if p.Checks.State != ChecksFailed || p.Checks.Total != 3 || strings.Join(p.Checks.Failed, ",") != "test,legacy" {
		t.Errorf("checks = %+v", p.Checks)
	}
	if len(p.Reviews) != 1 || p.Reviews[0].Person != "rev" || p.Reviews[0].Verdict != ReviewApproved || p.Reviews[0].Commit != "bbb" {
		t.Errorf("reviews = %+v", p.Reviews)
	}
}

// One failed or cancelled check makes GitHub's sum FAILURE while others go on. Running counts
// every check that has no result yet, also past the hundred contexts that are read.
func TestPullStatesChecksStillRunning(t *testing.T) {
	counts := func(runs, statuses string) string {
		return strings.Replace(onePull, `"totalCount":3,`, `"totalCount":150,"checkRunCountsByState":[`+runs+`],"statusContextCountsByState":[`+statuses+`],`, 1)
	}
	for name, tc := range map[string]struct {
		pull string
		want int
	}{
		"runs and statuses": {counts(`{"state":"CANCELLED","count":2},{"state":"FAILURE","count":1},{"state":"SUCCESS","count":20},{"state":"SKIPPED","count":3},{"state":"QUEUED","count":100},{"state":"IN_PROGRESS","count":4},{"state":"WAITING","count":2},{"state":"PENDING","count":1}`, `{"state":"PENDING","count":5},{"state":"EXPECTED","count":1},{"state":"SUCCESS","count":1}`), 113},
		"all done":          {counts(`{"state":"CANCELLED","count":2},{"state":"COMPLETED","count":1},{"state":"STALE","count":1},{"state":"IN_PROGRESS","count":0}`, ``), 0},
		"no counts":         {onePull, 0},
	} {
		var query string
		c := fakeGitHub(t, 200, nil, `{"data":{"repository":{"nameWithOwner":"o/r","n7":`+tc.pull+`}}}`, &query)
		got, err := c.PullStates(t.Context(), "o", "r", false, []int{7}, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if p := got.Pulls[7]; p.Checks.State != ChecksFailed || p.Checks.Running != tc.want {
			t.Errorf("%s: %+v, want %d running", name, p.Checks, tc.want)
		}
		if !strings.Contains(query, "checkRunCountsByState") || !strings.Contains(query, "statusContextCountsByState") {
			t.Errorf("%s: the counts were not asked for", name)
		}
	}
}

func TestPullStatesChecksRefused(t *testing.T) {
	noChecks := strings.Replace(onePull, `"statusCheckRollup":{"state":"FAILURE"`, `"statusCheckRollup":null,"x":{"state":"FAILURE"`, 1)
	c := fakeGitHub(t, 200, nil, `{"data":{"repository":{"nameWithOwner":"o/renamed","n7":`+noChecks+`}},
		"errors":[{"type":"FORBIDDEN","message":"Resource not accessible","path":["repository","n7","commits","nodes",0,"commit","statusCheckRollup"]}]}`, nil)
	got, err := c.PullStates(t.Context(), "o", "r", false, []int{7}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if p := got.Pulls[7]; p.Checks.State != ChecksUnknown || p.State != PullMerged || len(p.Reviews) != 1 {
		t.Errorf("pull = %+v", p)
	}
}

func TestPullStatesFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		header http.Header
		answer string
		want   error
		wait   time.Duration
	}{
		"no repository":       {status: 200, answer: `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","message":"no","path":["repository"]}]}`, want: ErrNotFound},
		"limit in the answer": {status: 200, header: http.Header{"Retry-After": {"90"}}, answer: `{"errors":[{"type":"RATE_LIMITED","message":"slow"}]}`, want: ErrRateLimited, wait: 90 * time.Second},
		"limit as a status":   {status: 429, header: http.Header{"Retry-After": {"120"}}, answer: `{}`, want: ErrRateLimited, wait: 2 * time.Minute},
		"bad token":           {status: 401, answer: `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := fakeGitHub(t, tc.status, tc.header, tc.answer, nil).PullStates(t.Context(), "o", "r", true, nil, time.Now())
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if le := (*LimitError)(nil); tc.wait != 0 && (!errors.As(err, &le) || le.Wait != tc.wait) {
				t.Errorf("err = %#v, want a wait of %s", err, tc.wait)
			}
		})
	}
}

// BenchmarkPullStates is one read of a full answer: 50 open and 50 closed pull requests.
func BenchmarkPullStates(b *testing.B) {
	list := strings.Repeat(onePull+",", PullsListed-1) + onePull
	answer := `{"data":{"repository":{"nameWithOwner":"o/renamed","open":{"nodes":[` + list + `]},"closed":{"nodes":[` + list + `]}}}}`
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, answer) }))
	defer s.Close()
	c := &Client{GitHubAPI: s.URL, GitHubToken: "made-up"}
	now := time.Date(2026, 10, 5, 12, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	b.SetBytes(int64(len(answer)))
	for b.Loop() {
		if _, err := c.PullStates(b.Context(), "o", "r", true, nil, now); err != nil {
			b.Fatal(err)
		}
	}
}
