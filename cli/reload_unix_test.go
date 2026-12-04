//go:build unix

package cli

import (
	"os"
	"syscall"
)

// sendReload makes this process reload its config, as `kill -HUP` does.
func sendReload() error { return syscall.Kill(os.Getpid(), syscall.SIGHUP) }
