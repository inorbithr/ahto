package git

import (
	"errors"
	"net/http"
	"net/http/cgi" //nolint:gosec // a test server on loopback; httpoxy is fixed since Go 1.6.3
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/git/gittest"
)

const (
	goodToken = "good-token-7f3a" //nolint:gosec // a test token
	badToken  = "bad-token-91c2"  //nolint:gosec // a test token
)

// authServer serves the bare repository root over git's smart http protocol, behind
// basic auth that takes goodToken with any user name. tries counts each password sent.
type authServer struct {
	url, host string
	mu        sync.Mutex
	tries     map[string]int
	users     []string
}

func (a *authServer) count(pw string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.tries[pw]
}

// lastUser is the user name of the last request that sent a login. git may still be
// talking to the server when a call returns, so it reads under the lock.
func (a *authServer) lastUser() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.users) == 0 {
		return ""
	}
	return a.users[len(a.users)-1]
}

func newAuthServer(t *testing.T) *authServer {
	t.Helper()
	gittest.RequireGit(t)
	if runtime.GOOS == "windows" {
		t.Skip("the login helper needs a POSIX shell")
	}
	work := gittest.Init(t)
	gittest.Commit(t, work, "a.txt", "one\n", "one")
	root := t.TempDir()
	gittest.Git(t, "", "clone", "--bare", "--quiet", work, filepath.Join(root, "repo.git"))
	execPath, err := exec.CommandContext(t.Context(), "git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	backend := &cgi.Handler{
		Path: filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"},
	}
	a := &authServer{tries: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pw, ok := r.BasicAuth()
		if ok {
			a.mu.Lock()
			a.tries[pw]++
			a.users = append(a.users, user)
			a.mu.Unlock()
		}
		if !ok || pw != goodToken {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	a.url = srv.URL + "/repo.git"
	a.host = strings.TrimPrefix(srv.URL, "http://")
	return a
}

// isolateUser gives the test its own home, git config and PATH (git, and the programs
// in extra), so no login on the machine running the tests is ever read.
func isolateUser(t *testing.T, extra map[string]string) string {
	t.Helper()
	home := t.TempDir()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	bin := t.TempDir()
	if err := os.Symlink(gitBin, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	for name, script := range extra {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil { //nolint:gosec // a test script must be executable
			t.Fatal(err)
		}
	}
	global := filepath.Join(home, ".gitconfig")
	if err := os.WriteFile(global, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("PATH", bin)
	for _, v := range []string{"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITLAB_TOKEN", "CI_JOB_TOKEN", "GH_HOST", "GITLAB_HOST", "GITHUB_SERVER_URL", "CI_SERVER_HOST", "CI_SERVER_FQDN"} {
		t.Setenv(v, "")
	}
	return home
}

// userGit runs git with the test user's config (not gittest's).
func userGit(t *testing.T, stdin string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // the test gives the arguments
	cmd.Stdin = strings.NewReader(stdin)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func loginSettings() Settings {
	var s Settings
	s.SetDefaults()
	s.AllowHTTP = true
	return s
}

func lsRemote(t *testing.T, s Settings, raw string) (*Runner, error) {
	t.Helper()
	n, err := NormalizeURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewRunner(s, Target{Scheme: n.Scheme, Host: n.Host, Path: n.Path, User: n.User})
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.LsRemote(t.Context(), n.FetchURL, []string{"HEAD"})
	return r, err
}

func TestLogin(t *testing.T) {
	t.Run("none found", func(t *testing.T) {
		a := newAuthServer(t)
		isolateUser(t, nil)
		_, err := lsRemote(t, loginSettings(), a.url)
		le, ok := errors.AsType[*LoginError](err)
		if !ok {
			t.Fatalf("err = %v, want a *LoginError", err)
		}
		msg := le.Error()
		for _, want := range []string{"needs a login", "lake.git.credentials: none set", "no credential helper", "gh: not installed", "ahto login --with-token"} {
			if !strings.Contains(msg, want) {
				t.Errorf("the error does not say %q:\n%s", want, msg)
			}
		}
		if ExitCode(err) <= 0 {
			t.Errorf("a LoginError unwraps to git's error, exit code %d", ExitCode(err))
		}
	})

	t.Run("config", func(t *testing.T) {
		a := newAuthServer(t)
		isolateUser(t, nil)
		t.Setenv("TEST_GIT_TOKEN", goodToken)
		s := loginSettings()
		s.Credentials = []Credential{
			{Host: "elsewhere.example", Password: adapters.Secret{Env: "TEST_GIT_TOKEN"}},
			{Host: a.host, Path: "/repo.git", Password: adapters.Secret{Env: "TEST_GIT_TOKEN"}},
		}
		r, err := lsRemote(t, s, a.url)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.LoginSource(); got != "lake.git.credentials[1]" {
			t.Errorf("source = %q", got)
		}
		if a.lastUser() != DefaultUsername {
			t.Errorf("user = %q, want %q", a.lastUser(), DefaultUsername)
		}
		// The login is kept: a second call sends it without asking again.
		if _, err := r.LsRemote(t.Context(), a.url, []string{"HEAD"}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("refused then helper", func(t *testing.T) {
		a := newAuthServer(t)
		home := isolateUser(t, nil)
		t.Setenv("TEST_GIT_TOKEN", badToken)
		userGit(t, "", "config", "--global", "credential.helper", "store")
		if err := os.WriteFile(filepath.Join(home, ".git-credentials"), []byte("http://me:"+goodToken+"@"+a.host+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := loginSettings()
		s.Credentials = []Credential{{Host: a.host, Username: "me", Password: adapters.Secret{Env: "TEST_GIT_TOKEN"}}}
		r, err := lsRemote(t, s, a.url)
		if err != nil {
			t.Fatal(err)
		}
		if got := r.LoginSource(); got != "git credential helper" {
			t.Errorf("source = %q", got)
		}
		if _, err := r.LsRemote(t.Context(), a.url, []string{"HEAD"}); err != nil {
			t.Fatal(err)
		}
		if n := a.count(badToken); n != 1 {
			t.Errorf("the refused token was sent %d times, want 1", n)
		}
	})

	t.Run("url", func(t *testing.T) {
		a := newAuthServer(t)
		isolateUser(t, nil)
		r, err := lsRemote(t, loginSettings(), strings.Replace(a.url, "http://", "http://bot:"+goodToken+"@", 1))
		if err != nil {
			t.Fatal(err)
		}
		if r.LoginSource() != "the URL" || a.lastUser() != "bot" {
			t.Errorf("source %q, user %q", r.LoginSource(), a.lastUser())
		}
	})

	t.Run("gh", func(t *testing.T) {
		a := newAuthServer(t)
		isolateUser(t, map[string]string{"gh": `test "$1 $2" = "auth token" && echo ` + goodToken})
		r, err := lsRemote(t, loginSettings(), a.url)
		if err != nil {
			t.Fatal(err)
		}
		if r.LoginSource() != "gh" {
			t.Errorf("source = %q", r.LoginSource())
		}
	})

	t.Run("every one refused", func(t *testing.T) {
		a := newAuthServer(t)
		isolateUser(t, map[string]string{"gh": "echo " + badToken})
		t.Setenv("TEST_GIT_TOKEN", badToken+"-2")
		s := loginSettings()
		s.Credentials = []Credential{{Host: a.host, Password: adapters.Secret{Env: "TEST_GIT_TOKEN"}}}
		_, err := lsRemote(t, s, a.url)
		le, ok := errors.AsType[*LoginError](err)
		if !ok {
			t.Fatalf("err = %v, want a *LoginError", err)
		}
		if got := strings.Join(le.Refused(), ","); got != "lake.git.credentials[0],gh" {
			t.Errorf("refused = %q", got)
		}
		if msg := err.Error(); strings.Contains(msg, badToken) || !strings.Contains(msg, "refused the login from lake.git.credentials[0] and gh") {
			t.Errorf("the error leaks a token or does not say who was refused:\n%s", msg)
		}
	})

	t.Run("local logins off", func(t *testing.T) {
		a := newAuthServer(t)
		isolateUser(t, map[string]string{"gh": "echo " + goodToken})
		s := loginSettings()
		s.LocalLogins = false
		_, err := lsRemote(t, s, a.url)
		if le, ok := errors.AsType[*LoginError](err); !ok || !strings.Contains(le.Error(), "local_logins: false") {
			t.Fatalf("err = %v, want a LoginError that says local logins are off", err)
		}
	})

	t.Run("store", func(t *testing.T) {
		a := newAuthServer(t)
		isolateUser(t, nil)
		tg := Target{Scheme: "http", Host: a.host}
		if err := StoreLogin(t.Context(), loginSettings(), tg, Login{Password: goodToken}); err == nil || !strings.Contains(err.Error(), "no credential helper") {
			t.Fatalf("StoreLogin without a helper: %v", err)
		}
		userGit(t, "", "config", "--global", "credential.helper", "store")
		if err := StoreLogin(t.Context(), loginSettings(), tg, Login{Password: goodToken}); err != nil {
			t.Fatal(err)
		}
		r, err := lsRemote(t, loginSettings(), a.url)
		if err != nil {
			t.Fatal(err)
		}
		if r.LoginSource() != "git credential helper" || a.lastUser() != DefaultUsername {
			t.Errorf("source %q, user %q", r.LoginSource(), a.lastUser())
		}
	})

	t.Run("public", func(t *testing.T) {
		a := newAuthServer(t)
		isolateUser(t, map[string]string{"gh": "echo " + goodToken})
		r, err := NewRunner(loginSettings(), Target{Scheme: "http", Host: a.host, Path: "/repo.git"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.Run(t.Context(), "", nil, "version"); err != nil || r.LoginSource() != "" {
			t.Fatalf("a call that needs no login found one: %v %q", err, r.LoginSource())
		}
	})
}

func TestLoginEnv(t *testing.T) {
	isolateUser(t, nil)
	t.Setenv("GH_TOKEN", "gh-tok")
	t.Setenv("GITLAB_TOKEN", "gl-tok")
	t.Setenv("GITLAB_HOST", "https://gitlab.example.com/")
	t.Setenv("CI_JOB_TOKEN", "job-tok")
	t.Setenv("CI_SERVER_HOST", "gitlab.example.com")
	s := loginSettings()
	got := func(host string) []string {
		var out []string
		for f := range s.Logins(t.Context(), Target{Scheme: "https", Host: host, Path: "/a/b.git"}) {
			if f.Login != nil {
				out = append(out, f.Source+"="+f.Login.Username)
			}
		}
		return out
	}
	for host, want := range map[string]string{
		"github.com":         "GH_TOKEN=x-access-token",
		"acme.ghe.com":       "GH_TOKEN=x-access-token",
		"gitlab.example.com": "GITLAB_TOKEN=oauth2,CI_JOB_TOKEN=gitlab-ci-token",
		"git.example.org":    "",
	} {
		if g := strings.Join(got(host), ","); g != want {
			t.Errorf("%s: %q, want %q", host, g, want)
		}
	}
}

func TestNeedsLogin(t *testing.T) {
	for stderr, want := range map[string]bool{
		"fatal: could not read Username for 'https://github.com': terminal prompts disabled":                true,
		"remote: HTTP Basic: Access denied\nfatal: Authentication failed for 'https://gitlab.com/a/b.git/'": true,
		"remote: Repository not found.\nfatal: repository 'https://github.com/a/b.git/' not found":          true,
		"fatal: unable to access 'https://x/': Could not resolve host: x":                                   false,
	} {
		if got := NeedsLogin(&Error{Stderr: stderr}); got != want {
			t.Errorf("%q: %v, want %v", stderr, got, want)
		}
	}
	if NeedsLogin(errors.New("authentication failed")) {
		t.Error("only a git error can need a login")
	}
}

func TestLoginNeverPrintsTheSecret(t *testing.T) {
	l := Login{Username: "u", Password: "s3cret", Source: "GH_TOKEN"}
	for _, s := range []string{l.String(), l.GoString()} {
		if strings.Contains(s, "s3cret") {
			t.Errorf("%q holds the password", s)
		}
	}
}

// TestSettingsToken: Token is the first login of Logins for a host, as a bare token: a
// lake.git.credentials entry first, then the machine's logins, gh among them; with
// local_logins off only the configured entries.
func TestSettingsToken(t *testing.T) {
	isolateUser(t, map[string]string{"gh": `test "$1 $2" = "auth token" && echo gh-token`})
	s := loginSettings()
	if tok, src := s.Token(t.Context(), "github.com"); tok != "gh-token" || src != "gh" {
		t.Errorf("gh sign-in = %q from %q", tok, src)
	}
	t.Setenv("GH_TOKEN", "env-token")
	if tok, src := s.Token(t.Context(), "github.com"); tok != "env-token" || src != "GH_TOKEN" {
		t.Errorf("env = %q from %q, want it before gh", tok, src)
	}
	t.Setenv("CONFIGURED", "cfg-token")
	s.Credentials = []Credential{{Host: "github.com", Password: adapters.Secret{Env: "CONFIGURED"}}}
	if tok, src := s.Token(t.Context(), "github.com"); tok != "cfg-token" || src != "lake.git.credentials[0]" {
		t.Errorf("configured = %q from %q, want it before the machine's logins", tok, src)
	}
	s.LocalLogins = false
	s.Credentials = nil
	if tok, _ := s.Token(t.Context(), "github.com"); tok != "" {
		t.Errorf("local_logins off still found %q", tok)
	}
}

// A remote URL's user name is attacker text (a stored user name such as "me" is a guess away): one with a newline must not add a line to
// what fromHelper writes to `git credential fill` (a second host= line made the helper
// answer for another host, and ahto then sent that login to this URL's host).
func TestHelperInputHoldsNoInjectedLine(t *testing.T) {
	home := isolateUser(t, nil)
	userGit(t, "", "config", "--global", "credential.helper", "store")
	if err := os.WriteFile(filepath.Join(home, ".git-credentials"), []byte("https://me:"+goodToken+"@github.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The same helper answers a plain github.com target: the setup is live.
	if f := fromHelper(t.Context(), loginSettings(), Target{Scheme: "https", Host: "github.com", Path: "/a/b"}); len(f) != 1 || f[0].Login == nil {
		t.Fatalf("the helper does not answer for github.com: %+v", f)
	}
	if _, err := NormalizeURL("https://a%0Ahost=github.com@evil.example/x/y"); err == nil {
		t.Errorf("a URL whose user name holds a newline was taken")
	}
	// Not through NormalizeURL: a Target built by hand with the same user name.
	evil := Target{Scheme: "https", Host: "evil.example", Path: "/x/y", User: url.User("me\nhost=github.com")}
	for _, f := range fromHelper(t.Context(), loginSettings(), evil) {
		if f.Login != nil {
			t.Errorf("a login for github.com came out for evil.example: source %q", f.Source)
		}
	}
}

// Every field credentialInput writes refuses a control character, and a normal login
// is written as one line per field.
func TestCredentialInputRefusesControlInEveryField(t *testing.T) {
	good := Target{Scheme: "https", Host: "github.com", Path: "/a/b"}
	in, err := credentialInput(good, "me", "tok")
	if err != nil || in != "protocol=https\nhost=github.com\npath=a/b\nusername=me\npassword=tok\n\n" {
		t.Fatalf("a normal login: %q, %v", in, err)
	}
	const bad = "x\nhost=other"
	for _, c := range []struct {
		field string
		build func() (Target, string, string)
	}{
		{"protocol", func() (Target, string, string) { g := good; g.Scheme = bad; return g, "me", "tok" }},
		{"host", func() (Target, string, string) { g := good; g.Host = bad; return g, "me", "tok" }},
		{"path", func() (Target, string, string) { g := good; g.Path = "/" + bad; return g, "me", "tok" }},
		{"user name", func() (Target, string, string) { return good, bad, "tok" }},
		{"token", func() (Target, string, string) { return good, "me", bad }},
		{"nul in the token", func() (Target, string, string) { return good, "me", "a\x00b" }},
	} {
		tg, u, p := c.build()
		if _, err := credentialInput(tg, u, p); err == nil {
			t.Errorf("%s: a control character was written", c.field)
		}
	}
}

// Both callers go through it: fromHelper (fill) and StoreLogin (approve) refuse a hostile
// value in each field, with no user name in the URL for fromHelper, and nothing is stored.
func TestCredentialCallersRefuseControlInEveryField(t *testing.T) {
	home := isolateUser(t, nil)
	userGit(t, "", "config", "--global", "credential.helper", "store")
	store := filepath.Join(home, ".git-credentials")
	const bad = "x\nhost=github.com"
	targets := map[string]Target{
		"protocol": {Scheme: "https\n" + bad, Host: "evil.example", Path: "/x/y"},
		"host":     {Scheme: "https", Host: "evil.example\n" + bad, Path: "/x/y"},
		"path":     {Scheme: "https", Host: "evil.example", Path: "/x/y\n" + bad},
	}
	for field, tg := range targets {
		for _, f := range fromHelper(t.Context(), loginSettings(), tg) {
			if f.Login != nil || !strings.Contains(f.Note, "control character") {
				t.Errorf("fromHelper, %s: %+v", field, f)
			}
		}
		if err := StoreLogin(t.Context(), loginSettings(), tg, Login{Username: "me", Password: goodToken}); err == nil || !strings.Contains(err.Error(), "control character") {
			t.Errorf("StoreLogin, %s: %v", field, err)
		}
	}
	good := Target{Scheme: "https", Host: "evil.example", Path: "/x/y"}
	if err := StoreLogin(t.Context(), loginSettings(), good, Login{Username: "me\n" + bad, Password: goodToken}); err == nil {
		t.Errorf("StoreLogin took a user name with a newline")
	}
	if err := StoreLogin(t.Context(), loginSettings(), good, Login{Username: "me", Password: goodToken + "\n" + bad}); err == nil {
		t.Errorf("StoreLogin took a token with a newline")
	}
	if b, err := os.ReadFile(store); err == nil {
		t.Errorf("a refused login was stored: %d bytes", len(b))
	}
	// A normal login still goes in and comes out, for the same helper.
	if err := StoreLogin(t.Context(), loginSettings(), good, Login{Username: "me", Password: goodToken}); err != nil {
		t.Fatal(err)
	}
	if f := fromHelper(t.Context(), loginSettings(), good); len(f) != 1 || f[0].Login == nil || f[0].Login.Password != goodToken {
		t.Fatalf("a normal login did not come back: %+v", f)
	}
}
