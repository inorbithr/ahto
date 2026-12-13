package upgrade

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/internal/datadir"
)

// Found is one ahto on PATH.
type Found struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

// OnPath lists every ahto executable in the directories of pathEnv, first the one a shell
// runs, each file once (a link to a file already listed is skipped). Version is what
// version says about the file. Lookups only: nothing here calls a package manager.
func OnPath(pathEnv string, version func(path string) string) []Found {
	name := "ahto"
	if runtime.GOOS == "windows" {
		name = "ahto.exe"
	}
	var out []Found
	seen := map[string]bool{}
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 && runtime.GOOS != "windows" {
			continue
		}
		real := datadir.Real(p)
		if seen[real] {
			continue
		}
		seen[real] = true
		out = append(out, Found{Path: p, Version: version(p)})
	}
	return out
}

// BinaryVersion asks the ahto at path for its version (`path --version`, "ahto version v0.2.4").
// It is "unknown" when the file does not answer in a few seconds.
func BinaryVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, path, "--version").Output() //nolint:gosec // a file on the user's PATH named ahto
	if err != nil {
		return "unknown"
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return "unknown"
	}
	return f[len(f)-1]
}
