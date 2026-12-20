package task

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/forge"
	"github.com/inorbithr/ahto/src/git"
)

// machine gives the test a PATH with only a fake gh that prints ghToken, and no token
// variables, so no login of the machine running the tests is read.
func machine(t *testing.T, ghToken string) {
	t.Helper()
	bin := t.TempDir()
	if ghToken != "" {
		// A shell script on Unix; on Windows only a .bat is found by the PATH lookup (PATHEXT).
		name, script := "gh", "#!/bin/sh\ntest \"$1 $2\" = \"auth token\" && echo "+ghToken+"\n"
		if runtime.GOOS == "windows" {
			name, script = "gh.bat", "@echo off\r\nif \"%1 %2\"==\"auth token\" echo "+ghToken+"\r\n"
		}
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil { //nolint:gosec // a test script must be executable
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	for _, v := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST", "GITHUB_SERVER_URL"} {
		t.Setenv(v, "")
	}
}

func loginsOn() git.Settings {
	var g git.Settings
	g.SetDefaults()
	return g
}

// TestTokenSourceOrder: the setting first, the machine's logins (the gh sign-in) as the
// fallback, nothing when neither has one.
func TestTokenSourceOrder(t *testing.T) {
	machine(t, "from-gh")
	t.Setenv("ISSUES_TOKEN", "from-setting")
	set := IssueSettings{Token: adapters.Secret{Env: "ISSUES_TOKEN"}}
	if got := TokenSource(set, loginsOn())(t.Context()); got != "from-setting" {
		t.Errorf("with the setting: %q, want the setting before gh", got)
	}
	if got := TokenSource(IssueSettings{}, loginsOn())(t.Context()); got != "from-gh" {
		t.Errorf("without it: %q, want the gh sign-in", got)
	}
	off := loginsOn()
	off.LocalLogins = false
	if got := TokenSource(IssueSettings{}, off)(t.Context()); got != "" {
		t.Errorf("local_logins off: %q, want none", got)
	}
	machine(t, "")
	if got := TokenSource(IssueSettings{}, loginsOn())(t.Context()); got != "" {
		t.Errorf("no sign-in: %q, want none", got)
	}
	// A setting that points nowhere, or at a missing variable, falls through.
	machine(t, "from-gh")
	if got := TokenSource(IssueSettings{Token: adapters.Secret{Env: "NOT_SET_ANYWHERE"}}, loginsOn())(t.Context()); got != "from-gh" {
		t.Errorf("unset variable: %q, want the fallback", got)
	}
	if err := (Settings{Path: "x", Issues: IssueSettings{Token: adapters.Secret{Env: "A", File: "b"}}}).Validate(); err == nil {
		t.Error("a token that points two places was accepted")
	}
}

// TestTokenNeverLeaks is the canary of RFC 0046 D4: a known token goes through every path of
// the sync (success, 401, 403, 404, a rate limit, a 500, a redirect to another host, a
// transport error, a write with no token) and must not show in any error, the stored
// last_error, an op body, or a log line.
func TestTokenNeverLeaks(t *testing.T) {
	const canary = "ghp_CANARYtoken0123456789"
	machine(t, "")
	t.Setenv("ISSUES_TOKEN", canary)
	var logs bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&logs)
	t.Cleanup(func() { log.Logger = old })

	var elsewhere []string // what a host the API redirects to received
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		elsewhere = append(elsewhere, r.Header.Get("Authorization"))
	}))
	defer other.Close()
	mode := "ok"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "401":
			http.Error(w, "bad credentials "+canary, http.StatusUnauthorized) // a body that echoes the token
		case "403":
			http.Error(w, "forbidden "+canary, http.StatusForbidden)
		case "404":
			http.NotFound(w, r)
		case "429":
			w.Header().Set("Retry-After", "60")
			http.Error(w, canary, http.StatusTooManyRequests)
		case "500":
			http.Error(w, canary, http.StatusInternalServerError)
		case "redirect":
			http.Redirect(w, r, other.URL+"/steal", http.StatusFound)
		default:
			if strings.HasSuffix(r.URL.Path, "/timeline") {
				_, _ = w.Write([]byte(`[]`))
				return
			}
			_, _ = w.Write([]byte(`{"number":7,"state":"open","html_url":"https://github.com/acme/app/issues/7"}`))
		}
	}))
	defer api.Close()

	st := openStore(t)
	k := linked(t, st, taskv1.State_STATE_BACKLOG)
	fc := &forge.Client{HTTP: api.Client(), GitHubAPI: api.URL, Token: TokenSource(IssueSettings{Token: adapters.Secret{Env: "ISSUES_TOKEN"}}, loginsOn())}
	y := syncer(st, fc)
	var seen []string
	for _, m := range []string{"ok", "401", "403", "404", "429", "500", "redirect"} {
		mode = m
		res, err := y.Pass(t.Context(), "")
		if err != nil {
			t.Fatal(err)
		}
		seen = append(seen, res.GetErrors()...)
		seen = append(seen, get(t, st, k.GetId()).GetIssue().GetObserved().GetLastError())
	}
	api.Close() // a transport error
	if res, err := y.Pass(t.Context(), ""); err == nil {
		seen = append(seen, res.GetErrors()...)
	}
	// A write with no token makes no request and says so.
	none := &forge.Client{HTTP: http.DefaultClient, GitHubAPI: "http://127.0.0.1:1", Token: func(context.Context) string { return "" }}
	if err := none.CommentIssue(t.Context(), testRepo, 7, "x"); err == nil || !strings.Contains(err.Error(), "no GitHub token") {
		t.Errorf("a write with no token: %v", err)
	}
	if len(elsewhere) != 0 {
		t.Errorf("the redirect target received %q: the token left the host", elsewhere)
	}
	if got := get(t, st, k.GetId()).GetIssue().GetObserved().GetLastError(); got == "" {
		t.Error("the failures were not recorded in last_error")
	}
	ops, err := st.db.QueryContext(t.Context(), `SELECT CAST(body AS VARCHAR) FROM task_ops`)
	if err != nil {
		t.Fatal(err)
	}
	for ops.Next() {
		var b string
		_ = ops.Scan(&b)
		seen = append(seen, b)
	}
	_ = ops.Close()
	seen = append(seen, logs.String())
	for _, s := range seen {
		if strings.Contains(s, canary) {
			t.Errorf("the token is in %q", s)
		}
	}
}
