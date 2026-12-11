// Package gatewaytest is a real in-process gateway for the tests of its clients (the CLI and
// sdk/go/client): a task store behind protocol.ServeListener on a loopback port, and a proxy
// that cuts the answer of the first connection. Test code only.
package gatewaytest

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/task"
)

// TaskGateway serves a task store through a gateway, as `ahto serve` does, and answers its
// address and the store.
func TaskGateway(t *testing.T) (addr string, st *task.Store) {
	t.Helper()
	st, err := task.Open(t.Context(), task.Settings{Path: filepath.Join(t.TempDir(), "tasks.duckdb")}, task.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	local, err := task.NewServer(st, nil).Local()
	if err != nil {
		t.Fatal(err)
	}
	g, err := protocol.New(t.Context(), protocol.Settings{}, protocol.Options{Version: "test", Logger: zerolog.Nop(), Local: []protocol.Local{local}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go func() { _ = protocol.ServeListener(ctx, g, lis) }()
	return lis.Addr().String(), st
}

// DropFirstAnswer is the address of a proxy to the gateway at addr that cuts the first
// connection when the gateway's answer to its call starts: the HTTP/2 connection frames
// (settings, ping, window update) pass, and the first frame of the answer itself closes both
// sides. The call is applied by then. Later connections pass through. conns counts the
// connections the proxy took.
func DropFirstAnswer(t *testing.T, addr string) (proxy string, conns *atomic.Int32) {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lis.Close() })
	conns = new(atomic.Int32)
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			n := conns.Add(1)
			up, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", addr)
			if err != nil {
				_ = c.Close()
				continue
			}
			go func() { _, _ = io.Copy(up, c) }()
			if n == 1 {
				go func() {
					defer func() { _ = c.Close(); _ = up.Close() }()
					var h [9]byte
					for {
						if _, err := io.ReadFull(up, h[:]); err != nil {
							return
						}
						size := int(h[0])<<16 | int(h[1])<<8 | int(h[2])
						body := make([]byte, size)
						if _, err := io.ReadFull(up, body); err != nil {
							return
						}
						if h[3] != 4 && h[3] != 6 && h[3] != 8 {
							return
						}
						if _, err := c.Write(append(h[:], body...)); err != nil {
							return
						}
					}
				}()
				continue
			}
			go func() { _, _ = io.Copy(c, up) }()
		}
	}()
	return lis.Addr().String(), conns
}
