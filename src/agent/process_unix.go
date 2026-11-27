//go:build unix

package agent

import (
	"os/exec"
	"syscall"
)

// group starts the CLI in its own process group, and cancelling kills the whole group,
// so the tools a CLI started die with it.
func group(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
