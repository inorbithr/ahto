//go:build linux

package firecracker

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog"
	"golang.org/x/sys/unix"
	"golang.org/x/time/rate"

	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
	"github.com/inorbithr/ahto/src/vsock"
)

// Bounds on the host's socket, like the other surfaces. Tests shorten some of them.
var (
	// hostMaxConns caps the connections open at once: leases, agent streams and egress
	// relays together.
	hostMaxConns = 512
	// hostSpareConns are taken only once hostMaxConns are, and then serve only a stop
	// request or an info one: the user can always stop the host, however many
	// connections the user's gateways hold.
	hostSpareConns = 4
	// hostCreateRate and hostCreateBurst bound how fast sandboxes are created.
	hostCreateRate  = rate.Every(100 * time.Millisecond)
	hostCreateBurst = 16
	// hostReadTimeout bounds the wait for a connection's request line.
	hostReadTimeout = 10 * time.Second
	// hostWriteTimeout bounds writing a reply.
	hostWriteTimeout = 10 * time.Second
)

// HostStopTimeout is how long a sandbox host takes to stop, after SIGTERM, SIGINT, a
// stop request or its idle timeout: it destroys every sandbox and removes what it made
// within this time. When that is not done by then, it kills every process of the parent
// cgroup, logs what is left and exits with an error; the next start sweeps the rest.
const HostStopTimeout = 30 * time.Second

// hostStopTimeout is HostStopTimeout; tests shorten it.
var hostStopTimeout = HostStopTimeout

// hostKiller is what a backend may offer to end every sandbox at once when the stop ran
// out of time: it returns an error when the kill failed or processes are left; no removal.
type hostKiller interface{ killAll() error }

// hostWaiters caps the egress relays a gateway keeps waiting per sandbox. All sandboxes
// together keep at most a quarter of hostMaxConns waiting, so waiting relays never take
// the room leases and agent streams need.
const hostWaiters = 8

// backend is what the host runs sandboxes with: the provider, or a fake in tests.
type backend interface {
	create(ctx context.Context, spec sandbox.Spec, relay relayFunc) (hosted, error)
	close() error
}

// hosted is a sandbox the host runs: a *vm, or a fake in tests.
type hosted interface {
	ID() string
	dialAgent(ctx context.Context) (net.Conn, error)
	Stop(ctx context.Context) error
	Destroy(ctx context.Context) error
}

// providerBackend runs sandboxes with the provider.
type providerBackend struct{ p *Provider }

func (b providerBackend) create(ctx context.Context, spec sandbox.Spec, relay relayFunc) (hosted, error) {
	v, err := b.p.create(ctx, spec, relay)
	if err != nil {
		return nil, err // a nil *vm would be a non-nil hosted
	}
	return v, nil
}

func (b providerBackend) close() error { return b.p.Close() }

// killAll kills every process of the parent cgroup, so no VMM outlives the host.
func (b providerBackend) killAll() error { return b.p.killAll() }

// Host is a running sandbox host. StartHost makes it; Serve runs it until it stops.
type Host struct {
	uid     int
	be      backend
	lis     *net.UnixListener
	undo    func() error // closes the provider and removes what StartHost made
	idle    time.Duration
	creates *rate.Limiter
	slots   chan struct{} // one per open connection
	spare   chan struct{} // one per connection open past hostMaxConns (see hostSpareConns)

	ctx    context.Context // ends when the host stops; sandboxes boot under it
	cancel context.CancelFunc
	stop   chan struct{} // closed when the user asks the host to stop
	once   sync.Once

	mu       sync.Mutex
	stopping bool
	leases   map[string]*lease
	conns    map[*hostConn]struct{}
	stoppers []*hostConn // shutdown requests, answered once the host has stopped
	last     time.Time   // when the last connection ended
	wg       sync.WaitGroup

	refusedLog, busyLog vsock.Throttle
}

// StartHost checks it runs as root for a user who is not, makes the host's folder,
// stages and checks the binaries, starts the provider (which sweeps what a host that
// died left) and listens on the socket. On any error it undoes what it made.
func StartHost(o HostOptions) (h *Host, err error) {
	if os.Geteuid() != 0 {
		return nil, errors.New("firecracker: the sandbox host needs root")
	}
	if o.UID <= 0 || o.GID < 0 {
		return nil, fmt.Errorf("firecracker: the sandbox host serves an ordinary user, not uid %d", o.UID)
	}
	pre := o.Provider
	for _, b := range []struct {
		dst *string
		src Binary
	}{{&pre.Jailer, o.Jailer}, {&pre.Firecracker, o.Firecracker}} {
		if b.src.SHA256 == "" { // a checked copy is trusted by its hash, not its owner
			*b.dst = b.src.Path
		}
	}
	if err := PreflightError(Preflight(pre)); err != nil {
		return nil, fmt.Errorf("firecracker: the sandbox host cannot run microVMs here:\n%w", err)
	}
	if o.Socket == "" {
		o.Socket = DefaultHostSocket
	}
	if o.Dir == "" {
		o.Dir = DefaultHostDir
	}
	if !filepath.IsAbs(o.Socket) || !filepath.IsAbs(o.Dir) {
		return nil, errors.New("firecracker: the sandbox host's socket and folder must be absolute paths")
	}
	var undo []func() error
	run := func() error {
		var errs []error
		for i := len(undo) - 1; i >= 0; i-- {
			errs = append(errs, undo[i]())
		}
		undo = nil
		return errors.Join(errs...)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, run())
		}
	}()

	dir, err := holdDir(filepath.Clean(o.Dir), 0, "sandbox host uses")
	if err != nil {
		return nil, err
	}
	undo = append(undo, dir.remove)

	// Staged copies: a host that died may have left some; they are this host's to replace.
	bin := filepath.Join(dir.path, "bin")
	if err := os.RemoveAll(bin); err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	if err := os.Mkdir(bin, 0o700); err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	undo = append(undo, func() error { return removeAll(bin) })
	cfg := o.Provider
	cfg.BaseDir = filepath.Join(dir.path, "base")
	for _, s := range []struct {
		dst  *string
		name string
		b    Binary
		mode fs.FileMode
	}{
		{&cfg.Jailer, "jailer", o.Jailer, 0o555},
		{&cfg.Firecracker, "firecracker", o.Firecracker, 0o555},
		{&cfg.Kernel, "vmlinux", o.Kernel, 0o444},
		{&cfg.Rootfs, "rootfs.ext4", o.Rootfs, 0o444},
	} {
		if *s.dst, err = stageFile(bin, s.name, s.b, s.mode); err != nil {
			return nil, err
		}
	}

	p, err := New(cfg)
	if err != nil {
		return nil, err
	}
	// New leaves a base it did not make (one a host that died left) in place; the host
	// made it either way, so it removes it once the provider closed.
	base := p.h.base
	undo = append(undo, func() error { return removeEmpty(filepath.Join(base, ".lock"), base) })
	be := providerBackend{p}
	undo = append(undo, be.close)

	sock, err := holdDir(filepath.Dir(filepath.Clean(o.Socket)), 0, "sandbox host listens in")
	if err != nil {
		return nil, err
	}
	undo = append(undo, sock.remove)
	lis, err := sock.listen(filepath.Base(o.Socket), o.UID, o.GID)
	if err != nil {
		return nil, err
	}
	h = newHost(o.UID, be, lis, o.ExitWhenIdle)
	h.undo = run
	return h, nil
}

// newHost serves uid on lis with be. Tests call it with a fake backend.
func newHost(uid int, be backend, lis *net.UnixListener, idle time.Duration) *Host {
	h := &Host{
		uid: uid, be: be, lis: lis, idle: idle,
		creates: rate.NewLimiter(hostCreateRate, hostCreateBurst),
		slots:   make(chan struct{}, hostMaxConns),
		spare:   make(chan struct{}, hostSpareConns),
		stop:    make(chan struct{}),
		leases:  map[string]*lease{},
		conns:   map[*hostConn]struct{}{},
		last:    time.Now(),
	}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	return h
}

// Serve accepts connections until ctx ends, the user asks the host to stop, or, with
// ExitWhenIdle, the host has been idle that long. Then it destroys every sandbox, closes
// the provider (which removes its cgroup and jails), removes the socket's folder, the
// staged copies and the host's folder, and returns. Its log goes to ctx's logger.
func (h *Host) Serve(ctx context.Context) error {
	log := *zerolog.Ctx(ctx)
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		h.accept(log)
	}()
	var tick <-chan time.Time
	if h.idle > 0 {
		every := min(max(h.idle/4, 10*time.Millisecond), time.Second)
		t := time.NewTicker(every)
		defer t.Stop()
		tick = t.C
	}
	why := ""
	for why == "" {
		select {
		case <-ctx.Done():
			why = "signal"
		case <-h.stop:
			why = "request"
		case now := <-tick:
			if h.idleSince(now) >= h.idle {
				why = "idle"
			}
		}
	}
	log.Info().Str("reason", why).Dur("bound", hostStopTimeout).Msg("sandbox host: stopping")
	return h.shutdownWithin(log, hostStopTimeout)
}

// shutdownWithin is shutdown with a deadline. When it is not done in d, it kills every
// sandbox's processes at once (hostKiller), answers the stop requests with the error and
// returns it; what is still on disk is swept by the next host's start.
func (h *Host) shutdownWithin(log zerolog.Logger, d time.Duration) error {
	done := make(chan error, 1)
	go func() { done <- h.shutdown(log) }()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case err := <-done:
		return err
	case <-t.C:
	}
	killed := "its sandboxes' processes were killed"
	if k, ok := h.be.(hostKiller); ok {
		if kerr := k.killAll(); kerr != nil {
			log.Error().Err(kerr).Msg("sandbox host: the kill of the sandboxes' processes failed")
			killed = "killing its sandboxes' processes failed (" + kerr.Error() + ")"
		}
	}
	err := fmt.Errorf("firecracker: the sandbox host did not stop within %s; %s and the next start sweeps what is left", d, killed)
	h.mu.Lock()
	stoppers := h.stoppers
	h.stoppers = nil
	h.mu.Unlock()
	for _, c := range stoppers {
		fail(c, h.shown(log, "stop in time", err, ""))
		_ = c.Close()
	}
	return err
}

// idleSince returns how long the host has run no sandbox and held no connection.
func (h *Host) idleSince(now time.Time) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.leases) > 0 || len(h.conns) > 0 {
		return 0
	}
	return now.Sub(h.last)
}

// requestStop makes Serve stop.
func (h *Host) requestStop() { h.once.Do(func() { close(h.stop) }) }

// shutdown stops accepting, ends every connection (which destroys every sandbox), closes
// the backend and removes what StartHost made. Then it answers each shutdown request,
// with what could not be removed if anything, so `ahto sandbox stop` returns only once
// the host has stopped.
func (h *Host) shutdown(log zerolog.Logger) error {
	h.mu.Lock()
	h.stopping = true
	conns := make([]*hostConn, 0, len(h.conns))
	for c := range h.conns {
		conns = append(conns, c)
	}
	h.mu.Unlock()
	errs := []error{h.lis.Close()}
	h.cancel()
	for _, c := range conns {
		_ = c.Close()
	}
	h.wg.Wait()
	if h.undo != nil {
		errs = append(errs, h.undo()) // closes the backend, then removes what StartHost made
	} else {
		errs = append(errs, h.be.close())
	}
	err := errors.Join(errs...)
	h.mu.Lock()
	stoppers := h.stoppers
	h.stoppers = nil
	h.mu.Unlock()
	for _, c := range stoppers {
		if err != nil {
			fail(c, h.shown(log, "stop cleanly", err, ""))
		} else {
			_ = reply(c, hostReply{})
		}
		_ = c.Close()
	}
	return err
}

// accept takes connections until the listener closes.
func (h *Host) accept(log zerolog.Logger) {
	for {
		c, err := h.lis.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			log.Warn().Err(err).Msg("sandbox host: accept")
			time.Sleep(10 * time.Millisecond) // e.g. out of file descriptors; the next try may work
			continue
		}
		hc := &hostConn{UnixConn: c, h: h}
		if !h.takeSlot(hc) {
			_ = c.Close()
			if ok, n := h.busyLog.Allow(time.Now()); ok {
				log.Warn().Int("limit", hostMaxConns+hostSpareConns).Int("held_back", n).Msg("sandbox host: too many connections; refused one")
			}
			continue
		}
		h.mu.Lock()
		if h.stopping {
			h.mu.Unlock()
			_ = hc.Close()
			return
		}
		h.conns[hc] = struct{}{}
		h.wg.Add(1)
		h.mu.Unlock()
		go func() {
			defer h.wg.Done()
			h.serve(log, hc)
		}()
	}
}

// takeSlot takes a slot for c: an ordinary one, or a spare one once those are all taken.
func (h *Host) takeSlot(c *hostConn) bool {
	select {
	case h.slots <- struct{}{}:
		return true
	default:
	}
	select {
	case h.spare <- struct{}{}:
		c.spare = true
		return true
	default:
		return false
	}
}

// hostConn is a connection the host holds; closing it frees its slot.
type hostConn struct {
	*net.UnixConn
	h     *Host
	spare bool // it holds one of the spare slots
	once  sync.Once
}

func (c *hostConn) Close() error {
	err := c.UnixConn.Close()
	c.once.Do(func() {
		c.h.mu.Lock()
		delete(c.h.conns, c)
		c.h.last = time.Now()
		c.h.mu.Unlock()
		if c.spare {
			<-c.h.spare
		} else {
			<-c.h.slots
		}
	})
	return err
}

// reply writes rep to c within hostWriteTimeout.
func reply(c net.Conn, rep hostReply) error {
	_ = c.SetWriteDeadline(time.Now().Add(hostWriteTimeout))
	err := wire.Write(c, rep)
	_ = c.SetWriteDeadline(time.Time{})
	return err
}

// fail replies with err.
func fail(c net.Conn, err error) {
	rep := hostReply{Error: err.Error()}
	rep.Reason = sandbox.RefusalReason(err)
	_ = reply(c, rep)
}

// serve checks the peer is the host's user, reads its request and runs it.
func (h *Host) serve(log zerolog.Logger, c *hostConn) {
	kept := false
	defer func() {
		if !kept {
			_ = c.Close()
		}
	}()
	uid, pid, err := peerCred(c.UnixConn)
	if err != nil || uid != h.uid {
		if ok, n := h.refusedLog.Allow(time.Now()); ok {
			log.Warn().Err(err).Int("uid", uid).Int("pid", pid).Int("want_uid", h.uid).Int("held_back", n).
				Msg("sandbox host: refused a connection from another user")
		}
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(hostReadTimeout))
	var req hostRequest
	if err := readLine(c, &req); err != nil {
		fail(c, fmt.Errorf("bad request: %w", err))
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	if c.spare && req.Op != hostShutdown && req.Op != hostInfo {
		fail(c, errors.New("the sandbox host has too many connections open; it takes only a stop request now"))
		return
	}
	switch req.Op {
	case hostInfo:
		_ = reply(c, hostReply{Version: hostVersion})
	case hostCreate:
		h.create(log, c, req)
	case hostAgent:
		h.agent(log, c, req)
	case hostEgress:
		kept = h.egress(c, req)
	case hostShutdown:
		// The request is answered by shutdown, once the host has stopped.
		h.mu.Lock()
		delete(h.conns, c)
		h.stoppers = append(h.stoppers, c)
		h.mu.Unlock()
		kept = true
		log.Info().Int("pid", pid).Msg("sandbox host: the user asked it to stop")
		h.requestStop()
	default:
		fail(c, fmt.Errorf("unknown op %q", req.Op))
	}
}

// lease is a sandbox and the connection that holds it: when that connection ends, for
// any reason, the sandbox is destroyed.
type lease struct {
	h       *Host
	sb      hosted
	waiters chan *waiter // egress connections the gateway keeps ready
	done    chan struct{}
	once    sync.Once
	err     error
}

// create boots a sandbox and holds it for as long as c stays open.
func (h *Host) create(log zerolog.Logger, c *hostConn, req hostRequest) {
	if !h.creates.Allow() {
		fail(c, errors.New("sandboxes are being created too fast; try again"))
		return
	}
	if req.ID != "" && !sandbox.ValidID(req.ID) {
		fail(c, fmt.Errorf("sandbox id %q is not 1 to 60 letters, digits and dashes", req.ID))
		return
	}
	l := &lease{h: h, waiters: make(chan *waiter, hostWaiters), done: make(chan struct{})}
	var relay relayFunc
	if req.Egress {
		relay = l.relay
	}
	sb, err := h.be.create(h.ctx, sandbox.Spec{ID: req.ID, MemMiB: req.MemMiB, VCPU: req.VCPU, WorkMiB: req.WorkMiB}, relay)
	if err != nil {
		fail(c, h.shown(log, "create the sandbox", err, req.ID))
		return
	}
	l.sb = sb
	h.mu.Lock()
	var refused error
	switch {
	case h.stopping:
		refused = errors.New("the sandbox host is stopping")
	case h.leases[sb.ID()] != nil:
		refused = fmt.Errorf("sandbox %q exists already", sb.ID())
	default:
		h.leases[sb.ID()] = l
	}
	h.mu.Unlock()
	if refused != nil {
		_ = sb.Destroy(context.Background())
		fail(c, refused)
		return
	}
	defer func() {
		if err := l.end(); err != nil {
			log.Warn().Err(err).Str("sandbox", sb.ID()).Msg("sandbox host: destroy")
		}
	}()
	if reply(c, hostReply{ID: sb.ID()}) != nil {
		return
	}
	for {
		var r hostRequest
		if readLine(c, &r) != nil {
			return
		}
		switch r.Op {
		case hostStop:
			err = sb.Stop(h.ctx)
		case hostDestroy:
			if err := l.end(); err != nil {
				fail(c, h.shown(log, "destroy the sandbox", err, sb.ID()))
			} else {
				_ = reply(c, hostReply{})
			}
			return
		default:
			err = fmt.Errorf("unknown op %q on a sandbox", r.Op)
		}
		if err != nil {
			fail(c, h.shown(log, "stop the sandbox", err, sb.ID()))
		} else if reply(c, hostReply{}) != nil {
			return
		}
	}
}

// shownError is an error about the request alone (its id or size, or no slot free),
// which the host may pass to the gateway as it is.
type shownError struct{ error }

func (e shownError) Unwrap() error { return e.error }

// shown returns what the gateway may see of an error from the backend. Any other error
// than a shownError may name the host's paths or carry the jailer's and Firecracker's
// output: it stays in the host's log, and the gateway gets an id to find it by.
func (h *Host) shown(log zerolog.Logger, what string, err error, sandboxID string) error {
	var s shownError
	if errors.As(err, &s) {
		return s
	}
	id := rand.Text()[:8]
	log.Warn().Err(err).Str("error_id", id).Str("sandbox", sandboxID).Msg("sandbox host: could not " + what)
	return fmt.Errorf("the sandbox host could not %s (error %s in its log)", what, id)
}

// end destroys the sandbox, once, and closes the egress connections still waiting.
func (l *lease) end() error {
	l.once.Do(func() {
		h := l.h
		h.mu.Lock()
		if h.leases[l.sb.ID()] == l {
			delete(h.leases, l.sb.ID())
		}
		close(l.done) // under h.mu, so egress adds no waiter after the drain below
		h.mu.Unlock()
		l.err = l.sb.Destroy(context.Background())
		for {
			select {
			case w := <-l.waiters:
				_ = w.c.Close()
			default:
				return
			}
		}
	})
	return l.err
}

// relay hands the provider's egress forwarder a waiting gateway connection for one new
// guest connection, telling the gateway it now carries one.
func (l *lease) relay(ctx context.Context) (net.Conn, error) {
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-l.done:
			return nil, errors.New("firecracker: the sandbox ended")
		case w := <-l.waiters:
			if !w.take() || reply(w.c, hostReply{}) != nil {
				_ = w.c.Close() // the gateway gave up on it
				continue
			}
			return w.c, nil
		}
	}
}

// lookup returns the lease of sandbox id, or nil.
func (h *Host) lookup(id string) *lease {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.leases[id]
}

// agent makes c a stream to the guest agent of sandbox req.ID.
func (h *Host) agent(log zerolog.Logger, c *hostConn, req hostRequest) {
	l := h.lookup(req.ID)
	if l == nil {
		fail(c, fmt.Errorf("no sandbox %q here", req.ID))
		return
	}
	ctx, cancel := context.WithTimeout(h.ctx, hostReadTimeout)
	ac, err := l.sb.dialAgent(ctx)
	cancel()
	if err != nil {
		fail(c, h.shown(log, "reach the sandbox's agent", err, req.ID))
		return
	}
	if reply(c, hostReply{}) != nil {
		_ = ac.Close()
		return
	}
	// No idle bound: an Exec may run quiet for long, and the gateway's context, the
	// sandbox's end and the host's stop each close the stream.
	vsock.Splice(c, ac, 0)
}

// egress keeps c waiting for a guest connection of sandbox req.ID, and watches it so a
// waiter whose gateway closed it frees its place. It reports whether c was kept.
func (h *Host) egress(c *hostConn, req hostRequest) bool {
	h.mu.Lock()
	l := h.leases[req.ID]
	var err error
	if l == nil {
		err = fmt.Errorf("no sandbox %q here", req.ID)
	} else {
		waiting := 0
		for _, o := range h.leases {
			waiting += o.prune()
		}
		w := &waiter{c: c, done: make(chan struct{})}
		switch {
		case waiting >= max(hostMaxConns/4, 1):
			err = fmt.Errorf("the sandbox host keeps %d egress connections waiting already", waiting)
		default:
			select {
			case l.waiters <- w:
				h.wg.Add(1) // in serve, which the group counts, so never after shutdown's Wait
				go func() {
					defer h.wg.Done()
					w.watch()
				}()
			default:
				err = fmt.Errorf("sandbox %q has %d egress connections waiting already", req.ID, hostWaiters)
			}
		}
	}
	h.mu.Unlock()
	if err != nil {
		fail(c, err)
		return false
	}
	return true
}

// waiter is an egress connection waiting at the host. Until the relay takes it, a read
// watches it: the gateway sends nothing before its turn, so a read that returns means
// the gateway closed it (or broke the protocol), and the waiter is closed and dropped.
type waiter struct {
	c    *hostConn
	done chan struct{} // closed when the watch ended
	gone atomic.Bool   // the watch closed c
}

func (w *waiter) watch() {
	defer close(w.done)
	var b [1]byte
	if _, err := w.c.Read(b[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		w.gone.Store(true)
		_ = w.c.Close()
	}
}

// take ends the watch, for the relay that took w, and reports whether c is still open.
func (w *waiter) take() bool {
	_ = w.c.SetReadDeadline(time.Now())
	<-w.done
	if w.gone.Load() {
		return false
	}
	_ = w.c.SetReadDeadline(time.Time{})
	return true
}

// prune drops the waiters whose watch closed them and returns how many still wait. It
// runs under h.mu, so no other egress adds one meanwhile, and the relay only takes them:
// putting the open ones back never blocks.
func (l *lease) prune() int {
	n := len(l.waiters)
	for range n {
		select {
		case w := <-l.waiters:
			if !w.gone.Load() {
				l.waiters <- w
			}
		default:
		}
	}
	return len(l.waiters)
}

// heldDir is a folder the host made or took over, locked while the host runs.
type heldDir struct {
	path string
	f    *os.File
}

// hostMark is the file a host writes in each folder it makes. A folder that was there
// before is taken over only when it carries one: it is then one a host that died left.
// Any other folder (say /run, for a socket at /run/x.sock) is refused, never changed.
const hostMark = ".ahto-sandbox-host"

// holdDir makes dir with mode 0700 and marks it, or takes over the marked one a host that
// died left, and locks it. It refuses a dir whose parents are not root's (or owner's:
// tests pass their own uid), a symlink, a dir someone else owns or may write, and a dir
// without the mark. The checks run on the open directory, so a rename or symlink swapped
// in after the check is not followed.
func holdDir(dir string, owner uint32, holder string) (*heldDir, error) {
	if base := filepath.Base(dir); base == "/" || base == "." || base == ".." {
		return nil, fmt.Errorf("firecracker: %q is not a folder the sandbox host can own", dir)
	}
	parent, err := trustedPathFor(filepath.Dir(dir), true, owner)
	if err != nil {
		return nil, err
	}
	dir = filepath.Join(parent, filepath.Base(dir))
	err = os.Mkdir(dir, 0o700)
	if err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	made := err == nil
	f, err := lockDir(dir, 0o700, holder)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil { //nolint:gosec // a file descriptor fits an int
		_ = f.Close()
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	if st.Uid != owner || st.Mode&0o022 != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("firecracker: %s belongs to uid %d with mode %#o; the sandbox host only takes over a folder of its own", dir, st.Uid, st.Mode&0o7777)
	}
	fd := int(f.Fd()) //nolint:gosec // a file descriptor fits an int
	if made {
		m, err := unix.Openat(fd, hostMark, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("firecracker: mark %s: %w", dir, err)
		}
		_ = unix.Close(m)
	} else if err := unix.Fstatat(fd, hostMark, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Uid != owner {
		_ = f.Close()
		return nil, fmt.Errorf("firecracker: %s was there already and no sandbox host made it (it has no %s); choose a path the host can make", dir, hostMark)
	}
	if err := f.Chmod(0o700); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	return &heldDir{path: dir, f: f}, nil
}

// listen listens on name in d for uid. The socket is made while d is 0700, given to
// uid:gid with mode 0600, and only then is d opened to 0755, so no one else ever reaches
// the socket before its mode is set. A stale socket a host that died left is replaced;
// any other entry at name is refused.
func (d *heldDir) listen(name string, uid, gid int) (*net.UnixListener, error) {
	path := filepath.Join(d.path, name)
	if st, err := os.Lstat(path); err == nil {
		if st.Mode().Type() != fs.ModeSocket {
			return nil, fmt.Errorf("firecracker: %s is there and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("firecracker: %w", err)
		}
	}
	lis, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	err = os.Lchown(path, uid, gid)
	if err == nil {
		err = os.Chmod(path, 0o600)
	}
	if err == nil {
		err = d.f.Chmod(0o755)
	}
	if err != nil {
		_ = lis.Close()
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	return lis, nil
}

// remove removes d, which must hold only its mark by now, while it still holds d's lock
// (so a new host that opened it meanwhile finds it gone, stillAt), and then lets go of
// the lock. A d with more in it keeps its mark, so the next host takes it over.
func (d *heldDir) remove() error {
	var err error
	if names, rerr := os.ReadDir(d.path); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		err = fmt.Errorf("firecracker: left in place: %w", rerr)
	} else if len(names) > 1 || len(names) == 1 && names[0].Name() != hostMark {
		err = fmt.Errorf("firecracker: left in place, not empty: %s", d.path)
	} else {
		err = removeEmpty(filepath.Join(d.path, hostMark), d.path)
	}
	return errors.Join(err, d.f.Close())
}

// removeAll removes path and what is in it.
func removeAll(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	return nil
}
