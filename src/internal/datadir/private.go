package datadir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Private makes dir 0700 when it is missing, and refuses it when it is not a folder of
// this user's alone: one another user owns, or one whose group or others have any
// access (mode bits 0o077). A file in a private folder stays private whatever its own
// mode, which matters for files a library makes with the umask's mode, such as a
// DuckDB write-ahead log that is deleted at each checkpoint and made again. On Windows,
// where modes do not hold permissions, it only makes the folder.
func Private(dir string) error {
	fi, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		fi, err = os.Stat(dir)
	}
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	if !modesHold {
		return nil
	}
	if !ownedByMe(fi) {
		return fmt.Errorf("folder %s belongs to another user; use a folder of your own", dir)
	}
	if perm := fi.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("folder %s is open to others (mode %#o); chmod 700 it or use a private folder", dir, perm)
	}
	return nil
}

// Within reports whether path is dir or below it, after making both absolute and
// following the symbolic links of the parts that exist. An empty path or dir is never
// within.
func Within(path, dir string) bool {
	if path == "" || dir == "" {
		return false
	}
	p, d := resolve(path), resolve(dir)
	rel, err := filepath.Rel(d, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// resolve is p absolute and clean, with the symbolic links of its longest existing
// prefix followed.
func resolve(p string) string {
	p, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	var rest []string
	for q := p; ; q = filepath.Dir(q) {
		if r, err := filepath.EvalSymlinks(q); err == nil {
			return filepath.Join(append([]string{r}, rest...)...)
		}
		if filepath.Dir(q) == q {
			return p
		}
		rest = append([]string{filepath.Base(q)}, rest...)
	}
}

// Real resolves p through symlinks when it exists, else returns p unchanged: a path that
// does not exist cannot be read, and the lexical compare still applies.
func Real(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}
