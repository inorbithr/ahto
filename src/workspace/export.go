package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// Export checks the commit rev names in the repository src (bare, as the lake's mirrors
// are, or with a working tree) out, detached, in dir, and returns the commit's id. dir
// must be empty or absent. The new repository copies no object: it borrows src's through
// objects/info/alternates, as Bundle's throwaway repository does, so the whole history is
// there (gitleaks and `ahto check mtime` read it) for the cost of a checkout. Its config,
// hooks and refs are its own: nothing of src's config, remotes or credentials comes along,
// and what is committed in dir stays in dir. BaseRef points at the commit. src must keep
// its objects while dir is used. When Export fails, dir is left empty.
func (w *Workspace) Export(ctx context.Context, src, rev, dir string) (oid git.OID, err error) {
	if !filepath.IsAbs(src) || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("workspace: %q and %q must be absolute paths", src, dir)
	}
	// git refuses a bare repository it finds by -C (safe.bareRepository=explicit): name it.
	gitDir := src
	if fi, err := os.Stat(filepath.Join(src, ".git")); err == nil && fi.IsDir() {
		gitDir = filepath.Join(src, ".git")
	}
	out, err := w.git.Run(ctx, gitDir, nil, "rev-parse", "--path-format=absolute",
		"--git-path", "objects", "--show-object-format")
	if err != nil {
		return "", fmt.Errorf("workspace: %s is not a git repository: %w", src, err)
	}
	f := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(f) != 2 {
		return "", fmt.Errorf("workspace: rev-parse in %s printed %q", src, out)
	}
	format, err := git.ParseFormat(f[1])
	if err != nil {
		return "", err
	}
	out, err = w.git.Run(ctx, gitDir, nil, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("workspace: %q is not a commit in %s: %w", rev, src, err)
	}
	if oid, _, err = git.ParseOID(strings.TrimSpace(string(out))); err != nil {
		return "", err
	}
	if err := emptyDir(dir); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			clearDir(dir)
		}
	}()
	if _, err := w.git.Run(ctx, "", nil, "init", "-q", "--template=", "--object-format="+format.String(), dir); err != nil {
		return "", err
	}
	alt := filepath.Join(dir, ".git", "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(alt), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(alt, []byte(filepath.ToSlash(f[0])+"\n"), 0o600); err != nil {
		return "", err
	}
	if _, err := w.git.Run(ctx, "", nil, "-C", dir, "update-ref", BaseRef, string(oid)); err != nil {
		return "", err
	}
	if _, err := w.git.Run(ctx, "", nil, "-C", dir, "checkout", "-q", "--detach", string(oid)); err != nil {
		return "", err
	}
	return oid, nil
}
