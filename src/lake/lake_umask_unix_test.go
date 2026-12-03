//go:build !windows

package lake

import (
	"io/fs"
	"path/filepath"
	"syscall"
	"testing"
)

// A second user reads the lake through a group (the bundle timer, RFC 0044): every file a
// crawl leaves must be group-readable and every folder group-traversable, under the
// service's UMask=0027. The lock file stays owner-only.
func TestLakeIsGroupReadable(t *testing.T) {
	old := syscall.Umask(0o027)
	defer syscall.Umask(old)
	s := settings(t)
	l := OpenWrite(t, s)
	if err := publishRows(t, l, 3); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	files := 0
	err := filepath.WalkDir(s.Dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		perm := info.Mode().Perm()
		switch {
		case d.IsDir() && perm&0o050 != 0o050:
			t.Errorf("%s: mode %v, the group cannot enter it", p, perm)
		case !d.IsDir() && d.Name() != lockFile && perm&0o040 == 0:
			t.Errorf("%s: mode %v, the group cannot read it", p, perm)
		case !d.IsDir():
			files++
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Fatal("no files found in the lake")
	}
}
