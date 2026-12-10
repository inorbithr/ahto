package firecracker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
	"github.com/inorbithr/ahto/src/vsock"
)

// Remote is a sandbox.Provider that runs its sandboxes through a sandbox host (`ahto
// sandbox host`), so the gateway that uses it runs as an ordinary user and only the host
// runs as root. A sandbox's commands and files go to its guest agent over the host's
// socket in the guest protocol, as they go over vsock to a local one; its egress gate
// runs here, in the gateway, and the host only relays the guest's connections to it.
type Remote struct {
	socket string
}

// hostUID is the uid the sandbox host must run as. Tests set their own.
var hostUID = 0

// remoteRelays is how many egress connections a sandbox keeps waiting at the host.
const remoteRelays = 4

// remoteRelayIdle ends a relayed egress connection that moved no byte for this long.
const remoteRelayIdle = 5 * time.Minute

// NewRemote checks that a sandbox host of this version, running as root, listens on
// socket, and returns a provider that uses it.
func NewRemote(ctx context.Context, socket string) (*Remote, error) {
	r := &Remote{socket: socket}
	c, rep, err := r.open(ctx, hostRequest{Op: hostInfo})
	if err != nil {
		return nil, err
	}
	_ = c.Close()
	if rep.Version != hostVersion {
		return nil, fmt.Errorf("firecracker: the sandbox host at %s speaks version %q, not %q", socket, rep.Version, hostVersion)
	}
	return r, nil
}

// StopHost asks the sandbox host at socket, which must run as root, to stop, and waits
// until it has: every sandbox destroyed, its cgroup, jails, staged copies and socket
// folder removed. The host's user needs no root for it. ctx bounds the wait.
func StopHost(ctx context.Context, socket string) error {
	c, _, err := (&Remote{socket: socket}).open(ctx, hostRequest{Op: hostShutdown})
	if err != nil {
		return err
	}
	return c.Close()
}

// Name returns "firecracker": the sandboxes are the provider's, wherever it runs.
func (r *Remote) Name() string { return "firecracker" }

// Capabilities returns the provider's capabilities.
func (r *Remote) Capabilities() sandbox.Capabilities { return capabilities() }

// open connects to the host, checks that the host runs as root, sends req and reads the
// reply. ctx bounds all of it. The returned connection carries what follows the reply.
func (r *Remote) open(ctx context.Context, req hostRequest) (net.Conn, hostReply, error) {
	var rep hostReply
	var d net.Dialer
	nc, err := d.DialContext(ctx, "unix", r.socket)
	if err != nil {
		return nil, rep, fmt.Errorf("firecracker: sandbox host: %w", err)
	}
	c, ok := nc.(*net.UnixConn)
	if !ok {
		_ = nc.Close()
		return nil, rep, errors.New("firecracker: sandbox host: not a unix socket")
	}
	if uid, _, err := peerCred(c); err != nil || uid != hostUID {
		_ = c.Close()
		return nil, rep, errors.Join(fmt.Errorf("firecracker: the sandbox host at %s runs as uid %d, not %d", r.socket, uid, hostUID), err)
	}
	if rep, err = ask(ctx, c, req); err != nil {
		_ = c.Close()
		return nil, rep, err
	}
	return c, rep, nil
}

// ask sends req on c and reads the reply, within ctx. A reply that carries an error is
// returned as one.
func ask(ctx context.Context, c net.Conn, req hostRequest) (hostReply, error) {
	var rep hostReply
	stop := context.AfterFunc(ctx, func() { _ = c.SetDeadline(time.Unix(1, 0)) })
	err := wire.Write(c, req)
	if err == nil {
		err = readLine(c, &rep)
	}
	if !stop() {
		err = ctx.Err()
	}
	_ = c.SetDeadline(time.Time{})
	if err == nil && rep.Error != "" {
		err = errors.New(rep.Error)
		if rep.Reason == sandbox.ReasonHostFull || rep.Reason == sandbox.ReasonDiskFull {
			return rep, &sandbox.FullError{Msg: rep.Error, Disk: rep.Reason == sandbox.ReasonDiskFull}
		}
	}
	if err != nil {
		return rep, fmt.Errorf("firecracker: sandbox host: %s: %w", req.Op, err)
	}
	return rep, nil
}

// Create asks the host for a sandbox. With egress, the gate starts here and the host
// relays the guest's connections to it.
func (r *Remote) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	s, err := resolve(spec)
	if err != nil {
		return nil, err
	}
	rs := &remoteSandbox{r: r, id: s.id}
	rs.ctx, rs.cancel = context.WithCancel(context.Background())
	var addr string
	if spec.Egress != nil {
		if rs.gate, addr, rs.proxy, err = openGate(rs.ctx, spec.Egress); err != nil {
			rs.cancel()
			return nil, err
		}
	}
	c, rep, err := r.open(ctx, hostRequest{
		Op: hostCreate, ID: s.id, MemMiB: s.machine.MemMiB, VCPU: s.machine.VCPU, WorkMiB: s.workMiB, Egress: spec.Egress != nil,
	})
	if err != nil {
		rs.close()
		return nil, err
	}
	if rep.ID != s.id {
		_ = c.Close()
		rs.close()
		return nil, fmt.Errorf("firecracker: the sandbox host made sandbox %q, not %q", rep.ID, s.id)
	}
	rs.lease = c
	rs.agent = wire.Client{Dial: rs.dialAgent}
	if spec.Egress != nil {
		for range remoteRelays {
			rs.wg.Add(1)
			go rs.relay(addr)
		}
	}
	return rs, nil
}

// remoteSandbox is a sandbox the host runs. The host holds it while lease stays open.
type remoteSandbox struct {
	guest
	r      *Remote
	id     string
	gate   *egress.Server
	ctx    context.Context // ends at Destroy; the relays run under it
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu    sync.Mutex // one lease request at a time
	lease net.Conn   // nil once destroyed
}

// ID returns the sandbox's id.
func (s *remoteSandbox) ID() string { return s.id }

// dialAgent opens a stream to the guest agent through the host.
func (s *remoteSandbox) dialAgent(ctx context.Context) (net.Conn, error) {
	c, _, err := s.r.open(ctx, hostRequest{Op: hostAgent, ID: s.id})
	return c, err
}

// relay keeps one egress connection waiting at the host and, each time the guest takes
// it, hands it to the gate and waits with a new one.
func (s *remoteSandbox) relay(gate string) {
	defer s.wg.Done()
	for s.ctx.Err() == nil {
		c, _, err := s.r.open(s.ctx, hostRequest{Op: hostEgress, ID: s.id})
		if err != nil {
			select { // the host may be busy; it is never polled hard
			case <-s.ctx.Done():
			case <-time.After(time.Second):
			}
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			var d net.Dialer
			g, err := d.DialContext(s.ctx, "tcp", gate)
			if err != nil {
				_ = c.Close()
				return
			}
			stop := context.AfterFunc(s.ctx, func() { _ = c.Close(); _ = g.Close() })
			defer stop()
			vsock.Splice(c, g, remoteRelayIdle)
		}()
	}
}

// do sends op on the lease and reads its reply.
func (s *remoteSandbox) do(ctx context.Context, op string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lease == nil {
		return fmt.Errorf("firecracker: sandbox %s is destroyed", s.id)
	}
	_, err := ask(ctx, s.lease, hostRequest{Op: op})
	return err
}

// Stop powers the guest off.
func (s *remoteSandbox) Stop(ctx context.Context) error { return s.do(ctx, hostStop) }

// Destroy asks the host to destroy the sandbox and closes the lease, so the host destroys
// it even when the request fails, then stops the relays and the gate.
func (s *remoteSandbox) Destroy(ctx context.Context) error {
	s.mu.Lock()
	gone := s.lease == nil
	s.mu.Unlock()
	if gone {
		return nil
	}
	err := s.do(ctx, hostDestroy)
	s.mu.Lock()
	if s.lease != nil {
		_ = s.lease.Close()
		s.lease = nil
	}
	s.mu.Unlock()
	s.close()
	return err
}

// close stops the relays and the gate.
func (s *remoteSandbox) close() {
	s.cancel()
	s.wg.Wait()
	if s.gate != nil {
		s.gate.Close()
	}
}
