package p2p

import (
	"os"
	"path/filepath"
	"testing"
)

// RemoveNew takes back what came after the mark and nothing else; when anything is unsure it
// removes nothing and says so.
func TestDirMark(t *testing.T) {
	write := func(t *testing.T, path string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	there := func(path string) bool { _, err := os.Lstat(path); return err == nil }

	t.Run("new and old", func(t *testing.T) {
		dir := t.TempDir()
		old, outside := write(t, filepath.Join(dir, "Home.key")), write(t, filepath.Join(t.TempDir(), "out.key"))
		m := MarkDir(dir)
		made, folder := write(t, filepath.Join(dir, "home.log")), write(t, filepath.Join(dir, "auth", "log"))
		err := m.RemoveNew(old, filepath.Join(dir, "home.key"), outside, "", dir, made, filepath.Dir(folder), filepath.Join(dir, "never"))
		if err != nil || !there(old) || !there(outside) || there(made) || there(filepath.Dir(folder)) {
			t.Errorf("err %v: old %v, outside %v, made %v, folder %v", err, there(old), there(outside), there(made), there(folder))
		}
	})
	t.Run("the folder is a link", func(t *testing.T) {
		real, dir := t.TempDir(), filepath.Join(t.TempDir(), "keys")
		if err := os.Symlink(real, dir); err != nil {
			t.Fatal(err)
		}
		old := write(t, filepath.Join(dir, "home.key"))
		m := MarkDir(dir)
		made := write(t, filepath.Join(dir, "home.log"))
		if err := m.RemoveNew(old, made); err != nil || !there(old) || there(made) {
			t.Errorf("err %v: old %v, made %v", err, there(old), there(made))
		}
		// The link points somewhere else now: whose files those are is not known.
		m = MarkDir(dir)
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(t.TempDir(), dir); err != nil {
			t.Fatal(err)
		}
		if made = write(t, filepath.Join(dir, "home.log")); m.RemoveNew(made) == nil || !there(made) {
			t.Error("removed from another folder")
		}
	})
	t.Run("behind a link inside", func(t *testing.T) {
		dir := t.TempDir()
		old := write(t, filepath.Join(dir, "real", "home.key"))
		if err := os.Symlink("real", filepath.Join(dir, "sub")); err != nil {
			t.Fatal(err)
		}
		m := MarkDir(dir)
		if err := m.RemoveNew(filepath.Join(dir, "sub", "home.key")); err == nil || !there(old) {
			t.Errorf("err %v, old there %v", err, there(old))
		}
	})
	t.Run("no folder yet", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "keys")
		m := MarkDir(dir)
		if err := m.RemoveNew(filepath.Join(dir, "a")); err != nil {
			t.Error(err)
		}
		if made := write(t, filepath.Join(dir, "a")); m.RemoveNew(made) != nil || there(made) {
			t.Error("the first file of a new folder stayed")
		}
	})
	t.Run("not read whole", func(t *testing.T) {
		dir := t.TempDir()
		shut := filepath.Dir(write(t, filepath.Join(dir, "shut", "home.key")))
		if err := os.Chmod(shut, 0); err != nil {
			t.Fatal(err)
		}
		m := MarkDir(dir)
		if err := os.Chmod(shut, 0o700); err != nil { //nolint:gosec // a folder needs x
			t.Fatal(err)
		}
		if os.Geteuid() == 0 {
			t.Skip("root reads every folder")
		}
		made := write(t, filepath.Join(dir, "made"))
		if err := m.RemoveNew(made); err == nil || !there(made) {
			t.Errorf("an unsure mark removed: %v", err)
		}
		if err := MarkDir("").RemoveNew(made); err == nil || !there(made) {
			t.Errorf("a mark of no folder removed: %v", err)
		}
	})
}
