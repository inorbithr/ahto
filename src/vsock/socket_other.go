//go:build unix && !linux

package vsock

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// canPin is false without O_PATH and /proc/self/fd: a socket is reached by its path.
const canPin = false

func pinSocket(int, string) (int, unix.Stat_t, error) {
	return -1, unix.Stat_t{}, errors.ErrUnsupported
}

func procFD(int) string { return "" }

// dialSocket connects to the socket at path after checking, without following
// symlinks, that its directory is a directory and that it is a socket with one link.
// The connect itself goes by path, so whoever can rename entries there can still swap
// the socket in the moment between the check and the connect (see the RFC's Design).
func dialSocket(ctx context.Context, path string) (net.Conn, error) {
	var st unix.Stat_t
	if err := unix.Lstat(filepath.Dir(path), &st); err != nil {
		return nil, fmt.Errorf("vsock: dial %s: %w", path, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return nil, fmt.Errorf("vsock: dial %s: its directory is not a directory", path)
	}
	if err := unix.Lstat(path, &st); err != nil {
		return nil, fmt.Errorf("vsock: dial %s: %w", path, err)
	}
	if why := notSocket(&st); why != "" {
		return nil, fmt.Errorf("vsock: dial %s: it %s", path, why)
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return nil, fmt.Errorf("vsock: dial %s: %w", path, err)
	}
	return c, nil
}
