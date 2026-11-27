//go:build !unix

package agent

import "os/exec"

// group leaves the default: cancelling kills the CLI's own process.
func group(*exec.Cmd) {}
