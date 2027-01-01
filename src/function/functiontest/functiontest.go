// Package functiontest builds function modules for tests.
package functiontest

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/function/wasmbuild"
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
	b, err := wasmbuild.Module(context.Background(), "go", "", pkg, os.Environ())
	if err != nil {
		tb.Fatal(err)
	}
	built[pkg] = b
	return b
}
