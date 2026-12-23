// Package repoglob matches a repository, by its git.Normalized IdentityKey (host/path, such as
// github.com/acme/app), against path.Match globs, on one of two sides. A deny list (never_share)
// uses Deny and DenyAny: they ignore ASCII case on every host, so a lower-case entry still bars a
// key crawled in mixed case (failing closed). An allow list (shares, scoped grants,
// agents.dispatch.repos, task sync) uses Allow and AllowAny: they ignore case only for a host in
// caseInsensitiveHosts, the forges whose owner and repo names are not case-sensitive, and stay
// byte-exact elsewhere (a file: path or a self-hosted host may tell Acme/app from acme/app). It is
// also the one place that calls path.Match: crawl ref globs, function manifest paths and rpc
// policy globs use the byte-exact Match, and Syntax checks a glob. None of them supports "**";
// nor does path.Match.
package repoglob

import (
	"path"
	"strings"
	"unsafe"
)

// Valid reports whether g is a host/path glob: not empty, accepted by path.Match, and with no
// scheme. A glob with a scheme would never match an IdentityKey.
func Valid(g string) bool {
	return g != "" && !strings.Contains(g, "://") && Syntax(g) == nil
}

// Syntax reports path.ErrBadPattern when g is not a well formed glob, and nil otherwise. It
// does not apply Valid's host/path rules, so a caller whose globs are not repository keys
// (ref names, file paths) can use it.
func Syntax(g string) error {
	_, err := path.Match(g, "")
	return err
}

// Match reports whether key matches g, byte for byte. "*" does not cross a "/". An empty key
// matches nothing. It is for names that are case-sensitive (ref names, file paths, rpc names);
// a repository identity key goes through Repo.
func Match(g, key string) bool {
	if key == "" {
		return false
	}
	ok, err := path.Match(g, key)
	return err == nil && ok
}

// caseInsensitiveHosts is the one list of forges whose owner and repo names are not
// case-sensitive. Allow and AllowAny fold case only for a key on one of them.
var caseInsensitiveHosts = []string{"github.com", "gitlab.com", "codeberg.org", "bitbucket.org"}

// foldBuf is the stack room a fold uses; a longer glob or key is folded on the heap, with the
// same ASCII rule.
const foldBuf = 256

// Deny reports whether the repository identity key matches the deny glob g, ignoring ASCII case
// in both, on every host. "*" still does not cross a "/". It allocates nothing for a glob and a
// key up to 256 bytes each.
func Deny(g, key string) bool {
	if key == "" {
		return false
	}
	if !hasUpper(g) && !hasUpper(key) {
		return Match(g, key)
	}
	return matchFolded(g, key)
}

// TrimGit is a repository id or name as somebody typed it, without the slash or ".git" a
// clone URL ends in, or the "/.git" folder of a local one. It allocates nothing.
func TrimGit(repo string) string {
	repo = strings.TrimSuffix(repo, "/")
	// A disk that ignores case opens /x/.GIT as /x/.git: it is the same folder.
	if i := len(repo) - len("/.git"); i >= 0 && strings.EqualFold(repo[i:], "/.git") {
		return repo[:i]
	}
	return strings.TrimSuffix(repo, ".git")
}

// DenyAny reports whether key matches one of the deny globs, as Deny does.
func DenyAny(globs []string, key string) bool {
	if key == "" {
		return false
	}
	upper := hasUpper(key)
	for _, g := range globs {
		if upper || hasUpper(g) {
			if matchFolded(g, key) {
				return true
			}
		} else if Match(g, key) {
			return true
		}
	}
	return false
}

// Allow reports whether the repository identity key matches the allow glob g. For a key on a
// case-insensitive forge it ignores ASCII case, as Deny does; on any other host it is byte-exact.
func Allow(g, key string) bool {
	if key == "" {
		return false
	}
	if foldHost(key) {
		return Deny(g, key)
	}
	return Match(g, key)
}

// AllowAny reports whether key matches one of the allow globs, as Allow does.
func AllowAny(globs []string, key string) bool {
	if key == "" {
		return false
	}
	if foldHost(key) {
		return DenyAny(globs, key)
	}
	for _, g := range globs {
		if Match(g, key) {
			return true
		}
	}
	return false
}

// foldHost reports whether the key's host (the part before the first "/") is a
// case-insensitive forge. EqualFold is safe here: the forge names are ASCII, and any non-ASCII rune that
// folds to an ASCII letter (U+212A, U+017F) is 2 or more bytes, so the length check rejects it.
func foldHost(key string) bool {
	host := key
	if i := strings.IndexByte(key, '/'); i >= 0 {
		host = key[:i]
	}
	for _, h := range caseInsensitiveHosts {
		if len(h) == len(host) && strings.EqualFold(h, host) {
			return true
		}
	}
	return false
}

// matchFolded is Deny for a pair with an upper-case byte. The stack buffers live here so the
// all-lower path does not pay to clear them.
func matchFolded(g, key string) bool {
	var gb, kb [foldBuf]byte
	return Match(fold(&gb, g), fold(&kb, key))
}

func hasUpper(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; 'A' <= c && c <= 'Z' {
			return true
		}
	}
	return false
}

// fold is s in ASCII lower case; bytes outside A-Z (Unicode included) pass through, whatever the
// length. It is built in buf when it fits; the result then aliases buf and must not outlive the
// caller's frame (Match keeps neither argument).
func fold(buf *[foldBuf]byte, s string) string {
	var b []byte
	if len(s) > len(buf) {
		b = make([]byte, len(s))
	} else {
		b = buf[:len(s)]
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return unsafe.String(unsafe.SliceData(b), len(b)) //nolint:gosec // no copy: b outlives the Match call and path.Match keeps nothing
}
