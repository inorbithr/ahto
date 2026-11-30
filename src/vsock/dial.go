//go:build unix

package vsock

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// Dial opens a host-initiated connection to port in the guest: it connects to the vsock
// device's socket at udsPath, sends "CONNECT <port>\n" and waits for Firecracker's
// "OK <host port>\n". The returned conn carries the guest's bytes and nothing of the
// handshake. When ctx has no deadline the handshake gets 10 seconds.
//
// The jail owns the directory uds_path is in, so Dial refuses a uds_path that is not a
// socket with one link, or whose directory is a symlink. On Linux it opens both without
// following a symlink and connects through /proc/self/fd, so nothing can be swapped in
// after the check; elsewhere it checks with lstat and connects by path.
func Dial(ctx context.Context, udsPath string, port uint32) (net.Conn, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	c, err := dialSocket(ctx, udsPath)
	if err != nil {
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	_ = c.SetDeadline(deadline)
	if err := handshake(c, port); err != nil {
		_ = c.Close()
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	return c, nil
}

// DialUnix connects to the Unix socket at path with Dial's checks and no handshake: the
// socket must be a socket with one link and neither it nor its directory may be a
// symlink. It is for another socket a jail owns, such as Firecracker's API socket.
func DialUnix(ctx context.Context, path string) (net.Conn, error) {
	return dialSocket(ctx, path)
}

// handshake sends the connect line and checks the reply. It reads one byte at a time so
// none of the guest's first bytes are taken with the reply.
func handshake(c net.Conn, port uint32) error {
	if _, err := fmt.Fprintf(c, "CONNECT %d\n", port); err != nil {
		return fmt.Errorf("vsock: connect %d: %w", port, err)
	}
	var line []byte
	b := make([]byte, 1)
	for len(line) < 32 { // "OK 4294967295" fits with room to spare
		if _, err := c.Read(b); err != nil {
			return fmt.Errorf("vsock: connect %d: no reply (nothing listens on the port?): %w", port, err)
		}
		if b[0] == '\n' {
			rest, ok := strings.CutPrefix(string(line), "OK ")
			if _, err := strconv.ParseUint(rest, 10, 32); !ok || err != nil {
				return fmt.Errorf("vsock: connect %d: the reply is not \"OK <port>\"", port)
			}
			return nil
		}
		line = append(line, b[0])
	}
	return fmt.Errorf("vsock: connect %d: reply too long", port)
}
