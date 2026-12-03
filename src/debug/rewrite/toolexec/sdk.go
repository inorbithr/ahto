package toolexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/inorbithr/ahto/src/debug/rewrite"
)

// sdkExports lists the export data of the probe SDK and of context (the rewriter imports
// both into each package), with their dependencies, from the module at dir.
//
// Every compile and link of a build is its own process, and `go list -export` costs a few
// hundred milliseconds, so the table is kept on disk, under the Go build cache directory,
// keyed by the Go version, the SDK source hash and the build environment (#433). The
// entry has no time limit: a changed SDK file changes the key (#434), and an entry whose
// export file was trimmed from the build cache is listed again.
func sdkExports(dir string) (map[string]string, error) {
	root, _ := moduleOf(Config{}, dir)
	if root == "" {
		return nil, fmt.Errorf("no go.mod above %s", dir)
	}
	key := sha256.Sum256([]byte(root + "|" + goVersion() + "|" + sdkHash(root) + "|" + os.Getenv("GOFLAGS") + "|" + os.Getenv("GOOS") + os.Getenv("GOARCH") + os.Getenv("CGO_ENABLED") + "|" + RewriterVersion))
	cacheDir := exportCacheDir()
	cache := filepath.Join(cacheDir, hex.EncodeToString(key[:12])+".exports")
	if b, err := os.ReadFile(cache); err == nil { //nolint:gosec // a name made from a hash
		if m := parseExports(b); len(m) > 0 && allExist(m) {
			return m, nil
		}
	}
	list, err := goList(context.Background(), root, "-f", "{{if .Export}}{{.ImportPath}}={{.Export}}{{end}}", "-export", "-deps", rewrite.SDKPath, "context")
	if err != nil {
		return nil, err
	}
	if os.MkdirAll(cacheDir, 0o750) == nil {
		tmp := cache + fmt.Sprint(".", os.Getpid())
		if os.WriteFile(tmp, list, 0o600) == nil { //nolint:gosec // a name made from a hash
			_ = os.Rename(tmp, cache) //nolint:gosec // names made from a hash
		}
	}
	return parseExports(list), nil
}

// exportCacheDir is where listed export tables are kept: next to the Go build cache.
func exportCacheDir() string {
	if d := os.Getenv("AHTO_PROBE_CACHE"); d != "" {
		return d
	}
	if d := os.Getenv("GOCACHE"); d != "" && d != "off" {
		return filepath.Join(d, "ahtoprobe")
	}
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "go-build", "ahtoprobe")
	}
	return filepath.Join(os.TempDir(), "ahtoprobe-exports")
}

func allExist(m map[string]string) bool {
	for _, f := range m {
		if _, err := os.Stat(f); err != nil {
			return false
		}
	}
	return true
}

// goroot is the toolchain of the build being wrapped, taken from the tool path go gave
// (GOROOT/pkg/tool/os_arch/compile). Run sets it.
var goroot string

func setToolchain(tool string) {
	if filepath.IsAbs(tool) {
		goroot = filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(tool))))
	}
}

// goVersion is the first line of GOROOT/VERSION, the wrapper's own version when it cannot be read.
func goVersion() string {
	if goroot == "" {
		return runtime.Version()
	}
	b, err := os.ReadFile(filepath.Join(goroot, "VERSION")) //nolint:gosec // the toolchain go named
	if err != nil {
		return runtime.Version()
	}
	l, _, _ := strings.Cut(string(b), "\n")
	return l
}

var (
	hashMu    sync.Mutex
	hashCache = map[string]string{}
)

// sdkHash is a hash of the probe SDK's source (its .go files, not tests) and the module's
// go.mod and go.sum, which pick the SDK's dependencies. Go keys a rewritten package's
// compile on its own files and its imports, and the SDK is not among them, so without
// this a changed SDK would leave rewritten packages cached against the old one (#434).
func sdkHash(root string) string {
	hashMu.Lock()
	defer hashMu.Unlock()
	if h, ok := hashCache[root]; ok {
		return h
	}
	h := sha256.New()
	dir := sdkDir(root)
	_, _ = fmt.Fprintln(h, dir)
	for _, f := range []string{filepath.Join(root, "go.mod"), filepath.Join(root, "go.sum")} {
		hashFile(h, f)
	}
	if dir != "" {
		_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") {
				hashFile(h, p)
			}
			return nil
		})
	}
	sum := hex.EncodeToString(h.Sum(nil))
	hashCache[root] = sum
	return sum
}

func hashFile(h hash.Hash, p string) {
	b, err := os.ReadFile(p) //nolint:gosec // source files of the build
	_, _ = fmt.Fprintf(h, "%s|%d|%v\n", p, len(b), err == nil)
	_, _ = h.Write(b)
}

// sdkDir is the directory of the SDK package: inside the module when the module is the
// one that holds it, else what go reports.
func sdkDir(root string) string {
	_, mod := moduleOf(Config{}, root)
	if rel, ok := strings.CutPrefix(rewrite.SDKPath, mod+"/"); ok && mod != "" {
		if d := filepath.Join(root, filepath.FromSlash(rel)); isDir(d) {
			return d
		}
	}
	out, err := goList(context.Background(), root, "-find", "-f", "{{.Dir}}", rewrite.SDKPath)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func withoutToolexec(flags string) string {
	var keep []string
	for _, f := range strings.Fields(flags) {
		if !strings.HasPrefix(f, "-toolexec") {
			keep = append(keep, f)
		}
	}
	return strings.Join(keep, " ")
}

func parseExports(b []byte) map[string]string {
	m := map[string]string{}
	for _, l := range strings.Split(string(b), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), "="); ok && v != "" {
			m[k] = v
		}
	}
	return m
}

// goList runs `go list args` in dir and answers its output. The nested go must not run
// this wrapper again, so GOFLAGS loses its -toolexec.
func goList(ctx context.Context, dir string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", append([]string{"list"}, args...)...) //nolint:gosec // fixed command, the arguments are the caller's patterns
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS="+withoutToolexec(os.Getenv("GOFLAGS")))
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list: %w: %s", err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}
