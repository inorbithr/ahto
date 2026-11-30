package workspace

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/git"
)

// bundleRef is the one ref a bundle holds. It points at the commit.
const bundleRef = "refs/heads/workspace"

// BaseRef is the ref Unpack keeps on the commit it checked out, so the base stays in
// the folder's repository whatever the run does to HEAD and branches.
const BaseRef = "refs/ahto/base"

// maxHeader bounds the text header of a bundle.
const maxHeader = 64 << 10

// Bundle writes a bundle of the commit rev names in the repository repoDir, with its
// whole history and nothing else, to the absolute path out, and returns the commit's
// id. It reads objects only: the working tree, the index, untracked and ignored files
// never go into it, whatever state they are in. git writes out through a lock file, so
// a reader never sees half a bundle. repoDir is not changed: the one ref a bundle needs
// lives in a throwaway repository that borrows repoDir's objects.
func (w *Workspace) Bundle(ctx context.Context, repoDir, rev, out string) (git.OID, error) {
	if !filepath.IsAbs(out) {
		return "", fmt.Errorf("workspace: bundle path %q is not absolute", out)
	}
	r, err := w.open(ctx, repoDir)
	if err != nil {
		return "", err
	}
	oid, err := w.commit(ctx, r, rev)
	if err != nil {
		return "", err
	}
	tmp, done, err := tempDir()
	if err != nil {
		return "", err
	}
	defer done()
	bare := filepath.Join(tmp, "bundle.git")
	if _, err := w.git.Run(ctx, "", nil, "init", "-q", "--bare", "--template=", "--object-format="+r.format.String(), bare); err != nil {
		return "", err
	}
	alt := filepath.Join(bare, "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(alt), 0o700); err != nil {
		return "", err
	}
	if err := os.WriteFile(alt, []byte(filepath.ToSlash(r.objects)+"\n"), 0o600); err != nil {
		return "", err
	}
	if _, err := w.git.Run(ctx, bare, nil, "update-ref", bundleRef, string(oid)); err != nil {
		return "", err
	}
	if _, err := w.git.Run(ctx, bare, nil, "bundle", "create", "-q", out, bundleRef); err != nil {
		return "", err
	}
	return oid, nil
}

// Unpack checks the bundle at the absolute path bundle and checks its commit out,
// detached, in dir, and returns the commit's id. dir must be empty or absent. The
// bundle must hold exactly one ref and a complete history; every object is checked
// (index-pack --strict) before anything is checked out. When Unpack fails, dir is left
// empty.
func (w *Workspace) Unpack(ctx context.Context, bundle, dir string) (oid git.OID, err error) {
	if !filepath.IsAbs(bundle) || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("workspace: %q and %q must be absolute paths", bundle, dir)
	}
	if err := emptyDir(dir); err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			clearDir(dir)
		}
	}()
	f, err := os.Open(bundle) //nolint:gosec // the caller names the bundle
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	br := bufio.NewReader(io.LimitReader(f, maxHeader))
	h, err := readHeader(br)
	if err != nil {
		return "", err
	}
	if _, err := w.git.Run(ctx, "", nil, "init", "-q", "--template=", "--object-format="+h.format.String(), dir); err != nil {
		return "", err
	}
	if _, err := w.git.Run(ctx, "", nil, "-C", dir, "bundle", "verify", "-q", bundle); err != nil {
		return "", fmt.Errorf("%w: %w", ErrBadBundle, err)
	}
	// The pack starts right after the header; index-pack checks every object in it.
	if _, err := f.Seek(h.size, io.SeekStart); err != nil {
		return "", err
	}
	if _, err := w.git.Run(ctx, "", f, "-C", dir, "index-pack", "--stdin", "--strict"); err != nil {
		return "", fmt.Errorf("%w: %w", ErrBadBundle, err)
	}
	if _, err := w.git.Run(ctx, "", nil, "-C", dir, "update-ref", BaseRef, string(h.oid)); err != nil {
		return "", fmt.Errorf("%w: %w", ErrBadBundle, err)
	}
	if _, err := w.git.Run(ctx, "", nil, "-C", dir, "checkout", "-q", "--detach", string(h.oid)); err != nil {
		return "", err
	}
	return h.oid, nil
}

// header is what Unpack reads from a bundle's text header.
type header struct {
	format git.Format
	oid    git.OID
	// size is the length of the header in bytes: the pack starts there.
	size int64
}

// readHeader reads a v2 or v3 bundle header: the signature, v3 capabilities (only
// @object-format), no prerequisites and exactly one ref, up to the empty line.
func readHeader(r *bufio.Reader) (header, error) {
	h := header{format: git.SHA1}
	bad := func(format string, a ...any) (header, error) {
		return header{}, fmt.Errorf("%w: %s", ErrBadBundle, fmt.Sprintf(format, a...))
	}
	line := func() (string, error) {
		s, err := r.ReadString('\n')
		h.size += int64(len(s))
		if err != nil {
			if errors.Is(err, io.EOF) {
				return "", errors.New("the header has no end")
			}
			return "", err
		}
		return strings.TrimSuffix(s, "\n"), nil
	}
	sig, err := line()
	if err != nil {
		return bad("%v", err)
	}
	v3 := sig == "# v3 git bundle"
	if !v3 && sig != "# v2 git bundle" {
		return bad("signature %q is not a v2 or v3 git bundle", sig)
	}
	var refs []string
	for {
		l, err := line()
		if err != nil {
			return bad("%v", err)
		}
		switch {
		case l == "":
			if len(refs) != 1 {
				return bad("it holds %d refs, want 1", len(refs))
			}
			return h, nil
		case strings.HasPrefix(l, "@"):
			v, ok := strings.CutPrefix(l, "@object-format=")
			if !v3 || !ok {
				return bad("capability %q is not supported", l)
			}
			if h.format, err = git.ParseFormat(v); err != nil {
				return bad("%v", err)
			}
		case strings.HasPrefix(l, "-"):
			return bad("it needs commits it does not hold (%s)", l)
		default:
			id, name, _ := strings.Cut(l, " ")
			oid, f, err := git.ParseOID(id)
			if err != nil || f != h.format {
				return bad("ref line %q", l)
			}
			h.oid = oid
			refs = append(refs, name)
		}
	}
}

// emptyDir checks that dir is an empty folder, or creates it when it is absent.
func emptyDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(dir, 0o750)
	}
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("%w: %s", ErrNotEmpty, dir)
	}
	return nil
}

// clearDir removes everything in dir, which Unpack found empty.
func clearDir(dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(dir, e.Name()))
	}
}
