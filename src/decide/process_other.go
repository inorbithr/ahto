//go:build !unix

package decide

import "os/exec"

// group leaves the default: cancelling kills the command's own process.
func group(*exec.Cmd) {}
