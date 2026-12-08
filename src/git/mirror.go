package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// A mirror is the bare repository a lake keeps per source repository (atlas/rfc/0004,
// Fetch). ahto owns every ref in it: fetched refs live under refs/ahto/remote/<remote>/,
// keep refs under refs/ahto/keep/. A crawl also points the mirror's HEAD at the default
// branch tip (detached), so a tool that asks git for HEAD in a mirror gets it.

// KeepPrefix is the namespace of keep refs. A keep ref holds a fetched tip so a later
// --prune or garbage collection does not delete history that was force-pushed away.
const KeepPrefix = "refs/ahto/keep/"

// KeepRef is the keep ref of a commit or tag id.
func KeepRef(o OID) string { return KeepPrefix + string(o) }

// LocalRef is a ref in a mirror as for-each-ref prints it.
type LocalRef struct {
	Name string
	OID  OID
	// Type is the type of the object the ref names: commit, tag, tree or blob.
	Type string
	// Peeled is the object an annotated tag points at, empty for other refs.
	Peeled OID
}

// Target is the object the ref finally names: the peeled object of an annotated tag,
// the ref's own object otherwise.
func (r LocalRef) Target() OID {
	if r.Peeled != "" {
		return r.Peeled
	}
	return r.OID
}

// RefUpdate is one change for UpdateRefs. An empty New deletes the ref. A non-empty Old
// makes the change conditional on the ref's current value; an all-zero id requires the
// ref to be absent.
type RefUpdate struct {
	Name string
	New  OID
	Old  OID
}

// InitMirror creates the bare mirror dir with object format f (sha1 when unknown) and no
// template files, or checks that an existing one is a bare repository of that format.
func (r *Runner) InitMirror(ctx context.Context, dir string, f Format) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("git: mirror path %q is not absolute", dir)
	}
	if f == FormatUnknown {
		f = SHA1
	}
	if _, err := os.Stat(filepath.Join(dir, "HEAD")); err == nil {
		out, err := r.Run(ctx, dir, nil, "rev-parse", "--is-bare-repository", "--show-object-format")
		if err != nil {
			return fmt.Errorf("git: mirror %s: %w", dir, err)
		}
		fields := strings.Fields(string(out))
		if len(fields) != 2 || fields[0] != "true" {
			return fmt.Errorf("git: mirror %s is not a bare repository", dir)
		}
		if fields[1] != f.String() {
			return fmt.Errorf("git: mirror %s has object format %s, not %s", dir, fields[1], f)
		}
		return nil
	}
	_, err := r.Run(ctx, "", nil, "init", "--bare", "--quiet", "--object-format="+f.String(), "--template=", "--", dir)
	return err
}

// FetchArgs are the arguments of every fetch into a mirror: explicit refspecs only, no
// tags, no FETCH_HEAD, no submodules and no automatic gc or maintenance.
var FetchArgs = []string{
	"fetch", "--quiet", "--no-tags", "--prune", "--no-write-fetch-head",
	"--no-recurse-submodules", "--no-auto-gc", "--no-auto-maintenance",
}

// Fetch fetches refspecs from url into the mirror gitDir. depth limits history when
// above zero; depth 0 on a shallow mirror fetches the missing history (--unshallow).
// Under WithProgress it reports git's progress lines. At most lake.git.max_fetches
// fetches run at once in the process; the others wait for a slot.
func (r *Runner) Fetch(ctx context.Context, gitDir, url string, refspecs []string, depth int) error {
	if len(refspecs) == 0 {
		return errors.New("git: fetch with no refspecs")
	}
	args := withProgressArg(ctx, append([]string{}, FetchArgs...))
	switch {
	case depth > 0:
		args = append(args, "--depth="+strconv.Itoa(depth))
	case IsShallow(gitDir):
		args = append(args, "--unshallow")
	}
	args = append(args, "--", url)
	args = append(args, refspecs...)
	release, err := fetchGate.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	_, err = r.Run(ctx, gitDir, nil, args...)
	return err
}

// FetchCommit fetches commit c, which may be at no ref, into the ref dst. It asks for the
// id directly; a server that refuses unadvertised ids gets the fallback refspecs (all
// heads), after which c must be in the mirror. The error names the commit.
func (r *Runner) FetchCommit(ctx context.Context, gitDir, url string, c OID, dst string, fallback []string, depth int) error {
	direct := r.Fetch(ctx, gitDir, url, []string{"+" + string(c) + ":" + dst}, depth)
	if direct == nil {
		return nil
	}
	if len(fallback) == 0 {
		return fmt.Errorf("git: fetching commit %s: %w", c, direct)
	}
	if err := r.Fetch(ctx, gitDir, url, fallback, depth); err != nil {
		return fmt.Errorf("git: fetching commit %s: the server refused the id and fetching all heads failed: %w", c, err)
	}
	if !r.HasCommit(ctx, gitDir, c) {
		return fmt.Errorf("git: commit %s is not reachable from any branch of the remote, and the server does not serve unadvertised ids", c)
	}
	return r.UpdateRefs(ctx, gitDir, []RefUpdate{{Name: dst, New: c}})
}

// MirrorBytes is the size of the regular files under dir, a mirror or any folder; it does
// not follow symlinks.
func MirrorBytes(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, e os.DirEntry, err error) error {
		if err == nil && e.Type().IsRegular() {
			if fi, err := e.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// IsShallow reports a mirror that a --depth fetch left shallow.
func IsShallow(gitDir string) bool {
	_, err := os.Stat(filepath.Join(gitDir, "shallow"))
	return err == nil
}

// ShallowCommits returns the boundary commits of a shallow mirror: those whose parents
// were not fetched. It is empty for a complete mirror.
func ShallowCommits(gitDir string) (map[OID]bool, error) {
	b, err := os.ReadFile(filepath.Join(gitDir, "shallow")) //nolint:gosec // the lake's own mirror
	if errors.Is(err, os.ErrNotExist) {
		return map[OID]bool{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[OID]bool{}
	for line := range strings.FieldsSeq(string(b)) {
		o, _, err := ParseOID(line)
		if err != nil {
			return nil, fmt.Errorf("git: %s/shallow: %w", gitDir, err)
		}
		out[o] = true
	}
	return out, nil
}

// HasCommit reports whether the mirror holds commit c.
func (r *Runner) HasCommit(ctx context.Context, gitDir string, c OID) bool {
	_, err := r.Run(ctx, gitDir, nil, "cat-file", "-e", string(c)+"^{commit}")
	return err == nil
}

// ForEachRef lists the refs under prefix (every ref when empty), sorted by name.
func (r *Runner) ForEachRef(ctx context.Context, gitDir, prefix string) ([]LocalRef, error) {
	args := []string{"for-each-ref", "--format=%(objectname) %(objecttype) %(*objectname) %(refname)"}
	if prefix != "" {
		args = append(args, "--", prefix)
	}
	out, err := r.Run(ctx, gitDir, nil, args...)
	if err != nil {
		return nil, err
	}
	return parseForEachRef(out)
}

func parseForEachRef(out []byte) ([]LocalRef, error) {
	var refs []LocalRef
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		// "<oid> <type> <peeled or empty> <name>": the peeled field is empty for refs
		// that are not annotated tags, which leaves two spaces.
		oid, rest, ok1 := strings.Cut(line, " ")
		typ, rest, ok2 := strings.Cut(rest, " ")
		peeled, name, ok3 := strings.Cut(rest, " ")
		if !ok1 || !ok2 || !ok3 || name == "" {
			return nil, fmt.Errorf("git: for-each-ref line %q", line)
		}
		o, _, err := ParseOID(oid)
		if err != nil {
			return nil, err
		}
		ref := LocalRef{Name: name, OID: o, Type: typ}
		if peeled != "" {
			if ref.Peeled, _, err = ParseOID(peeled); err != nil {
				return nil, err
			}
		}
		refs = append(refs, ref)
	}
	return refs, sc.Err()
}

// UpdateRefs applies updates in one transaction: all of them, or none.
func (r *Runner) UpdateRefs(ctx context.Context, gitDir string, updates []RefUpdate) error {
	if len(updates) == 0 {
		return nil
	}
	var in bytes.Buffer
	in.WriteString("start\x00")
	for _, u := range updates {
		if u.Name == "" || strings.ContainsRune(u.Name, 0) {
			return fmt.Errorf("git: ref name %q", u.Name)
		}
		if u.New == "" {
			fmt.Fprintf(&in, "delete %s\x00%s\x00", u.Name, u.Old)
		} else {
			fmt.Fprintf(&in, "update %s\x00%s\x00%s\x00", u.Name, u.New, u.Old)
		}
	}
	in.WriteString("prepare\x00commit\x00")
	_, err := r.Run(ctx, gitDir, &in, "update-ref", "--stdin", "-z")
	return err
}

// Keep creates the keep ref of every id in tips, in one transaction.
func (r *Runner) Keep(ctx context.Context, gitDir string, tips []OID) error {
	updates := make([]RefUpdate, 0, len(tips))
	for _, t := range tips {
		updates = append(updates, RefUpdate{Name: KeepRef(t), New: t})
	}
	return r.UpdateRefs(ctx, gitDir, updates)
}

// IsAncestor reports whether a is an ancestor of b (or the same commit).
func (r *Runner) IsAncestor(ctx context.Context, gitDir string, a, b OID) (bool, error) {
	_, err := r.Run(ctx, gitDir, nil, "merge-base", "--is-ancestor", string(a), string(b))
	if err == nil {
		return true, nil
	}
	if ExitCode(err) == 1 {
		return false, nil
	}
	return false, err
}

// SetHead points the mirror's HEAD at commit o, detached, so a tool that asks git for HEAD
// in the mirror gets the default branch's tip instead of an unborn branch. It changes no
// other ref.
func (r *Runner) SetHead(ctx context.Context, gitDir string, o OID) error {
	_, err := r.Run(ctx, gitDir, nil, "update-ref", "--no-deref", "HEAD", string(o))
	return err
}
