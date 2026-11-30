package guest

import (
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// The standard library has no AF_VSOCK, and net.FileConn refuses the family, so the
// sockets here are os.Files on the runtime poller (they are non-blocking), wrapped to
// look like a net.Conn.

// HostCID is the vsock address of the host as the guest sees it.
const HostCID = unix.VMADDR_CID_HOST

type vaddr struct{ cid, port uint32 }

func (a vaddr) Network() string { return "vsock" }
func (a vaddr) String() string  { return fmt.Sprintf("%d:%d", a.cid, a.port) }

// vconn is one vsock stream.
type vconn struct {
	*os.File
	local, remote vaddr
}

func (c *vconn) LocalAddr() net.Addr  { return c.local }
func (c *vconn) RemoteAddr() net.Addr { return c.remote }

// CloseWrite half-closes the stream, so the peer reads EOF and can still answer.
func (c *vconn) CloseWrite() error {
	rc, err := c.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	if err := rc.Control(func(fd uintptr) { serr = unix.Shutdown(int(fd), unix.SHUT_WR) }); err != nil {
		return err
	}
	return serr
}

func newVconn(fd int, name string) (*vconn, error) {
	c := &vconn{File: os.NewFile(uintptr(fd), name)}
	if sa, err := unix.Getsockname(fd); err == nil {
		if vm, ok := sa.(*unix.SockaddrVM); ok {
			c.local = vaddr{vm.CID, vm.Port}
		}
	}
	if sa, err := unix.Getpeername(fd); err == nil {
		if vm, ok := sa.(*unix.SockaddrVM); ok {
			c.remote = vaddr{vm.CID, vm.Port}
		}
	}
	return c, nil
}

// vlistener accepts vsock streams on one port from any CID.
type vlistener struct {
	f    *os.File
	rc   syscall.RawConn
	addr vaddr
}

func listenVsock(port uint32) (*vlistener, error) {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("vsock socket: %w", err)
	}
	if err := unix.Bind(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_ANY, Port: port}); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("vsock bind %d: %w", port, err)
	}
	if err := unix.Listen(fd, 64); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("vsock listen %d: %w", port, err)
	}
	f := os.NewFile(uintptr(fd), "vsock-listener")
	rc, err := f.SyscallConn()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	return &vlistener{f: f, rc: rc, addr: vaddr{unix.VMADDR_CID_ANY, port}}, nil
}

func (l *vlistener) Accept() (net.Conn, error) {
	var nfd int
	var aerr error
	err := l.rc.Read(func(fd uintptr) bool {
		nfd, _, aerr = unix.Accept4(int(fd), unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC)
		return !errors.Is(aerr, unix.EAGAIN)
	})
	if err != nil {
		return nil, err
	}
	if aerr != nil {
		return nil, aerr
	}
	return newVconn(nfd, "vsock")
}

func (l *vlistener) Close() error   { return l.f.Close() }
func (l *vlistener) Addr() net.Addr { return l.addr }

// dialVsock connects to port on cid. The kernel bounds the connect (two seconds by
// default), and a host with nothing on the port refuses at once.
func dialVsock(cid, port uint32) (net.Conn, error) {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("vsock socket: %w", err)
	}
	if err := unix.Connect(fd, &unix.SockaddrVM{CID: cid, Port: port}); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("vsock connect %d:%d: %w", cid, port, err)
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	return newVconn(fd, "vsock")
}
