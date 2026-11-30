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
func Dial(ctx context.Context, udsPath string, port uint32) (net.Conn, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", udsPath)
	if err != nil {
		return nil, fmt.Errorf("vsock: dial: %w", err)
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
