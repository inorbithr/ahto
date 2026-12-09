//go:build !linux && !darwin

package history

import "os/exec"

// confineCmd has no way to hide the host's files or the network on this platform.
func confineCmd(*exec.Cmd, view, bool) error { return ErrNoConfinement }
