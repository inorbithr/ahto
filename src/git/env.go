package git

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/inorbithr/ahto/src/internal/childenv"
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

// buildEnv returns the environment of a git process: the kept variables of the parent
// and ahto's own settings. extra holds variables the caller adds.
func buildEnv(parent []string, s Settings, t Target, extra ...string) []string {
	ssh := s.SSHCommand
	if ssh == "" {
		ssh = "ssh -o BatchMode=yes"
	}
	env := []string{
		"LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_PROTOCOL_FROM_USER=0",
		"GIT_ALLOW_PROTOCOL=" + strings.Join(allowedProtocols(s, t), ":"),
		NoLazyFetch,
		"GIT_SSH_COMMAND=" + ssh,
	}
	return childenv.Build(parent, childenv.Base, append(env, extra...)...)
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

// QuietArgs are the -c settings every git of ahto that works in a folder starts with, the shared
// Runner's and those that run on their own (src/check, src/depwatch): no hook, file monitor or
// signature check named in the folder's own .git/config runs. A diff
// that prints text needs --no-ext-diff and --no-textconv of its own; diff.submodule=short keeps it
// from starting a second git in a nested repository, which would get neither. Filters
// (filter.<name>.clean and smudge) have no such switch.
var QuietArgs = []string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "log.showSignature=false", "-c", "diff.submodule=short"}

// NoLazyFetch in git's environment keeps it from asking a remote for a missing object. The shared
// Runner and the dependency updates (src/depwatch) set it.
const NoLazyFetch = "GIT_NO_LAZY_FETCH=1"

// configArgs are the -c settings given to every git call.
func configArgs(s Settings, t Target) []string {
	pairs := []string{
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
		"safe.bareRepository=explicit",
		"gc.auto=0",
		"maintenance.auto=false",
		"fetch.recurseSubmodules=false",
		"submodule.recurse=false",
		"credential.helper=",
	)
	if s.NoRedirects {
		pairs = append(pairs, "http.followRedirects=false")
	}
	args := make([]string, 0, len(QuietArgs)+2*len(pairs))
	args = append(args, QuietArgs...)
	for _, p := range pairs {
		args = append(args, "-c", p)
	}
	return args
}
