//go:build !linux && !darwin

package confine

import "os/exec"

// Cmd has no way to hide the host's files or the network on this platform.
func Cmd(*exec.Cmd, View, bool) error { return ErrNoConfinement }
