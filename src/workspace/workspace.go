package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// DefaultMaxPatch is the largest patch Patch returns and Apply takes when New is given
// no cap: 64 MiB.
const DefaultMaxPatch = 64 << 20

var (
	// ErrNotEmpty is an Unpack into a folder that holds anything.
	ErrNotEmpty = errors.New("workspace: the folder is not empty")
	// ErrBadBundle is a bundle that is not one complete bundle of one commit.
	ErrBadBundle = errors.New("workspace: not a usable bundle")
	// ErrPatchTooLarge is a patch over the cap.
	ErrPatchTooLarge = errors.New("workspace: the patch is too large")
	// ErrHeadMoved is an Apply on a repository whose HEAD is not the base.
	ErrHeadMoved = errors.New("workspace: HEAD is not the base")
	// ErrDirty is an Apply on a repository with changes to tracked files.
	ErrDirty = errors.New("workspace: the repository has uncommitted changes")
	// ErrDoesNotApply is a patch git cannot apply to the base or to the working tree.
	ErrDoesNotApply = errors.New("workspace: the patch does not apply")
	// ErrUnsafe is a patch that would write outside the repository, into .git, a
	// submodule, or a symbolic link that leads out, or would add, change, delete or
	// rename a .gitattributes, .gitmodules or .lfsconfig file.
	ErrUnsafe = errors.New("workspace: the patch is unsafe")
)

// Workspace bundles, unpacks, diffs and applies with one git runner. It is safe for
// concurrent use on different folders.
type Workspace struct {
	git      *git.Runner
	maxPatch int64
}

// New returns a Workspace that runs git with r, a runner for local work, and caps a
// patch at maxPatch bytes (DefaultMaxPatch when it is not positive).
func New(r *git.Runner, maxPatch int64) *Workspace {
	if maxPatch <= 0 {
		maxPatch = DefaultMaxPatch
	}
	return &Workspace{git: r, maxPatch: maxPatch}
}

// repo is a repository with a working tree, as rev-parse sees it.
type repo struct {
	// top is the working tree; gitDir its git folder; objects its object store.
	top, gitDir, objects string
	format               git.Format
}

// open checks that dir is an absolute path to the top of a working tree and returns
// it. git finds the repository from dir; a dir inside another repository is refused,
// not taken for it.
func (w *Workspace) open(ctx context.Context, dir string) (repo, error) {
	if !filepath.IsAbs(dir) {
		return repo{}, fmt.Errorf("workspace: %q is not an absolute path", dir)
	}
	out, err := w.git.Run(ctx, "", nil, "-C", dir, "rev-parse", "--path-format=absolute",
		"--show-toplevel", "--absolute-git-dir", "--git-path", "objects", "--show-object-format")
	if err != nil {
		return repo{}, fmt.Errorf("workspace: %s is not a git working tree: %w", dir, err)
	}
	f := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(f) != 4 {
		return repo{}, fmt.Errorf("workspace: rev-parse in %s printed %q", dir, out)
	}
	format, err := git.ParseFormat(f[3])
	if err != nil {
		return repo{}, err
	}
	r := repo{top: filepath.Clean(filepath.FromSlash(f[0])), gitDir: filepath.FromSlash(f[1]), objects: filepath.FromSlash(f[2]), format: format}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return repo{}, err
	}
	if !samePath(real, r.top) {
		return repo{}, fmt.Errorf("workspace: %s is inside the repository %s, not its top", dir, r.top)
	}
	return r, nil
}

// samePath compares two cleaned paths, without case on Windows.
func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if filepath.Separator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// commit resolves rev in r to a full commit id.
func (w *Workspace) commit(ctx context.Context, r repo, rev string) (git.OID, error) {
	out, err := w.git.Run(ctx, "", nil, "-C", r.top, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("workspace: %q is not a commit in %s: %w", rev, r.top, err)
	}
	oid, _, err := git.ParseOID(strings.TrimSpace(string(out)))
	return oid, err
}

// base checks that base is a full id of a commit in r.
func (w *Workspace) base(ctx context.Context, r repo, base git.OID) error {
	if _, f, err := git.ParseOID(string(base)); err != nil {
		return err
	} else if f != r.format {
		return fmt.Errorf("workspace: base %s is a %s id, the repository uses %s", base, f, r.format)
	}
	got, err := w.commit(ctx, r, string(base))
	if err != nil {
		return err
	}
	if got != base {
		return fmt.Errorf("workspace: base %s is not a commit", base)
	}
	return nil
}

// tempDir makes a private folder for throwaway files and returns it with its cleanup.
func tempDir() (string, func(), error) {
	d, err := os.MkdirTemp("", "ahto-workspace-")
	if err != nil {
		return "", nil, err
	}
	return d, func() { _ = os.RemoveAll(d) }, nil
}
