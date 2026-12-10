//go:build linux

package procgroup

import (
	"os/exec"
	"syscall"
)

// DieWithParent has the kernel kill cmd's process when the process that started it dies,
// even by SIGKILL. The signal is tied to the thread that starts the command, as for every
// Pdeathsig: a long-lived caller that starts it from a short-lived thread would see it die
// early, so callers that start a long-lived child should hold the thread (runtime.LockOSThread).
func DieWithParent(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}
