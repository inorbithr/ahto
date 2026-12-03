package upgrade

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// DpkgInfo is where dpkg keeps the file list of each installed package.
const DpkgInfo = "/var/lib/dpkg/info"

// PackageManaged says whether a package manager owns the binary at exe (a resolved path),
// and if so returns the command that upgrades it. Homebrew keeps its files under a Cellar
// directory; dpkg lists the files of the ahto package in <dpkgInfo>/ahto.list. Replacing
// either file behind the manager's back leaves its records wrong.
func PackageManaged(exe, dpkgInfo string) (cmd string, ok bool) {
	exe = filepath.Clean(exe)
	for _, p := range strings.Split(filepath.ToSlash(exe), "/") {
		if p == "Cellar" {
			return "brew upgrade ahto", true
		}
	}
	f, err := os.Open(filepath.Join(dpkgInfo, "ahto.list"))
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if filepath.Clean(strings.TrimSpace(s.Text())) == exe {
			return "sudo apt upgrade ahto", true
		}
	}
	return "", false
}
