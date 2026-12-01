// Package repoglob matches a repository, by its git.Normalized IdentityKey (host/path, such as
// github.com/acme/app), against path.Match globs. agents.dispatch.repos and p2p shares use it,
// so a glob means the same in both.
package repoglob

import (
	"path"
	"strings"
)

// Valid reports whether g is a host/path glob: not empty, accepted by path.Match, and with no
// scheme. A glob with a scheme would never match an IdentityKey.
func Valid(g string) bool {
	if g == "" || strings.Contains(g, "://") {
		return false
	}
	_, err := path.Match(g, "")
	return err == nil
}

// Match reports whether key matches g. "*" does not cross a "/". An empty key matches nothing.
func Match(g, key string) bool {
	if key == "" {
		return false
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
