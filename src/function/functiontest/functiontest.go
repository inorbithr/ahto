// Package functiontest builds function modules for tests.
package functiontest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

// The tests build their modules with the Go toolchain that runs them, once per test
// binary, instead of checking .wasm files in: a module is 2 to 3 MB of binary that would
// go stale with every change to package guest.
var (
	mu    sync.Mutex
	built = map[string][]byte{}
)

// Module builds the Go package at pkg (as go build takes it, relative to the test's
// folder) into a wasip1 reactor and returns its bytes.
func Module(tb testing.TB, pkg string) []byte {
	tb.Helper()
	mu.Lock()
	defer mu.Unlock()
	if b, ok := built[pkg]; ok {
		return b
	}
	dir, err := os.MkdirTemp("", "ahto-module")
	if err != nil {
		tb.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	out := filepath.Join(dir, "module.wasm")
	cmd := exec.CommandContext(context.Background(), "go", "build", "-buildmode=c-shared", "-o", out, pkg) //nolint:gosec // a test builds its own packages
	cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if msg, err := cmd.CombinedOutput(); err != nil {
		tb.Fatalf("build %s: %v\n%s", pkg, err, msg)
	}
	b, err := os.ReadFile(out) //nolint:gosec // the module the test just built
	if err != nil {
		tb.Fatal(err)
	}
	built[pkg] = b
	return b
}
