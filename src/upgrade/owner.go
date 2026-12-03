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
// and if so returns the command that upgrades it. Homebrew keeps its files under
// Cellar/ahto/<version>/; dpkg lists the files of the ahto package in <dpkgInfo>/ahto.list,
// compared after symlinks on both sides (usrmerge lists /bin/ahto for /usr/bin/ahto).
// Replacing either file behind the manager's back leaves its records wrong.
func PackageManaged(exe, dpkgInfo string) (cmd string, ok bool) {
	exe = filepath.Clean(exe)
	parts := strings.Split(filepath.ToSlash(exe), "/")
	for i, p := range parts {
		// Cellar/ahto/<version>/<file>: a bare Cellar directory of a user is not Homebrew.
		if p == "Cellar" && i+3 < len(parts) && parts[i+1] == "ahto" {
			return "brew upgrade ahto", true
		}
	}
	exe = resolved(exe)
	f, err := os.Open(filepath.Join(dpkgInfo, "ahto.list"))
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if resolved(strings.TrimSpace(s.Text())) == exe {
			return "sudo apt upgrade ahto", true
		}
	}
	return "", false
}

// resolved cleans p and follows its symlinks; a path that does not exist stays as cleaned.
func resolved(p string) string {
	p = filepath.Clean(p)
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}
