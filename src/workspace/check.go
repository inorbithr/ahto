package workspace

import (
	"context"
	"fmt"
	"maps"
	"path"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// Modes a patch may give a path: a file, an executable file or a symbolic link.
const (
	modeFile    = "100644"
	modeExec    = "100755"
	modeSymlink = "120000"
)

// maxHops bounds the symbolic links followed to resolve one, as an operating system
// does.
const maxHops = 40

// entry is one path of a tree.
type entry struct {
	mode string
	oid  git.OID
}

// check compares the tree the patch made with base and refuses, with ErrUnsafe, a
// changed path that is absolute, has an empty, . or .. part, a .git part, or a
// .gitattributes, .gitmodules or .lfsconfig part, each in any spelling a file system
// takes for it; a path that becomes anything but a file, an
// executable or a symbolic link (a submodule); and a symbolic link that leads out of
// the repository or into .git, followed through every other link in the tree. A link
// base already had that led out is the user's own and is let be, unless the patch
// changes it. A path outside scope is refused with ErrOutOfScope (OutOfScopeError names
// them), a renamed file under its old and new path; the zero scope admits every path.
func (w *Workspace) check(ctx context.Context, r repo, base, tree git.OID, scope Scope) error {
	before, err := w.entries(ctx, r, base)
	if err != nil {
		return err
	}
	after, err := w.entries(ctx, r, tree)
	if err != nil {
		return err
	}
	changed := map[string]bool{}
	links := false
	for p, a := range after {
		if b, ok := before[p]; !ok || b != a {
			changed[p] = true
			links = links || a.mode == modeSymlink || b.mode == modeSymlink
			if a.mode != modeFile && a.mode != modeExec && a.mode != modeSymlink {
				return fmt.Errorf("%w: %s would get mode %s; only files and symbolic links are taken", ErrUnsafe, p, a.mode)
			}
		}
	}
	for p, b := range before {
		if _, ok := after[p]; !ok {
			changed[p] = true
			links = links || b.mode == modeSymlink
		}
	}
	for p := range changed {
		if err := checkPath(p); err != nil {
			return err
		}
	}
	if out := scope.Outside(maps.Keys(changed)); len(out) > 0 {
		return &OutOfScopeError{Paths: out}
	}
	if !links {
		return nil
	}
	oldLinks, err := w.targets(ctx, r, before)
	if err != nil {
		return err
	}
	newLinks, err := w.targets(ctx, r, after)
	if err != nil {
		return err
	}
	for p := range newLinks.exact {
		err := newLinks.resolve(p)
		if err == nil {
			continue
		}
		_, had := oldLinks.exact[p]
		if changed[p] || !had || oldLinks.resolve(p) == nil {
			return fmt.Errorf("%w: %w", ErrUnsafe, err)
		}
	}
	return nil
}

// entries lists every path under tree with its mode and id.
func (w *Workspace) entries(ctx context.Context, r repo, tree git.OID) (map[string]entry, error) {
	m := map[string]entry{}
	err := w.git.EachListed(ctx, r.gitDir, tree, func(e git.Listed) error {
		m[string(e.Path)] = entry{mode: e.ModeString(), oid: git.OID(e.OID)}
		return nil
	})
	return m, err
}

// targets reads the target of every symbolic link in a tree.
func (w *Workspace) targets(ctx context.Context, r repo, tree map[string]entry) (links, error) {
	byOID := map[git.OID][]string{}
	for p, e := range tree {
		if e.mode == modeSymlink {
			byOID[e.oid] = append(byOID[e.oid], p)
		}
	}
	out := links{exact: map[string]string{}, folded: map[string]string{}}
	if len(byOID) == 0 {
		return out, nil
	}
	s, err := w.git.OpenStream(ctx, r.gitDir)
	if err != nil {
		return links{}, err
	}
	defer func() { _ = s.Close() }()
	err = s.Each(ctx, maps.Keys(byOID), func(git.ObjectInfo) bool { return true }, func(info git.ObjectInfo, b []byte) error {
		for _, p := range byOID[info.OID] {
			out.exact[p] = string(b)
			out.folded[strings.ToLower(p)] = string(b)
		}
		return nil
	})
	return out, err
}

// checkPath refuses a path that is not a plain relative path inside the repository,
// and a path that is or passes through a file git or Git LFS reads settings from.
func checkPath(p string) error {
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\\x00") {
		return fmt.Errorf("%w: path %q is not relative to the repository", ErrUnsafe, p)
	}
	for part := range strings.SplitSeq(p, "/") {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("%w: path %q has a %q part", ErrUnsafe, p, part)
		}
		if isDotGit(part) {
			return fmt.Errorf("%w: path %q is in .git", ErrUnsafe, p)
		}
		if name, ok := settingsFile(part); ok {
			return fmt.Errorf("%w: path %q is %s, which sets how git or Git LFS treat the working tree", ErrUnsafe, p, name)
		}
	}
	return nil
}

// ntfsName is part as Windows reads it: up to a colon, which names a stream of the
// file, and without trailing dots and spaces.
func ntfsName(part string) string {
	if i := strings.IndexByte(part, ':'); i >= 0 {
		part = part[:i]
	}
	return strings.TrimRight(part, ". ")
}

// isDotGit reports whether a file system may take part for .git: any case, trailing
// dots and spaces or a stream (Windows), and the short name git~1.
func isDotGit(part string) bool {
	n := ntfsName(part)
	return strings.EqualFold(n, ".git") || strings.EqualFold(n, "git~1")
}

// settingsFiles are the files in a working tree that change how git and Git LFS treat
// it: .gitattributes routes files to the filter and diff drivers the user configured,
// which run when the tree is checked out; .gitmodules says where submodules come from;
// .lfsconfig says where LFS objects come from. hashed is the start of the hashed short
// name Windows gives the file, as git's own checks spell it (is_ntfs_dotgitattributes
// and is_ntfs_dotgitmodules in git's path.c).
var settingsFiles = []struct{ name, hashed string }{
	{".gitattributes", "gi7d29"},
	{".gitmodules", "gi7eba"},
	{".lfsconfig", ""},
}

// settingsFile reports which of settingsFiles a file system may take part for: any
// case, trailing dots and spaces or a stream (Windows), the short name of the first six
// letters with ~1 to ~4, and the hashed short name.
func settingsFile(part string) (string, bool) {
	n := strings.ToLower(ntfsName(part))
	for _, f := range settingsFiles {
		short := len(n) == 8 && n[:6] == f.name[1:7] && n[6] == '~' && n[7] >= '1' && n[7] <= '4'
		if n == f.name || short || (f.hashed != "" && isHashedShort(n, f.hashed)) {
			return f.name, true
		}
	}
	return "", false
}

// isHashedShort reports whether n, in lower case, is a hashed short name that starts
// like prefix: eight characters, a start of prefix, ~, a digit 1 to 9, then digits.
func isHashedShort(n, prefix string) bool {
	i := strings.IndexByte(n, '~')
	if len(n) != 8 || i < 0 || i > 6 || n[:i] != prefix[:i] || n[i+1] < '1' || n[i+1] > '9' {
		return false
	}
	for _, c := range n[i+2:] {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// links holds the symbolic links of a tree, target by path, as the tree spells the
// paths and folded to lower case.
type links struct {
	exact, folded map[string]string
}

// resolve follows the link at p through the tree's links and refuses a target that is
// absolute, is not a plain slash path, climbs above the top, enters .git or loops. A
// part that is not a link is taken as a folder. It resolves twice, with names as they
// are and folded to one case, because a file system that ignores case follows a link
// whatever case the target spells it in.
func (l links) resolve(p string) error {
	if err := follow(l.exact, p, p, func(s string) string { return s }); err != nil {
		return err
	}
	return follow(l.folded, strings.ToLower(p), p, strings.ToLower)
}

// follow walks the parts of the link p, a key of m, from its folder, swapping each link
// it meets for its target.
func follow(m map[string]string, p, name string, key func(string) string) error {
	refuse := func(why string) error {
		return fmt.Errorf("symbolic link %s -> %q %s", name, m[p], why)
	}
	var cur []string
	if d := path.Dir(p); d != "." {
		cur = strings.Split(d, "/")
	}
	todo, hops := []string{path.Base(p)}, 0
	for len(todo) > 0 {
		part := todo[0]
		todo = todo[1:]
		switch {
		case part == "" || part == ".":
			continue
		case part == "..":
			if len(cur) == 0 {
				return refuse("leads out of the repository")
			}
			cur = cur[:len(cur)-1]
			continue
		case isDotGit(part):
			return refuse("leads into .git")
		}
		cur = append(cur, part)
		t, ok := m[key(strings.Join(cur, "/"))]
		if !ok {
			continue
		}
		if hops++; hops > maxHops {
			return refuse("loops")
		}
		if t == "" || strings.HasPrefix(t, "/") || strings.ContainsAny(t, "\\:\x00") {
			return refuse("is absolute or not a plain path")
		}
		cur = cur[:len(cur)-1]
		todo = append(strings.Split(t, "/"), todo...)
	}
	return nil
}
