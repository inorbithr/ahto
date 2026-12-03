package toolexec

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/debug/rewrite"
)

// exportTTL is how long a listed export table is reused. Every compile of a build is its
// own process, and `go list -export` costs a few hundred milliseconds, so the table is
// kept on disk for a short time. Export files are content-addressed in the build cache, so
// a table only goes stale when the SDK source changes within this window.
const exportTTL = 60 * time.Second

// sdkExports lists the export data of the probe SDK and of context (the rewriter imports
// both into each package), with their dependencies, from the module at dir.
func sdkExports(dir string) (map[string]string, error) {
	root, _ := moduleOf(Config{}, dir)
	if root == "" {
		return nil, fmt.Errorf("no go.mod above %s", dir)
	}
	key := sha256.Sum256([]byte(root + "|" + os.Getenv("GOFLAGS") + "|" + os.Getenv("GOOS") + os.Getenv("GOARCH") + os.Getenv("CGO_ENABLED") + "|" + RewriterVersion))
	cache := filepath.Join(os.TempDir(), "ahtoprobe-exports-"+hex.EncodeToString(key[:8]))
	if st, err := os.Stat(cache); err == nil && time.Since(st.ModTime()) < exportTTL { //nolint:gosec // a name made from a hash
		if b, err := os.ReadFile(cache); err == nil { //nolint:gosec // a name made from a hash
			return parseExports(b), nil
		}
	}
	list, err := goList(context.Background(), root, "-f", "{{if .Export}}{{.ImportPath}}={{.Export}}{{end}}", "-export", "-deps", rewrite.SDKPath, "context")
	if err != nil {
		return nil, err
	}
	tmp := cache + fmt.Sprint(".", os.Getpid())
	if os.WriteFile(tmp, list, 0o600) == nil { //nolint:gosec // a name made from a hash
		_ = os.Rename(tmp, cache) //nolint:gosec // names made from a hash
	}
	return parseExports(list), nil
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
