//go:build linux

package source

import (
	"os/exec"
	"syscall"
)

// parentDeath has the kernel kill the worker when the thread that started it ends, which
// is when the gateway dies (watchWorker covers the other systems, and the rest of the
// cases where the thread ends first).
func parentDeath(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Pdeathsig = syscall.SIGKILL
}
