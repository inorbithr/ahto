//go:build unix

package cli

import "syscall"

// execSelf replaces this process with the program again. The id stays.
func execSelf(exe string, args, env []string) error { return syscall.Exec(exe, args, env) } //nolint:gosec // this program again, found by selfPath
