//go:build unix

package cli

import (
	"os"
	"syscall"
)

// sendReload makes this process reload its config, as `kill -HUP` does.
func sendReload() error { return sendReloadTo(os.Getpid()) }

func sendReloadTo(pid int) error { return syscall.Kill(pid, syscall.SIGHUP) }
