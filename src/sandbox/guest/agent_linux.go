package guest

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/inorbithr/ahto/src/sandbox/wire"
	"github.com/inorbithr/ahto/src/vsock"
)

// CgroupDir is where the agent puts the cgroup of each command.
const CgroupDir = "/sys/fs/cgroup/ahto-exec"

// maxProxyConns caps the connections through the guest's proxy at once; the host's
// forwarder caps them again.
const maxProxyConns = 64

// Agent serves the host on the agent port and runs the guest end of the egress path. It
// returns only on a failure to listen.
func Agent() error {
	if err := os.MkdirAll(CgroupDir, 0o755); err != nil { //nolint:gosec // cgroupfs: the mode only shows the tree, root owns it
		return err
	}
	pl, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", wire.ProxyAddr)
	if err != nil {
		return fmt.Errorf("proxy listen: %w", err)
	}
	go proxy(pl)
	l, err := listenVsock(wire.AgentPort)
	if err != nil {
		return err
	}
	// init (PID 1) powers off on SIGTERM.
	s := &Server{Cgroups: CgroupDir, PowerOff: func() { _ = syscall.Kill(1, syscall.SIGTERM) }}
	for {
		conn, err := l.Accept()
		if err != nil {
			if errors.Is(err, os.ErrClosed) {
				return err
			}
			logf("agent: accept: %v", err)
			time.Sleep(10 * time.Millisecond)
			continue
		}
		go s.Handle(conn)
	}
}

// proxy carries each connection to 127.0.0.1:3128 to the host's egress port, where the
// host's forwarder hands it to the egress gate. HTTPS_PROXY points here. The guest has
// no other way out: no network device but lo.
func proxy(l net.Listener) {
	slots := make(chan struct{}, maxProxyConns)
	for {
		c, err := l.Accept()
		if err != nil {
			logf("proxy: accept: %v", err)
			time.Sleep(10 * time.Millisecond)
			continue
		}
		select {
		case slots <- struct{}{}:
		default:
			_ = c.Close()
			continue
		}
		go func() {
			defer func() { <-slots }()
			h, err := dialVsock(HostCID, wire.EgressPort)
			if err != nil {
				logf("proxy: %v", err)
				_ = c.Close()
				return
			}
			vsock.Splice(c, h, 10*time.Minute)
		}()
	}
}
