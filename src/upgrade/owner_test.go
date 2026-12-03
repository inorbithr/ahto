package upgrade

import (
	"os"
	"path/filepath"
	"testing"
)

func TestUpgradePackageManaged(t *testing.T) {
	dpkg := t.TempDir()
	if err := os.WriteFile(filepath.Join(dpkg, "ahto.list"), []byte("/.\n/usr\n/usr/bin\n/usr/bin/ahto\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	none := t.TempDir() // a dpkg directory with no ahto.list
	for _, k := range []struct {
		what, exe, dpkg, cmd string
	}{
		{"brew arm", "/opt/homebrew/Cellar/ahto/0.1.6/bin/ahto", none, "brew upgrade ahto"},
		{"brew intel", "/usr/local/Cellar/ahto/0.1.6/bin/ahto", none, "brew upgrade ahto"},
		{"brew linux", "/home/linuxbrew/.linuxbrew/Cellar/ahto/0.1.6/bin/ahto", none, "brew upgrade ahto"},
		{"brew link is not resolved", "/opt/homebrew/bin/ahto", none, ""},
		{"user dir named Cellar", "/home/u/Cellar/bin/ahto", none, ""},
		{"Cellar without ahto", "/opt/homebrew/Cellar/other/1.0/bin/ahto", none, ""},
		{"Cellar/ahto without version dir", "/opt/homebrew/Cellar/ahto", none, ""},
		{"cellar only as a name part", "/home/u/Cellars/ahto", none, ""},
		{"apt", "/usr/bin/ahto", dpkg, "sudo apt upgrade ahto"},
		{"apt unclean path", "/usr//bin/ahto", dpkg, "sudo apt upgrade ahto"},
		{"dpkg does not list it", "/home/u/.local/bin/ahto", dpkg, ""},
		{"no dpkg", "/usr/bin/ahto", filepath.Join(none, "missing"), ""},
		{"script install", "/home/u/.local/bin/ahto", none, ""},
	} {
		t.Run(k.what, func(t *testing.T) {
			cmd, ok := PackageManaged(k.exe, k.dpkg)
			if cmd != k.cmd || ok != (k.cmd != "") {
				t.Errorf("PackageManaged = %q, %v; want %q", cmd, ok, k.cmd)
			}
		})
	}
}

// A package that lists /bin/ahto must match the resolved /usr/bin/ahto on a usrmerge layout.
func TestUpgradePackageManagedUsrmerge(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "usr", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(root, "usr", "bin", "ahto")
	if err := os.WriteFile(real, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("usr/bin", filepath.Join(root, "bin")); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	dpkg := t.TempDir()
	list := filepath.Join(root, "bin", "ahto") + "\n"
	if err := os.WriteFile(filepath.Join(dpkg, "ahto.list"), []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd, ok := PackageManaged(real, dpkg)
	if !ok || cmd != "sudo apt upgrade ahto" {
		t.Errorf("PackageManaged = %q, %v; want the apt command", cmd, ok)
	}
}
