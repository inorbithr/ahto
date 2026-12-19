// Package repoglob matches a repository, by its git.Normalized IdentityKey (host/path, such as
// github.com/acme/app), against path.Match globs. agents.dispatch.repos, never_share, p2p shares,
// task forge sync and scoped grants use Repo and Any, so a glob means the same in all of them and
// ignores ASCII case (owner and repo names are not case-sensitive). It is also the one place that
// calls path.Match: crawl ref globs, function manifest paths and rpc policy globs use the
// byte-exact Match, and Syntax checks a glob. None of them supports "**"; nor does path.Match.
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

// foldBuf is the stack room Repo folds into; a longer glob or key is folded on the heap.
const foldBuf = 256

// Repo reports whether the repository identity key matches g, ignoring ASCII case in both: the
// owner and repo names of GitHub and its peers are case-insensitive, so github.com/acme/* bars
// github.com/Acme/app. "*" still does not cross a "/". It allocates nothing for a glob and a key
// up to 256 bytes each, and an all-lower pair costs two short scans over Match.
func Repo(g, key string) bool {
	if key == "" {
		return false
	}
	if !hasUpper(g) && !hasUpper(key) {
		return Match(g, key)
	}
	return matchFolded(g, key)
}

// matchFolded is Repo for a pair with an upper-case byte. The stack buffers live here so the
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

// fold is s in ASCII lower case. It is built in buf when it fits; the result then aliases buf
// and must not outlive the caller's frame (Match keeps neither argument).
func fold(buf *[foldBuf]byte, s string) string {
	if len(s) > len(buf) {
		return strings.ToLower(s)
	}
	b := buf[:len(s)]
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return unsafe.String(unsafe.SliceData(b), len(b)) //nolint:gosec // no copy: b lives in the caller's frame and path.Match keeps nothing
}

// Any reports whether the repository identity key matches one of globs, as Repo does.
func Any(globs []string, key string) bool {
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
