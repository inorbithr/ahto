package p2p

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// DirMark is what a folder held at one moment, so that what a later call added can be taken
// back without touching anything older. It is unsure about a folder it could not read whole,
// and an unsure mark removes nothing: a file left behind does no harm, a lost key does.
type DirMark struct {
	dir  string
	self os.FileInfo     // the folder, nil when there was none
	had  map[string]bool // each name in it, in lower case: some file systems do not tell case apart
	err  error           // why the mark is unsure
}

// MarkDir reads the names under dir, through the same os.Root the removal uses: a dir that is
// itself a link is followed by both or by neither.
func MarkDir(dir string) *DirMark {
	m := &DirMark{had: map[string]bool{}}
	if m.dir, m.err = filepath.Abs(dir); dir == "" || m.err != nil {
		m.err = errors.Join(errors.New("no folder is named"), m.err)
		return m
	}
	root, err := os.OpenRoot(m.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return m
	}
	if err != nil {
		m.err = err
		return m
	}
	defer func() { _ = root.Close() }()
	if m.self, m.err = root.Stat("."); m.err != nil {
		return m
	}
	m.err = fs.WalkDir(root.FS(), ".", func(name string, _ fs.DirEntry, err error) error {
		m.had[strings.ToLower(filepath.FromSlash(name))] = true
		return err
	})
	return m
}

// RemoveNew removes each of paths that the folder holds now and did not hold at the mark: a
// file, or a folder with what is in it. It answers an error, and leaves the path, for one it
// is not sure about: the mark is unsure, the folder is another one now, or the way to the path
// goes through a link. A path outside the folder is never touched.
func (m *DirMark) RemoveNew(paths ...string) error {
	if m.err != nil {
		return fmt.Errorf("nothing was removed: the folder was not read whole before: %w", m.err)
	}
	root, err := os.OpenRoot(m.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("nothing was removed: %w", err)
	}
	defer func() { _ = root.Close() }()
	if self, err := root.Stat("."); err != nil || m.self != nil && !os.SameFile(self, m.self) {
		return errors.Join(errors.New("nothing was removed: the folder is another one now"), err)
	}
	var errs []error
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if p == "" || err != nil {
			continue
		}
		rel, err := filepath.Rel(m.dir, abs)
		if err != nil || rel == "." || !filepath.IsLocal(rel) || m.had[strings.ToLower(rel)] {
			continue
		}
		switch ok, err := plainPath(root, rel); {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil || !ok:
			errs = append(errs, errors.Join(fmt.Errorf("%s stays: it is a link, or behind one", rel), err))
		default:
			errs = append(errs, root.RemoveAll(rel))
		}
	}
	return errors.Join(errs...)
}

// plainPath reports whether rel is a file or folder that is reached through folders only.
func plainPath(root *os.Root, rel string) (bool, error) {
	for i, r := range rel + string(filepath.Separator) {
		if r != filepath.Separator {
			continue
		}
		fi, err := root.Lstat(rel[:i])
		if err != nil {
			return false, err
		}
		if last := i == len(rel); !fi.IsDir() && (!last || !fi.Mode().IsRegular()) {
			return false, nil
		}
	}
	return true, nil
}
