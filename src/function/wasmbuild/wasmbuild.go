// Package wasmbuild builds a Go package into a function's module. It imports nothing of
// ahto, so that the tests of package function can use it too.
package wasmbuild

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// Module builds the Go package pkg into a wasip1 reactor and returns its bytes. It runs
// goBin in dir with env and the three settings that make the target; the output goes to a
// temporary folder of its own, which it removes.
func Module(ctx context.Context, goBin, dir, pkg string, env []string) ([]byte, error) {
	tmp, err := os.MkdirTemp("", "ahto-module")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	out := filepath.Join(tmp, "module.wasm")
	cmd := exec.CommandContext(ctx, goBin, "build", "-buildmode=c-shared", "-trimpath", "-buildvcs=false", "-o", out, pkg) //nolint:gosec // G204: the callers name their own packages
	cmd.Dir = dir
	cmd.Env = append(env[:len(env):len(env)], "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
	if msg, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("build %s: %w\n%s", pkg, err, msg)
	}
	return os.ReadFile(out) //nolint:gosec // the module just built
}
