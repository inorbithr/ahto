package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"iter"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/childenv"
)

// Login is a user name and a password or token for an https remote, and where it came
// from. Only Source and Username are ever shown; String and GoString leave the password
// out, so a login printed by mistake does not leak it.
type Login struct {
	Username string
	Password string
	// Source names where the login came from: "the URL", "lake.git.credentials[0]",
	// "GH_TOKEN", "git credential helper", "gh", "glab".
	Source string
}

func (l Login) String() string   { return fmt.Sprintf("%s (user %s)", l.Source, l.Username) }
func (l Login) GoString() string { return "git.Login{" + l.String() + "}" }

// Found is what one login source held for a remote: a login, or a note that says why
// there is none ("not set", "not signed in to gitlab.example.com").
type Found struct {
	Source string
	Login  *Login
	Note   string
}

// Login sources ask other programs; these bound them.
const (
	helperTimeout = 30 * time.Second // git credential fill: a helper may unlock a keyring
	cliTimeout    = 10 * time.Second // gh and glab read a file or a keyring
)

// Logins yields the logins for an https or http target, in the order ahto tries them
// (atlas/rfc/0004, Logins for private remotes):
//
//  1. the user name and password in the URL;
//  2. lake.git.credentials, the longest matching path first;
//  3. with local_logins: the token variables of GitHub, GitLab and GitLab CI;
//  4. with local_logins: the user's git credential helpers (git credential fill);
//  5. with local_logins: gh auth token, then glab's token.
//
// A source is only asked when the one before it gave no login that worked, so a
// remote that takes the first login never starts gh. A login equal to an earlier one
// is not yielded again.
func (s Settings) Logins(ctx context.Context, t Target) iter.Seq[Found] {
	return func(yield func(Found) bool) {
		seen := map[string]string{} // password to the source that gave it
		emit := func(f Found) bool {
			if f.Login != nil {
				f.Login.Source = f.Source
				if prev, ok := seen[f.Login.Username+"\x00"+f.Login.Password]; ok {
					f = Found{Source: f.Source, Note: "the same login as " + prev}
				} else {
					seen[f.Login.Username+"\x00"+f.Login.Password] = f.Source
				}
			}
			return yield(f)
		}
		sources := []func(context.Context, Settings, Target) []Found{fromURL, fromConfig}
		if s.LocalLogins {
			sources = append(sources, fromEnv, fromHelper, fromGH, fromGlab)
		}
		for _, src := range sources {
			for _, f := range src(ctx, s, t) {
				if !emit(f) {
					return
				}
			}
		}
		if !s.LocalLogins {
			yield(Found{Source: "logins on this machine", Note: "off (lake.git.local_logins: false)"})
		}
	}
}

// fromURL is the user name and password typed in the URL (https://user:token@host/...).
// A user name alone is sent with an empty password: https://TOKEN@github.com/... works.
func fromURL(_ context.Context, _ Settings, t Target) []Found {
	if t.User == nil || t.User.Username() == "" {
		return nil
	}
	pw, _ := t.User.Password()
	return []Found{{Source: "the URL", Login: &Login{Username: t.User.Username(), Password: pw}}}
}

// fromConfig is every lake.git.credentials entry for the host whose path holds the
// remote, the longest path first.
func fromConfig(_ context.Context, s Settings, t Target) []Found {
	var idx []int
	for i, c := range s.Credentials {
		if strings.EqualFold(c.Host, t.Host) && underPath(t.Path, c.Path) {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		if len(s.Credentials) == 0 {
			return []Found{{Source: "lake.git.credentials", Note: "none set"}}
		}
		return []Found{{Source: "lake.git.credentials", Note: "none for " + t.Host + t.Path}}
	}
	slices.SortStableFunc(idx, func(a, b int) int { return len(s.Credentials[b].Path) - len(s.Credentials[a].Path) })
	var out []Found
	for _, i := range idx {
		c := s.Credentials[i]
		src := fmt.Sprintf("lake.git.credentials[%d]", i)
		pw, err := c.Password.Read()
		switch {
		case err != nil:
			out = append(out, Found{Source: src, Note: err.Error()})
		case pw == "":
			out = append(out, Found{Source: src, Note: "the password points nowhere"})
		default:
			user := c.Username
			if user == "" {
				user = DefaultUsername
			}
			out = append(out, Found{Source: src, Login: &Login{Username: user, Password: pw}})
		}
	}
	return out
}

// underPath reports whether the remote path p is prefix or under it. An empty prefix
// holds every path.
func underPath(p, prefix string) bool {
	prefix = strings.TrimSuffix(prefix, "/")
	if prefix == "" {
		return true
	}
	return p == prefix || strings.HasPrefix(p, prefix+"/") || strings.HasPrefix(p, prefix+".git")
}

// tokenVar is an environment variable that holds a token for some hosts.
type tokenVar struct {
	name, user string
	hosts      func() []string
}

// tokenVars are the variables the GitHub and GitLab command lines and CI systems set,
// in the order they win there.
var tokenVars = []tokenVar{
	{"GH_TOKEN", DefaultUsername, githubHosts},
	{"GITHUB_TOKEN", DefaultUsername, githubHosts},
	{"GH_ENTERPRISE_TOKEN", DefaultUsername, envHosts("GH_HOST")},
	{"GITHUB_ENTERPRISE_TOKEN", DefaultUsername, envHosts("GH_HOST")},
	{"GITLAB_TOKEN", "oauth2", func() []string { return append([]string{"gitlab.com"}, envHosts("GITLAB_HOST")()...) }},
	{"CI_JOB_TOKEN", "gitlab-ci-token", envHosts("CI_SERVER_FQDN", "CI_SERVER_HOST")},
}

// githubHosts are the hosts GH_TOKEN and GITHUB_TOKEN are for: github.com, the server
// of a GitHub Actions run (GITHUB_SERVER_URL) and GitHub Enterprise Cloud (*.ghe.com,
// checked in fromEnv).
func githubHosts() []string {
	return append([]string{"github.com"}, envHosts("GITHUB_SERVER_URL")()...)
}

// envHosts reads hosts from variables that hold a host name or a URL.
func envHosts(names ...string) func() []string {
	return func() []string {
		var hosts []string
		for _, n := range names {
			v := strings.TrimSpace(os.Getenv(n))
			if v == "" {
				continue
			}
			if u, err := url.Parse(v); err == nil && u.Host != "" {
				v = u.Host
			}
			hosts = append(hosts, strings.ToLower(strings.TrimSuffix(v, "/")))
		}
		return hosts
	}
}

func fromEnv(_ context.Context, _ Settings, t Target) []Found {
	var unset []string
	var found []Found
	for _, v := range tokenVars {
		hosts := v.hosts()
		if strings.HasPrefix(v.name, "GH") && !strings.Contains(v.name, "ENTERPRISE") && strings.HasSuffix(t.Host, ".ghe.com") {
			hosts = append(hosts, t.Host)
		}
		if !slices.ContainsFunc(hosts, func(h string) bool { return strings.EqualFold(h, t.Host) }) {
			continue
		}
		if tok := strings.TrimSpace(os.Getenv(v.name)); tok != "" {
			found = append(found, Found{Source: v.name, Login: &Login{Username: v.user, Password: tok}})
		} else {
			unset = append(unset, v.name)
		}
	}
	if len(found) == 0 && len(unset) > 0 {
		return []Found{{Source: strings.Join(unset, ", "), Note: "not set"}}
	}
	return found
}

// fromHelper asks the user's own git credential helpers (osxkeychain, libsecret,
// Git Credential Manager, gh auth git-credential, store, ...) with `git credential
// fill`, reading the user's real git config. It runs in a neutral directory, so no
// repository's config is read, and with prompts off, so it never waits for a person.
// ahto never calls `git credential reject`: a login the remote refuses stays where
// the user keeps it.
func fromHelper(ctx context.Context, s Settings, t Target) []Found {
	const src = "git credential helper"
	bin := s.Binary
	if bin == "" {
		bin = "git"
	}
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	var user string
	if t.User != nil {
		if _, hasPass := t.User.Password(); !hasPass {
			user = t.User.Username()
		}
	}
	in, err := credentialInput(t, user, "")
	if err != nil {
		return []Found{{Source: src, Note: err.Error()}}
	}
	base := (&url.URL{Scheme: t.Scheme, Host: t.Host, Path: t.Path}).String()
	check := exec.CommandContext(ctx, bin, "config", "--get-urlmatch", "credential.helper", base) //nolint:gosec // the git binary is from the settings
	check.Env, check.Dir = userGitEnv(), neutralDir()
	if out, err := check.Output(); err != nil || len(bytes.TrimSpace(out)) == 0 {
		return []Found{{Source: src, Note: "no credential helper is set up in your git config"}}
	}
	cmd := exec.CommandContext(ctx, bin, "-c", "credential.interactive=false", "credential", "fill") //nolint:gosec // the git binary is from the settings
	cmd.Env, cmd.Dir, cmd.Stdin = userGitEnv(), neutralDir(), strings.NewReader(in)
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return []Found{{Source: src, Note: fmt.Sprintf("did not answer in %s", helperTimeout)}}
		}
		return []Found{{Source: src, Note: "none for " + t.Host}}
	}
	l := Login{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), "=")
		switch k {
		case "username":
			l.Username = v
		case "password":
			l.Password = v
		}
	}
	if l.Password == "" {
		return []Found{{Source: src, Note: "none for " + t.Host}}
	}
	if l.Username == "" {
		l.Username = DefaultUsername
	}
	return []Found{{Source: src, Login: &l}}
}

// StoreLogin keeps a login for the target in the user's git credential helper with
// `git credential approve`, where fromHelper finds it later, as do git and other tools.
// It fails when the user's git config has no credential helper.
func StoreLogin(ctx context.Context, s Settings, t Target, l Login) error {
	if l.Password == "" {
		return errors.New("git: the token is empty")
	}
	if l.Username == "" {
		l.Username = DefaultUsername
	}
	in, err := credentialInput(t, l.Username, l.Password)
	if err != nil {
		return err
	}
	bin := s.Binary
	if bin == "" {
		bin = "git"
	}
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	base := (&url.URL{Scheme: t.Scheme, Host: t.Host}).String()
	check := exec.CommandContext(ctx, bin, "config", "--get-urlmatch", "credential.helper", base) //nolint:gosec // the git binary is from the settings
	check.Env, check.Dir = userGitEnv(), neutralDir()
	if out, err := check.Output(); err != nil || len(bytes.TrimSpace(out)) == 0 {
		return errors.New("git: no credential helper is set up in your git config to keep the token; " +
			"set one first: `git config --global credential.helper osxkeychain` on macOS, `manager` with Git Credential Manager, " +
			"`libsecret` on Linux desktops, or `store` for a plain file in your home directory")
	}
	cmd := exec.CommandContext(ctx, bin, "credential", "approve") //nolint:gosec // the git binary is from the settings
	cmd.Env, cmd.Dir, cmd.Stdin = userGitEnv(), neutralDir(), strings.NewReader(in)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		// stderr is the helper's, and a helper may echo what it was given.
		return fmt.Errorf("git: the credential helper did not keep the token (%s)", Redact(strings.ReplaceAll(stderr.String(), l.Password, "***")))
	}
	return nil
}

// credentialInput is the one place ahto writes what `git credential fill` and
// `git credential approve` read: one key=value line per field, ended by a blank line.
// The format is line based, so a control character in any field (a newline adds a line
// of the writer's choosing) is refused, whichever field it is in and whoever built the
// Target. username and password are written only when not empty; the path is written
// without its leading slash.
func credentialInput(t Target, username, password string) (string, error) {
	var b strings.Builder
	for _, f := range []struct{ key, name, val string }{
		{"protocol", "protocol", t.Scheme},
		{"host", "host", t.Host},
		{"path", "path", strings.TrimPrefix(t.Path, "/")},
		{"username", "user name", username},
		{"password", "token", password},
	} {
		if hasControl(f.val) {
			return "", fmt.Errorf("git: the %s holds a control character", f.name)
		}
		if f.val != "" {
			b.WriteString(f.key + "=" + f.val + "\n")
		}
	}
	b.WriteString("\n")
	return b.String(), nil
}

// userGitEnv is the user's environment for asking their credential helpers: their
// config, no prompts on the terminal or in a window.
// The whole environment is passed on purpose: the user's credential helpers read their own variables.
func userGitEnv() []string {
	env := slices.DeleteFunc(childenv.Strip(os.Environ()), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return k == "GIT_ASKPASS" || k == "SSH_ASKPASS" || k == "GIT_TERMINAL_PROMPT" || k == "GCM_INTERACTIVE"
	})
	return append(env, "GIT_TERMINAL_PROMPT=0", "GCM_INTERACTIVE=never", "LC_ALL=C")
}

// fromGH is the token of the GitHub command line for the host (gh auth login).
func fromGH(ctx context.Context, _ Settings, t Target) []Found {
	return fromCLI(ctx, "gh", DefaultUsername, t.Host, "auth", "token", "--hostname", t.Host)
}

// fromGlab is the token of the GitLab command line for the host (glab auth login).
func fromGlab(ctx context.Context, _ Settings, t Target) []Found {
	return fromCLI(ctx, "glab", "oauth2", t.Host, "config", "get", "token", "--host", t.Host)
}

func fromCLI(ctx context.Context, prog, user, host string, args ...string) []Found {
	path, err := exec.LookPath(prog)
	if err != nil {
		return []Found{{Source: prog, Note: "not installed"}}
	}
	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // a fixed program found in PATH, arguments as a list
	// The whole environment on purpose: gh and glab read their own login variables and config paths.
	cmd.Env, cmd.Dir = append(childenv.Strip(os.Environ()), "GH_PROMPT_DISABLED=1", "NO_COLOR=1", "GLAB_NO_PROMPT=1"), neutralDir()
	out, err := cmd.Output()
	tok := strings.TrimSpace(string(out))
	if err != nil || tok == "" || strings.ContainsAny(tok, " \n") {
		return []Found{{Source: prog, Note: "not signed in to " + host}}
	}
	return []Found{{Source: prog, Login: &Login{Username: user, Password: tok}}}
}

// loginHelper is the credential helper a git process with a login gets. It answers a
// get for the remote's host only, so a redirect to another host never receives the
// token, and it ignores store and erase. The login travels in the process environment,
// never on the command line.
const loginHelper = `!f() { test "$1" = get || return 0; h=; while IFS= read -r l && test -n "$l"; do case "$l" in host=*) h=${l#host=};; esac; done; test "$h" = "$AHTO_GIT_HOST" || return 0; printf 'username=%s\npassword=%s\n' "$AHTO_GIT_USERNAME" "$AHTO_GIT_PASSWORD"; }; f`

// loginNeeded are the words git and the big hosts print when an https remote wants a
// login or refused one (lower case). A missing repository looks the same on GitHub and
// GitLab, which answer "not found" rather than reveal a private one.
var loginNeeded = []string{
	"could not read username",
	"could not read password",
	"terminal prompts disabled",
	"authentication failed",
	"invalid username or password",
	"http basic: access denied",
	"the requested url returned error: 401",
	"the requested url returned error: 403",
	"the requested url returned error: 404",
	"repository not found",
	"could not be found or you don't have permission",
}

// NeedsLogin reports whether err is a git error that says the remote wants a login, or
// refused the one it got.
func NeedsLogin(err error) bool {
	e, ok := errors.AsType[*Error](err)
	if !ok {
		return false
	}
	msg := strings.ToLower(e.Stderr)
	return slices.ContainsFunc(loginNeeded, func(s string) bool { return strings.Contains(msg, s) })
}

// LoginError is an https remote that wants a login ahto could not give: none was found,
// or every one found was refused. Its text says what was tried and how to fix it, and
// never holds a password or token.
type LoginError struct {
	// Remote is the host and path.
	Remote string
	// Tried is each source in order with what it gave: "refused", "not set", ...
	Tried []Found
	// Err is git's last error.
	Err    error
	target Target
}

func (e *LoginError) Unwrap() error { return e.Err }

// Refused reports whether a login was sent and refused.
func (e *LoginError) Refused() []string {
	var out []string
	for _, f := range e.Tried {
		if f.Note == noteRefused {
			out = append(out, f.Source)
		}
	}
	return out
}

const noteRefused = "refused by the remote"

func (e *LoginError) Error() string {
	var b strings.Builder
	if refused := e.Refused(); len(refused) > 0 {
		fmt.Fprintf(&b, "%s refused the login from %s: the token may have expired, lack access to this repository, or need SSO authorization for its organization", e.Remote, strings.Join(refused, " and "))
	} else {
		fmt.Fprintf(&b, "%s needs a login, or it does not exist, and ahto found no login for %s", e.Remote, e.target.Host)
	}
	b.WriteString("\n  tried:")
	for _, f := range e.Tried {
		fmt.Fprintf(&b, "\n    %s: %s", f.Source, f.Note)
	}
	b.WriteString("\n  to sign in, one of:")
	for _, a := range LoginAdvice(e.target) {
		b.WriteString("\n    " + a)
	}
	return b.String()
}

// LoginAdvice lists the ways to give ahto a login for the target's host.
func LoginAdvice(t Target) []string {
	h := t.Host
	var out []string
	switch {
	case h == "github.com" || strings.HasSuffix(h, ".ghe.com") || strings.Contains(h, "github"):
		out = append(out, "gh auth login --hostname "+h)
	case h == "gitlab.com" || strings.Contains(h, "gitlab"):
		out = append(out, "glab auth login --hostname "+h)
	}
	out = append(out,
		"ahto login --with-token "+h+" < token.txt   (stores it in your git credential helper)",
		"lake.git.credentials in the config: {host: "+h+", password: {env: MY_TOKEN}}",
	)
	if p := strings.TrimPrefix(t.Path, "/"); p != "" && !strings.Contains(h, ":") {
		out = append(out, "crawl over ssh with your ssh key: git@"+h+":"+p)
	}
	return out
}

// sshHint explains the ssh failures people meet most, or returns "".
func sshHint(stderr, host string) string {
	msg := strings.ToLower(stderr)
	switch {
	case strings.Contains(msg, "permission denied (publickey"):
		return "the server refused your ssh key: check `ssh -T git@" + host + "`, that the key is in your agent (`ssh-add -l`) and that its account can read the repository"
	case strings.Contains(msg, "host key verification failed"):
		return "the host key of " + host + " is not known: connect once with `ssh git@" + host + "` to check and save it, or add it to ~/.ssh/known_hosts"
	case strings.Contains(msg, "repository not found"), strings.Contains(msg, "could not be found or you don't have permission"):
		return "the repository does not exist, or the account of your ssh key cannot read it"
	}
	return ""
}

// Token is the first token Logins finds for host, for the forge's own API (the task sync
// asks GitHub with it): the password of a lake.git.credentials entry for the host, a token
// variable, the git credential helper or the gh sign-in, in that order, each only where
// Logins asks it. source names where it came from; the token is "" when there is none.
func (s Settings) Token(ctx context.Context, host string) (token, source string) {
	for f := range s.Logins(ctx, Target{Scheme: "https", Host: host}) {
		if f.Login != nil && f.Login.Password != "" {
			return f.Login.Password, f.Source
		}
	}
	return "", ""
}
