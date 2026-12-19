//go:build unix

package procgroup

import (
	"os/exec"
	"syscall"
)

// RunAs starts cmd as another user: uid and gid, with no supplementary groups. The process
// must be allowed to (root, or CAP_SETUID and CAP_SETGID); when it is not, Start fails and
// the command does not run. It keeps any other process attributes already set.
func RunAs(cmd *exec.Cmd, uid, gid uint32) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uid, Gid: gid, Groups: []uint32{}}
	return nil
}
