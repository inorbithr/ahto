package source

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	sourcev1 "github.com/inorbithr/ahto/sdk/go/ahto/source/v1"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/git/gittest"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/query"
)

// TestListAuthorsGitHubLogins proves the crawl's login step end to end against a fake
// GitHub GraphQL API: ResolveLogins asks one commit per author email (a noreply address
// is not asked), author_logins keeps the answers, and ListAuthors gives the login of an
// author whose email is not a noreply address, and Unlinked for one GitHub links to no
// account. A second run asks nothing.
func TestListAuthorsGitHubLogins(t *testing.T) {
	t.Parallel()
	w := gittest.Init(t)
	for i, author := range []string{"Ann <ann@example.com>", "Ann <ann@example.com>", "Bo <bo@example.com>", "Octo <1+octo@users.noreply.github.com>"} {
		if err := os.WriteFile(filepath.Join(w, "a.txt"), []byte(strings.Repeat("x", i+1)), 0o600); err != nil {
			t.Fatal(err)
		}
		gittest.Git(t, w, "add", "a.txt")
		gittest.Git(t, w, "commit", "-q", "-m", "change", "--author", author)
	}
	gittest.Git(t, w, "tag", "v1")
	logins := map[string]string{"ann@example.com": "ann-gh", "bo@example.com": ""}
	emailOf := map[string]string{}
	for line := range strings.SplitSeq(gittest.Git(t, w, "log", "--format=%H %ae"), "\n") {
		if oid, email, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			emailOf[oid] = email
		}
	}

	var asked []string
	alias := regexp.MustCompile(`(c\d+): object\(oid: "([0-9a-f]+)"\)`)
	gh := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		var q struct{ Query string }
		if r.Header.Get("Authorization") != "Bearer tok" || json.NewDecoder(r.Body).Decode(&q) != nil {
			http.Error(rw, "bad request", http.StatusBadRequest)
			return
		}
		repo := map[string]any{}
		for _, m := range alias.FindAllStringSubmatch(q.Query, -1) {
			email := emailOf[m[2]]
			asked = append(asked, email)
			var user any
			if l := logins[email]; l != "" {
				user = map[string]string{"login": l}
			}
			repo[m[1]] = map[string]any{"author": map[string]any{"user": user}}
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"data": map[string]any{"repository": repo}})
	}))
	defer gh.Close()
	c := &forge.Client{HTTP: gh.Client(), GitHubAPI: gh.URL, GitHubToken: "tok"}
	// The fixture is a local path; the fake API stands for its GitHub repository.
	ask := func(ctx context.Context, _ string, oids []string) (map[string]string, error) {
		return c.CommitLogins(ctx, "github.com/o/r", oids)
	}

	var s lake.Settings
	s.SetDefaults()
	s.Dir = filepath.Join(t.TempDir(), "lake")
	crawlInto(t, s, w, false)
	resolve := func() []query.Resolved {
		l, err := lake.Open(t.Context(), s, lake.Write)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		res, err := query.ResolveLogins(t.Context(), l, ask)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if res := resolve(); len(res) != 1 || res[0].Asked != 2 || res[0].Linked != 1 || res[0].Unlinked != 1 {
		t.Errorf("first run: %+v", res)
	}
	if strings.Join(asked, ",") != "ann@example.com,bo@example.com" {
		t.Errorf("asked about %q", asked)
	}
	if res := resolve(); len(res) != 0 || len(asked) != 2 {
		t.Errorf("second run asked again: %+v %q", res, asked)
	}

	f := serveSettings(t, w, s)
	var got sourcev1.ListAuthorsResponse
	f.rest(t, "/v1/source/authors", url.Values{"commit": {gittest.Git(t, w, "rev-parse", "HEAD")}}, &got)
	byName := map[string]*sourcev1.Profile{}
	for _, a := range got.GetAuthors() {
		byName[a.GetName()] = a.GetProfile()
	}
	if p := byName["Ann"]; p.GetLogin() != "ann-gh" || p.GetUrl() != "https://github.com/ann-gh" || p.GetUnlinked() {
		t.Errorf("Ann: %v", p)
	}
	if p := byName["Bo"]; p.GetLogin() != "" || !p.GetUnlinked() {
		t.Errorf("Bo: %v", p)
	}
	if p := byName["Octo"]; p.GetLogin() != "octo" || p.GetUnlinked() {
		t.Errorf("Octo: %v", p)
	}
}
