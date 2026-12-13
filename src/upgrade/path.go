package upgrade

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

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
		out = append(out, Found{Path: Clean(p), Version: Clean(version(p))})
	}
	return out
}

// Unknown is what BinaryVersion says when the file does not answer.
const Unknown = "unknown"

// maxVersionOutput caps what BinaryVersion keeps of a program's output: a version is a line.
const maxVersionOutput = 4 << 10

// capWriter keeps the first max bytes written and drops the rest, reporting every write as
// done so the program is never blocked on a full pipe.
type capWriter struct {
	buf []byte
	max int
}

func (w *capWriter) Write(p []byte) (int, error) {
	if room := w.max - len(w.buf); room > 0 {
		w.buf = append(w.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

// Clean drops control characters (escape sequences, newlines) from s, so a path or a version
// read from a file on PATH cannot move the cursor or fake a line when it is printed.
func Clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

// BinaryVersion asks the ahto at path for its version (`path --version`, "ahto version v0.2.4").
// It is Unknown when the file fails to run, exits non-zero, prints nothing or does not answer
// in a few seconds; a child that keeps the pipe open is cut loose a second after, and only the
// first 4 KB of output is read. The version is stripped of control characters.
func BinaryVersion(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out := &capWriter{max: maxVersionOutput}
	cmd := exec.CommandContext(ctx, path, "--version") //nolint:gosec // a file on the user's PATH named ahto
	cmd.Stdout = out
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil && !errors.Is(err, exec.ErrWaitDelay) { // ErrWaitDelay: it exited 0, a child kept the pipe
		return Unknown
	}
	f := strings.Fields(Clean(strings.ReplaceAll(string(out.buf), "\n", " ")))
	if len(f) == 0 {
		return Unknown
	}
	return f[len(f)-1]
}
