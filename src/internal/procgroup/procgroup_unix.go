//go:build unix

package procgroup

import (
	"os/exec"
	"syscall"
)

// Own starts cmd in a process group of its own. It keeps any other process attributes
// already set, such as a credential.
func Own(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// Signal sends sig to every process in the group that pid leads.
func Signal(pid int, sig syscall.Signal) error {
	return syscall.Kill(-pid, sig)
}

// CancelWith starts cmd in a group of its own, and cancelling cmd's context sends sig to
// the whole group. cmd must come from exec.CommandContext.
func CancelWith(cmd *exec.Cmd, sig syscall.Signal) {
	Own(cmd)
	cmd.Cancel = func() error {
		return Signal(cmd.Process.Pid, sig)
	}
}

// Kill starts cmd in its own process group and makes cancelling kill the whole group
// with SIGKILL, so the tools it started die with it.
func Kill(cmd *exec.Cmd) { CancelWith(cmd, syscall.SIGKILL) }
