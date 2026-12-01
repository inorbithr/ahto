//go:build linux

package firecracker

import (
	"fmt"
	"net"

	"golang.org/x/sys/unix"
)

// peerCred returns the uid and pid of the process at the other end of c, as the kernel
// recorded them when it connected (SO_PEERCRED).
func peerCred(c *net.UnixConn) (uid, pid int, err error) {
	rc, err := c.SyscallConn()
	if err != nil {
		return -1, 0, fmt.Errorf("firecracker: peer credentials: %w", err)
	}
	var cred *unix.Ucred
	var cerr error
	if err := rc.Control(func(fd uintptr) {
		cred, cerr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) //nolint:gosec // a file descriptor fits an int
	}); err != nil {
		return -1, 0, fmt.Errorf("firecracker: peer credentials: %w", err)
	}
	if cerr != nil {
		return -1, 0, fmt.Errorf("firecracker: peer credentials: %w", cerr)
	}
	return int(cred.Uid), int(cred.Pid), nil
}
