// Package repoglob matches a repository, by its git.Normalized IdentityKey (host/path, such as
// github.com/acme/app), against path.Match globs. agents.dispatch.repos and p2p shares use it,
// so a glob means the same in both. It is also the one place that calls path.Match: crawl ref
// globs, function manifest paths, rpc policy globs and p2p grant scopes go through Match and
// Syntax, so none of them has its own loop. path.Match has no "**"; All is the one glob this
// package adds, and it means every repository.
package repoglob

import (
	"path"
	"strings"
)

// All is the glob that matches every repository key, whatever its depth. A key always holds a
// "/", which "*" does not cross, so no other glob says "all".
const All = "**"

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

// Match reports whether key matches g. "*" does not cross a "/". An empty key matches nothing.
func Match(g, key string) bool {
	if key == "" {
		return false
	}
	if g == All {
		return true
	}
	ok, err := path.Match(g, key)
	return err == nil && ok
}

// Any reports whether key matches one of globs.
func Any(globs []string, key string) bool {
	for _, g := range globs {
		if Match(g, key) {
			return true
		}
	}
	return false
}
