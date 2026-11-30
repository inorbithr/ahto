package vsock

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// canPin is true where a socket can be opened as itself, without following a symlink,
// and connected to through /proc/self/fd.
const canPin = true

// pinSocket opens the entry name of the directory dirfd itself (O_PATH|O_NOFOLLOW opens a
// symlink, not its target) and stats it. Connecting to procFD of the result reaches that
// very entry, whatever name it has by then.
func pinSocket(dirfd int, name string) (int, unix.Stat_t, error) {
	var st unix.Stat_t
	fd, err := unix.Openat(dirfd, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, st, err
	}
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return -1, st, err
	}
	return fd, st, nil
}

func procFD(fd int) string { return "/proc/self/fd/" + strconv.Itoa(fd) }

// dialSocket connects to the socket at path without following a symlink in its last two
// parts: the directory and the socket are opened as themselves, the socket is checked,
// and the connect goes through /proc/self/fd, so no name is looked up again after the
// check.
func dialSocket(ctx context.Context, path string) (net.Conn, error) {
	dirfd, err := unix.Open(filepath.Dir(path), unix.O_PATH|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("vsock: dial %s: %w", path, err)
	}
	defer func() { _ = unix.Close(dirfd) }()
	fd, st, err := pinSocket(dirfd, filepath.Base(path))
	if err != nil {
		return nil, fmt.Errorf("vsock: dial %s: %w", path, err)
	}
	defer func() { _ = unix.Close(fd) }()
	if why := notSocket(&st); why != "" {
		return nil, fmt.Errorf("vsock: dial %s: it %s", path, why)
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", procFD(fd))
	if err != nil {
		return nil, fmt.Errorf("vsock: dial %s: %w", path, err)
	}
	return c, nil
}
