package workspace

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// diffArgs make the patch the same whatever the folder's config says: full ids, binary
// contents, three lines of context, renames found, fixed a/ and b/ prefixes, paths from
// the top, no colour, no external diff and no text conversion.
var diffArgs = []string{
	"diff", "--cached", "--binary", "--full-index", "-U3", "--find-renames",
	"--src-prefix=a/", "--dst-prefix=b/", "--no-relative", "--no-color", "--no-ext-diff", "--no-textconv",
}

// Patch returns everything that changed in the working tree dir against the commit
// base, as a patch `git apply` takes: changed, new, deleted and renamed files, binary
// contents and mode changes, and commits made in dir since base. New files count
// whether git tracks them or not; files .gitignore ignores do not. The folder's index
// is not touched: the changes are staged in a throwaway one. An empty patch means
// nothing changed. A patch over the cap is refused with ErrPatchTooLarge.
//
// Staging runs the filters (filter.<name>.clean) the folder's .git/config names, and git has no
// switch for them. Before this reads a folder an agent worked in, it must refuse a config with a
// filter.* setting or run in the sandbox. Nothing calls it on such a folder today.
func (w *Workspace) Patch(ctx context.Context, dir string, base git.OID) ([]byte, error) {
	r, err := w.open(ctx, dir)
	if err != nil {
		return nil, err
	}
	if err := w.base(ctx, r, base); err != nil {
		return nil, err
	}
	tmp, done, err := tempDir()
	if err != nil {
		return nil, err
	}
	defer done()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	// The index starts at base, so a file base tracks although .gitignore names it
	// stays tracked and is not seen as deleted.
	if _, err := w.git.RunEnv(ctx, "", nil, env, "-C", r.top, "read-tree", string(base)); err != nil {
		return nil, err
	}
	if _, err := w.git.RunEnv(ctx, "", nil, env, "-C", r.top, "add", "-A"); err != nil {
		return nil, err
	}
	// git writes the patch to a file, so an oversized one is seen by its size before it
	// is read into memory.
	out := filepath.Join(tmp, "patch")
	args := append(append([]string{"-C", r.top}, diffArgs...), "--output="+out, string(base), "--")
	if _, err := w.git.RunEnv(ctx, "", nil, env, args...); err != nil {
		return nil, err
	}
	st, err := os.Stat(out)
	if err != nil {
		return nil, err
	}
	if st.Size() > w.maxPatch {
		return nil, fmt.Errorf("%w: %d bytes, the cap is %d", ErrPatchTooLarge, st.Size(), w.maxPatch)
	}
	return os.ReadFile(out) //nolint:gosec // our own temporary file
}

// Apply applies patch, made by Patch against base, to the working tree and index of
// the repository repoDir. It refuses, and changes nothing, when HEAD is not base, when
// tracked files have changes, when the patch is over the cap, does not apply, or is
// unsafe (see ErrUnsafe), and when the result would overwrite an untracked file.
//
// The patch is applied once, to a throwaway index at base, and the tree that comes out
// is checked path by path. Only then is that tree checked out over base with
// `read-tree -m -u`, which checks every file before it writes one. The result is staged,
// not committed: the user reviews it with `git diff --cached` and commits it, or drops
// it with `git reset --hard`.
func (w *Workspace) Apply(ctx context.Context, repoDir string, base git.OID, patch []byte) error {
	return w.ApplyIn(ctx, repoDir, base, patch, Scope{})
}

// ApplyIn is Apply that also refuses, with ErrOutOfScope and before anything is written,
// a patch that changes a path outside scope (ParseScope); the zero Scope is Apply.
func (w *Workspace) ApplyIn(ctx context.Context, repoDir string, base git.OID, patch []byte, scope Scope) error {
	if int64(len(patch)) > w.maxPatch {
		return fmt.Errorf("%w: %d bytes, the cap is %d", ErrPatchTooLarge, len(patch), w.maxPatch)
	}
	r, err := w.open(ctx, repoDir)
	if err != nil {
		return err
	}
	if err := w.base(ctx, r, base); err != nil {
		return err
	}
	head, err := w.commit(ctx, r, "HEAD")
	if err != nil {
		return err
	}
	if head != base {
		return fmt.Errorf("%w: HEAD is %s, the patch is against %s", ErrHeadMoved, head, base)
	}
	status, err := w.git.Run(ctx, "", nil, "-C", r.top, "status", "--porcelain", "--untracked-files=no", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(status)) > 0 {
		return fmt.Errorf("%w: commit or stash them first:\n%s", ErrDirty, status)
	}
	if len(patch) == 0 {
		return nil
	}
	tmp, done, err := tempDir()
	if err != nil {
		return err
	}
	defer done()
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(tmp, "index")}
	if _, err := w.git.RunEnv(ctx, "", nil, env, "-C", r.top, "read-tree", string(base)); err != nil {
		return err
	}
	if _, err := w.git.RunEnv(ctx, "", bytes.NewReader(patch), env, "-C", r.top,
		"apply", "--cached", "-p1", "--whitespace=nowarn", "--no-ignore-whitespace", "--no-recount"); err != nil {
		return fmt.Errorf("%w: %w", ErrDoesNotApply, err)
	}
	out, err := w.git.RunEnv(ctx, "", nil, env, "-C", r.top, "write-tree")
	if err != nil {
		return err
	}
	tree, _, err := git.ParseOID(strings.TrimSpace(string(out)))
	if err != nil {
		return err
	}
	if err := w.check(ctx, r, base, tree, scope); err != nil {
		return err
	}
	if _, err := w.git.Run(ctx, "", nil, "-C", r.top, "update-index", "-q", "--refresh"); err != nil {
		return err
	}
	if _, err := w.git.Run(ctx, "", nil, "-C", r.top, "read-tree", "-m", "-u", string(base), string(tree)); err != nil {
		return fmt.Errorf("%w: %w", ErrDoesNotApply, err)
	}
	return nil
}
