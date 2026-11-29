package adapters_test

import (
	"errors"
	"io/fs"
	"os"
	"testing"

	"github.com/inorbithr/ahto/src/adapters"
)

// WriteOnce writes a new name, refuses one already there and leaves no temporary file.
func TestWriteOnce(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	if err := adapters.WriteOnce(root, "lock", []byte("a")); err != nil {
		t.Fatal(err)
	}
	if err := adapters.WriteOnce(root, "lock", []byte("b")); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("second: %v", err)
	}
	if b, err := root.ReadFile("lock"); err != nil || string(b) != "a" {
		t.Fatalf("lock %q: %v", b, err)
	}
	if names, _ := fs.Glob(root.FS(), "*"); len(names) != 1 {
		t.Fatalf("files %v", names)
	}
}
