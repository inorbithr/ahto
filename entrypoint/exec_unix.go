//go:build unix

package main

import "syscall"

// run replaces this process with the engine, so the engine keeps its process id, its
// signals and its exit code.
func run(engine string, args, env []string) error {
	return syscall.Exec(engine, args, env) //nolint:gosec // G204: the engine is the binary next to this one
}
