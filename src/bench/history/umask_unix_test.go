//go:build unix

package history

import "syscall"

func setUmask(m int) int { return syscall.Umask(m) }
