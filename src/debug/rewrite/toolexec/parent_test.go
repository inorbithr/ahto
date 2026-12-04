package toolexec

import (
	"os"
	"path/filepath"
	"testing"
)

// TestReplacedModuleNotSelected: with the main module's directory known (from the parent go
// command), a package of a module pulled in with a local replace is not rewritten on an
// empty package list, while the main module's own packages are (#784).
func TestReplacedModuleNotSelected(t *testing.T) {
	base := t.TempDir()
	write := func(rel, body string) string {
		p := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("app/go.mod", "module example.com/app\n")
	own := write("app/svc/svc.go", "package svc\n")
	dep := write("dep/pkg/pkg.go", "package pkg\n")
	write("dep/go.mod", "module example.com/dep\n")

	// Without the main module directory the replaced module looks like the main one.
	if got, _ := Selected(Config{}, []string{dep}); !got {
		t.Fatal("setup: the replaced module is expected to be selected without a directory")
	}
	c := Config{Dir: moduleRootAbove(filepath.Join(base, "app", "svc"))}
	if c.Dir != filepath.Join(base, "app") {
		t.Fatalf("module root %q", c.Dir)
	}
	if got, path := Selected(c, []string{own}); !got || path != "example.com/app/svc" {
		t.Errorf("own package: %v %q", got, path)
	}
	if got, _ := Selected(c, []string{dep}); got {
		t.Error("a replaced module is selected")
	}
}

func TestParentDir(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if got := parentDir(os.Getpid()); got == "" {
		t.Skip("no way to read a process directory here")
	} else if r1, r2 := realpath(got), realpath(wd); r1 != r2 {
		t.Fatalf("parentDir %q, want %q", got, wd)
	}
	if root := moduleRootAbove(wd); root == "" || !fileExists(filepath.Join(root, "go.mod")) {
		t.Fatalf("module root %q", root)
	}
	if got := WithParentModule(Config{Dir: "/x"}); got.Dir != "/x" {
		t.Fatal("an explicit directory was replaced")
	}
}

func realpath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }
