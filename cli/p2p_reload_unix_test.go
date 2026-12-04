//go:build unix

package cli

import (
	"os"
	"syscall"
)

// sendHUP tells this process to reload, the way `kill -HUP` does for a running gateway.
func sendHUP() error { return syscall.Kill(os.Getpid(), syscall.SIGHUP) }
