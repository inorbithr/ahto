package upgrade

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/internal/datadir"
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
	exe = datadir.Real(exe)
	f, err := os.Open(filepath.Join(dpkgInfo, "ahto.list"))
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	for s.Scan() {
		if datadir.Real(filepath.Clean(strings.TrimSpace(s.Text()))) == exe {
			return "sudo apt upgrade ahto", true
		}
	}
	return "", false
}

// NotOurs says why a dev build must not replace the ahto at exe, whose version string is
// version: a package manager owns it, it is a release (stable, edge or a release candidate), or the version cannot
// be read (a binary that will not run, a wrapper script): when it cannot tell what the file
// is, it does not replace it. scripts/install.sh asks it through `ahto install-check`. Only
// a readable build from source, which is ours, may be replaced.
func NotOurs(exe, version, dpkgInfo string) (why string, ok bool) {
	if cmd, managed := PackageManaged(exe, dpkgInfo); managed {
		return "a package manager owns it (update it with `" + cmd + "`)", true
	}
	if IsTag(version) {
		return "it is release " + version, true
	}
	if version == Unknown || version == "" {
		return "cannot tell what it is: `--version` gave no answer", true
	}
	return "", false
}
