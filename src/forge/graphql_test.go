package forge

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

// fakeGraphQL answers commit author queries from accounts: a login, "" for a commit whose
// author has no account (user null); an oid it does not hold is an unknown commit (object
// null). It counts the queries in calls.
func fakeGraphQL(t *testing.T, accounts map[string]string, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	alias := regexp.MustCompile(`(c\d+): object\(oid: "([0-9a-f]+)"\)`)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		var q struct {
			Query     string            `json:"query"`
			Variables map[string]string `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if q.Variables["owner"] != "o" || q.Variables["name"] != "r" {
			_, _ = fmt.Fprint(w, `{"data":{"repository":null},"errors":[{"type":"NOT_FOUND","message":"no repo"}]}`)
			return
		}
		repo := map[string]any{}
		for _, m := range alias.FindAllStringSubmatch(q.Query, -1) {
			login, ok := accounts[m[2]]
			switch {
			case !ok:
				repo[m[1]] = nil
			case login == "":
				repo[m[1]] = map[string]any{"author": map[string]any{"user": nil}}
			default:
				repo[m[1]] = map[string]any{"author": map[string]any{"user": map[string]string{"login": login}}}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"repository": repo}})
	}))
}

func oid(i int) string { return fmt.Sprintf("%040x", i+1) }

// CommitLogins asks 100 commits per query and reads a login, no account and an unknown
// commit apart; it needs a token, and a repository GitHub does not have is ErrNotFound.
func TestCommitLogins(t *testing.T) {
	accounts := map[string]string{oid(0): "niko", oid(1): ""}
	oids := []string{oid(0), oid(1), oid(2)}
	for i := 3; i < 230; i++ {
		accounts[oid(i)] = fmt.Sprintf("u%d", i)
		oids = append(oids, oid(i))
	}
	var calls atomic.Int32
	srv := fakeGraphQL(t, accounts, &calls)
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), GitHubAPI: srv.URL, GitHubToken: "tok"}

	got, err := c.CommitLogins(t.Context(), "github.com/o/r", oids)
	if err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 3 {
		t.Errorf("%d queries for %d commits, want 3", n, len(oids))
	}
	if len(got) != len(oids)-1 {
		t.Errorf("%d answers, want %d", len(got), len(oids)-1)
	}
	if l, ok := got[oid(0)]; !ok || l != "niko" {
		t.Errorf("linked commit: %q %v", l, ok)
	}
	if l, ok := got[oid(1)]; !ok || l != "" {
		t.Errorf("unlinked commit: %q %v", l, ok)
	}
	if _, ok := got[oid(2)]; ok {
		t.Errorf("an unknown commit has an answer")
	}
	if got[oid(229)] != "u229" {
		t.Errorf("last batch: %q", got[oid(229)])
	}

	if got, err := c.CommitLogins(t.Context(), "gitlab.com/o/r", oids); got != nil || err != nil {
		t.Errorf("not GitHub: %v %v", got, err)
	}
	if _, err := c.CommitLogins(t.Context(), "github.com/o/gone", oids[:1]); !errors.Is(err, ErrNotFound) {
		t.Errorf("no repository: %v", err)
	}
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	none := &Client{HTTP: srv.Client(), GitHubAPI: srv.URL}
	if none.HasToken() {
		t.Error("HasToken with no token")
	}
	if _, err := none.CommitLogins(t.Context(), "github.com/o/r", oids); !errors.Is(err, ErrNoToken) {
		t.Errorf("no token: %v", err)
	}
	if _, err := c.CommitLogins(t.Context(), "github.com/o/r", []string{"zz"}); err == nil || !strings.Contains(err.Error(), "not a commit id") {
		t.Errorf("bad oid: %v", err)
	}
}

// A rate-limited answer is ErrRateLimited, and the answers of earlier batches are kept.
func TestCommitLoginsRateLimited(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			repo := map[string]any{}
			for i := range loginBatch {
				repo[fmt.Sprintf("c%d", i)] = map[string]any{"author": map[string]any{"user": map[string]string{"login": "a"}}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"repository": repo}})
			return
		}
		_, _ = fmt.Fprint(w, `{"data":null,"errors":[{"type":"RATE_LIMITED","message":"slow down"}]}`)
	}))
	defer srv.Close()
	c := &Client{HTTP: srv.Client(), GitHubAPI: srv.URL, GitHubToken: "tok"}
	oids := make([]string, loginBatch+1)
	for i := range oids {
		oids[i] = oid(i)
	}
	got, err := c.CommitLogins(t.Context(), "github.com/o/r", oids)
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("err %v", err)
	}
	if len(got) != loginBatch {
		t.Errorf("kept %d answers, want %d", len(got), loginBatch)
	}
}
