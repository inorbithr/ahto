//go:build unix

package git

import (
	"os/exec"
	"syscall"

	"github.com/inorbithr/ahto/src/internal/procgroup"
)

// setProcessGroup starts the command in a group of its own, so cancelling it reaches
// ssh and every other helper git starts.
func setProcessGroup(cmd *exec.Cmd) { procgroup.CancelWith(cmd, syscall.SIGTERM) }

// killGroup kills what is left of the command's group after it ended: helpers that
// outlived git. Errors are ignored; the group is usually gone already.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process != nil {
		_ = procgroup.Signal(cmd.Process.Pid, syscall.SIGKILL)
	}
}

// neutralDir is the working directory of every git process.
func neutralDir() string { return "/" }
