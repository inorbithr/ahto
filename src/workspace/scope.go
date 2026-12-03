package workspace

import (
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
)

// ErrOutOfScope is a patch that changes a path outside the edit paths its run declared.
var ErrOutOfScope = errors.New("workspace: the patch changes paths outside the declared edit paths")

// maxShown is how many paths an OutOfScopeError names in its text.
const maxShown = 10

// OutOfScopeError lists, in order, every path a patch changed outside the scope. A
// renamed file counts under its old and its new path.
type OutOfScopeError struct {
	Paths []string
}

func (e *OutOfScopeError) Error() string {
	shown := e.Paths[:min(len(e.Paths), maxShown)]
	s := fmt.Sprintf("%v: %s", ErrOutOfScope, strings.Join(shown, ", "))
	if len(e.Paths) > len(shown) {
		s += fmt.Sprintf(" and %d more", len(e.Paths)-len(shown))
	}
	return s
}

func (e *OutOfScopeError) Unwrap() error { return ErrOutOfScope }

// Scope is the paths a run said it would change: files, or folders with everything
// under them, relative to the repository's top. The zero Scope declares nothing and
// admits every path.
type Scope struct {
	paths []string
}

// ParseScope checks declared edit paths with checkPath, the check a changed path has to
// pass, so a declared path is a plain relative slash path: not empty, absolute or
// escaping, with no . or .. part and not in .git. One trailing slash is dropped, so
// "pkg/a/" is the folder pkg/a. No paths give the zero Scope.
func ParseScope(paths []string) (Scope, error) {
	if len(paths) == 0 {
		return Scope{}, nil
	}
	out := make([]string, len(paths))
	for i, p := range paths {
		p = strings.TrimSuffix(p, "/")
		if err := checkPath(p); err != nil {
			return Scope{}, fmt.Errorf("edit path %q: %w", paths[i], err)
		}
		out[i] = p
	}
	return Scope{paths: out}, nil
}

// Empty reports whether s declares nothing.
func (s Scope) Empty() bool { return len(s.paths) == 0 }

// Allows reports whether p is a declared path or under a declared folder. The boundary
// is a slash: pkg/a admits pkg/a and pkg/a/x.go, not pkg/ab/x.go.
func (s Scope) Allows(p string) bool {
	if s.Empty() {
		return true
	}
	for _, d := range s.paths {
		if p == d || (len(p) > len(d) && p[len(d)] == '/' && p[:len(d)] == d) {
			return true
		}
	}
	return false
}

// Outside returns, sorted, the paths of changed that s does not admit.
func (s Scope) Outside(changed iter.Seq[string]) []string {
	var out []string
	if s.Empty() {
		return nil
	}
	for p := range changed {
		if !s.Allows(p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}
