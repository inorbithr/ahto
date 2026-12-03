//go:build !unix

package procgroup

import "os/exec"

// Kill leaves the default on this system: cancelling kills the command's own process.
func Kill(*exec.Cmd) {}
