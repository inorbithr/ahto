//go:build linux

package history

import (
	"os"
	"os/exec"
	"syscall"
)

// isolateNetwork starts cmd in new user and network namespaces: the new network namespace has
// no interface, not even loopback, so the command reaches nothing. The user namespace maps
// the caller's own uid and gid only, so it needs no root; where the kernel or an AppArmor
// rule forbids unprivileged user namespaces, the start fails and CheckGraderNetwork says so.
func isolateNetwork(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags:  syscall.CLONE_NEWUSER | syscall.CLONE_NEWNET,
		UidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getuid(), HostID: os.Getuid(), Size: 1}},
		GidMappings: []syscall.SysProcIDMap{{ContainerID: os.Getgid(), HostID: os.Getgid(), Size: 1}},
	}
	return nil
}
