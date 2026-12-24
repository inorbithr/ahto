// Package childenv is the one place that builds the environment of a program ahto
// starts: only the variables an allow list names pass from ahto's own environment, so
// a secret ahto holds never reaches a child unless the caller hands it over on purpose.
package childenv

import (
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
)

// Proxy are the proxy settings, in both spellings tools read.
var Proxy = []string{
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "ALL_PROXY",
	"https_proxy", "http_proxy", "no_proxy", "all_proxy",
}

// Base are the variables of ahto's own environment that every program ahto starts gets:
// what it needs to start, find the user's files and reach the network. Everything else,
// such as cloud keys or tokens in ahto's environment, is dropped.
var Base = slices.Concat([]string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "TMPDIR", "TZ", "LANG", "LC_*",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_RUNTIME_DIR",
	"SSH_AUTH_SOCK", "SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
	// Windows needs these to start a program and find the user's folders.
	"SYSTEMROOT", "COMSPEC", "PATHEXT", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "TEMP", "TMP",
}, Proxy)

// Toolchain are the extra variables a build or a package tool needs on top of Base: the
// C compilers, Go, cgo and mise settings.
var Toolchain = []string{"CC", "CXX", "GO*", "CGO_*", "MISE_*"}

// secretNames are parts of a variable name that read as a secret.
var secretNames = []string{"TOKEN", "SECRET", "PASSWORD", "PASSWD", "CREDENTIAL", "AUTH", "COOKIE", "SESSION", "_KEY", "PRIVATE"}

// withheld are the variables of ahto's own environment that no program gets (Withhold).
var withheld sync.Map

// Withhold takes a variable of ahto's own environment away from every program ahto
// starts from now on, also from one whose keep list names it: it holds a secret that only
// ahto reads (the mail password). There is no way back, so a reload that drops the setting
// keeps withholding it until a restart.
func Withhold(variable string) {
	if fold {
		variable = strings.ToUpper(variable)
	}
	if variable != "" {
		withheld.Store(variable, true)
	}
}

// Strip returns env without the withheld variables, for a program that gets ahto's whole
// environment on purpose.
func Strip(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), isWithheld)
}

func isWithheld(kv string) bool {
	_, ok := withheld.Load(name(kv))
	return ok
}

// Needed reports whether programs ahto starts need the variable (Base, Toolchain), so it
// cannot be withheld.
func Needed(variable string) bool {
	return kept(Base, variable) || kept(Toolchain, variable)
}

// Tools returns of parent what a build or a package tool needs: Base without the ssh
// agent, and Toolchain, minus any name that reads as a secret (MISE_GITHUB_TOKEN,
// GOAUTH). Use it for programs that run a repository's own commands.
//
// pass names more variables to keep: a name given on purpose (the repository's checks file
// lists them) is kept even when it reads as a secret. Its value is still dropped when it
// carries a login (see Build).
func Tools(parent []string, pass ...string) []string {
	keep := slices.DeleteFunc(slices.Concat(Base, Toolchain), func(n string) bool { return n == "SSH_AUTH_SOCK" })
	env := slices.DeleteFunc(Build(parent, keep), func(kv string) bool {
		up := strings.ToUpper(name(kv))
		return slices.ContainsFunc(secretNames, func(s string) bool { return strings.Contains(up, s) })
	})
	for _, kv := range Build(parent, pass) {
		if !slices.ContainsFunc(env, func(e string) bool { return name(e) == name(kv) }) {
			env = append(env, kv)
		}
	}
	return env
}

// hasLogin is true when a value holds a URL with a user name or a password in it
// (https://user:pass@host/, or user:pass@host:3128 with no scheme), alone or in a list of URLs split by "," or "|" (GOPROXY).
func hasLogin(v string) bool {
	for _, p := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '|' || r == ' ' }) {
		// A field with no scheme (user:pass@host:3128, //u:p@h) is read as a URL too: Go and
		// curl add http:// to it.
		if !strings.Contains(p, "://") {
			if !strings.Contains(p, "@") {
				continue
			}
			p = "//" + strings.TrimPrefix(p, "//")
		}
		if u, err := url.Parse(p); err != nil || u.User != nil {
			return true
		}
	}
	return false
}

// Build returns the variables of parent whose name is in keep, followed by set, a list
// of NAME=value pairs. A name in keep that ends in "*" keeps every variable with that
// prefix (LC_*). A variable in set replaces one of the same name from parent. A variable
// of parent whose value is a URL with a login in it (a proxy with a password) is dropped, and
// so is a withheld one.
func Build(parent, keep []string, set ...string) []string {
	given := make(map[string]bool, len(set))
	for _, kv := range set {
		given[name(kv)] = true
	}
	env := make([]string, 0, len(keep)+len(set))
	for _, kv := range parent {
		k, v, ok := strings.Cut(kv, "=")
		if ok && !given[name(kv)] && kept(keep, k) && !hasLogin(v) && !isWithheld(kv) {
			env = append(env, kv)
		}
	}
	return append(env, set...)
}

// fold is true where variable names ignore case (Windows keeps PATH as "Path").
var fold = runtime.GOOS == "windows"

func kept(keep []string, k string) bool {
	if fold {
		k = strings.ToUpper(k)
	}
	return slices.ContainsFunc(keep, func(n string) bool {
		if fold {
			n = strings.ToUpper(n)
		}
		if p, ok := strings.CutSuffix(n, "*"); ok {
			return strings.HasPrefix(k, p)
		}
		return n == k
	})
}

// name is the variable name of a NAME=value pair, upper-cased where names ignore case.
func name(kv string) string {
	k, _, _ := strings.Cut(kv, "=")
	if fold {
		return strings.ToUpper(k)
	}
	return k
}
