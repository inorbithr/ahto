//go:build !unix

package git

import (
	"os"
	"os/exec"
)

// setProcessGroup leaves the default: exec kills the process on cancel. Process groups
// are a unix feature; on other systems helpers git started may outlive it.
func setProcessGroup(*exec.Cmd) {}

func killGroup(*exec.Cmd) {}

func neutralDir() string { return os.TempDir() }
