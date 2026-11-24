package git

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Target is the remote a runner talks to. Its scheme decides which protocols git may
// use; an empty scheme is a runner for local work only (version, a mirror).
type Target struct {
	// Scheme is https, ssh, git, http or file.
	Scheme string
	// Host is the remote host with its port when it is not the default, used to pick
	// a login.
	Host string
	// Path is the repository path on the host (/acme/orders.git), used to pick a login
	// that is limited to a path.
	Path string
	// User is the user name and password typed in the URL, if any.
	User *url.Userinfo
}

// Schemes are the remote schemes ahto knows. http needs lake.git.allow_http and file
// needs lake.git.allow_local.
var Schemes = []string{"https", "ssh", "git", "http", "file"}

// keptEnv are the parent variables a git process gets; every other one is dropped.
var keptEnv = []string{
	"PATH", "HOME", "SSH_AUTH_SOCK", "TMPDIR",
	"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "ALL_PROXY",
	"https_proxy", "http_proxy", "no_proxy", "all_proxy",
	"SYSTEMROOT", // Windows needs it to start any program.
}

// buildEnv returns the environment of a git process: the kept variables of the parent
// and ahto's own settings. extra holds variables the caller adds.
func buildEnv(parent []string, s Settings, t Target, extra ...string) []string {
	var env []string
	for _, kv := range parent {
		k, _, ok := strings.Cut(kv, "=")
		if ok && slices.Contains(keptEnv, k) {
			env = append(env, kv)
		}
	}
	ssh := s.SSHCommand
	if ssh == "" {
		ssh = "ssh -o BatchMode=yes"
	}
	env = append(env,
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_PROTOCOL_FROM_USER=0",
		"GIT_ALLOW_PROTOCOL="+strings.Join(allowedProtocols(s, t), ":"),
		"GIT_NO_LAZY_FETCH=1",
		"GIT_SSH_COMMAND="+ssh,
	)
	return append(env, extra...)
}

// allowedProtocols is the protocol allowlist for a target.
func allowedProtocols(s Settings, t Target) []string {
	p := []string{"https", "ssh", "git"}
	if t.Scheme == "file" {
		p = append(p, "file")
	}
	if s.AllowHTTP {
		p = append(p, "http")
	}
	return p
}

// configArgs are the -c settings given to every git call.
func configArgs(s Settings, t Target) []string {
	pairs := []string{
		"core.hooksPath=/dev/null",
		"protocol.allow=never",
		"protocol.https.allow=always",
		"protocol.ssh.allow=always",
		"protocol.git.allow=always",
	}
	if t.Scheme == "file" {
		pairs = append(pairs, "protocol.file.allow=always")
	}
	if s.AllowHTTP {
		pairs = append(pairs, "protocol.http.allow=always")
	}
	fsck := fmt.Sprint(s.Fsck)
	pairs = append(pairs,
		"protocol.ext.allow=never",
		"transfer.fsckObjects="+fsck,
		"fetch.fsckObjects="+fsck,
		"core.fsmonitor=false",
		"safe.bareRepository=explicit",
		"gc.auto=0",
		"maintenance.auto=false",
		"fetch.recurseSubmodules=false",
		"submodule.recurse=false",
		"credential.helper=",
	)
	args := make([]string, 0, 2*len(pairs))
	for _, p := range pairs {
		args = append(args, "-c", p)
	}
	return args
}
