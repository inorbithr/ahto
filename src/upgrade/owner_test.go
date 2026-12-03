package upgrade

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPackageManaged(t *testing.T) {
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
