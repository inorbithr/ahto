//go:build unix

package vsock

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/internal/loopback"
)

// Firecracker keeps guest ports from 2^30 up to 2^31 for the host end of host-initiated
// connections and refuses a guest connection to any of them (docs/vsock.md).
const (
	reservedFrom = 1 << 30
	reservedTo   = 1 << 31
	portAny      = 0xFFFFFFFF // VMADDR_PORT_ANY
)

// maxPath is the longest path a Unix socket can bind: sun_path less its closing NUL
// (103 bytes on macOS and the BSDs, 107 on Linux).
var maxPath = len(syscall.RawSockaddrUnix{}.Path) - 1

// Config says where the vsock device's sockets live and which guest port goes where.
type Config struct {
	// UDSPath is the vsock device's uds_path. Each port listens on UDSPath + "_" + port.
	// Its directory must exist, belong to this user, and not be writable by group or
	// others.
	UDSPath string
	// Ports maps a guest port to the host TCP address it reaches, such as
	// "127.0.0.1:41234". Every address must be a loopback host with a port. A port the map
	// does not name has no socket, so Firecracker refuses the guest's connection.
	Ports map[uint32]string
	// MaxConns caps the connections open at once over all ports; one more is closed as
	// soon as it is accepted. Zero means 64.
	MaxConns int
	// IdleTimeout ends a connection that moved no byte either way for this long. Zero
	// means 5 minutes.
	IdleTimeout time.Duration
	// DialTimeout bounds the dial to the target. Zero means 10 seconds.
	DialTimeout time.Duration
}

// Forwarder is a running Config.
type Forwarder struct {
	cfg   Config
	lis   []*net.UnixListener
	paths map[uint32]string
	slots chan struct{} // one per connection open or being dialed
	stop  chan struct{} // closed on Close; ends dials in flight

	mu      sync.Mutex
	closed  bool
	conns   map[net.Conn]struct{} // both ends of every open connection
	running sync.WaitGroup        // accept loops and connections
	once    sync.Once
}

// Start checks cfg, listens on one socket per port and forwards until ctx ends or Close.
// Nothing is left listening when it returns an error.
func Start(ctx context.Context, cfg Config) (*Forwarder, error) {
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = 64
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 5 * time.Minute
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = 10 * time.Second
	}
	if err := check(cfg); err != nil {
		return nil, err
	}
	f := &Forwarder{
		cfg:   cfg,
		paths: map[uint32]string{},
		slots: make(chan struct{}, cfg.MaxConns),
		stop:  make(chan struct{}),
		conns: map[net.Conn]struct{}{},
	}
	for _, port := range slices.Sorted(maps.Keys(cfg.Ports)) {
		path := PortPath(cfg.UDSPath, port)
		lis, err := listen(ctx, path)
		if err != nil {
			f.Close()
			return nil, err
		}
		f.lis = append(f.lis, lis)
		f.paths[port] = path
	}
	base := zerolog.Ctx(ctx)
	for i, port := range slices.Sorted(maps.Keys(cfg.Ports)) {
		log := base.With().Uint32("port", port).Str("target", cfg.Ports[port]).Logger()
		f.running.Add(1)
		go f.accept(log, f.lis[i], cfg.Ports[port])
	}
	go func() {
		select {
		case <-ctx.Done():
			f.Close()
		case <-f.stop:
		}
	}()
	return f, nil
}

// PortPath is the socket Firecracker connects to for a guest connection to port:
// udsPath + "_" + port.
func PortPath(udsPath string, port uint32) string {
	return udsPath + "_" + strconv.FormatUint(uint64(port), 10)
}

// Paths returns the socket path of every port.
func (f *Forwarder) Paths() map[uint32]string { return maps.Clone(f.paths) }

// Close stops every listener, which removes its socket file, ends the connections in
// flight and waits for every goroutine of the forwarder. It is safe to call more than
// once.
func (f *Forwarder) Close() {
	f.once.Do(func() {
		close(f.stop)
		for _, l := range f.lis {
			_ = l.Close()
		}
		f.mu.Lock()
		f.closed = true
		for c := range f.conns {
			_ = c.Close()
		}
		f.mu.Unlock()
		f.running.Wait()
	})
}

// check refuses a config that names no port, a reserved port, a target that is not a
// loopback host:port, a socket path that is too long or a directory that is not safe.
func check(cfg Config) error {
	if cfg.UDSPath == "" {
		return errors.New("vsock: no uds path")
	}
	if len(cfg.Ports) == 0 {
		return errors.New("vsock: no ports")
	}
	for port, target := range cfg.Ports {
		if port >= reservedFrom && port < reservedTo || port == portAny {
			return fmt.Errorf("vsock: port %d is reserved by Firecracker", port)
		}
		host, p, err := net.SplitHostPort(target)
		if err != nil || !loopback.Host(host) {
			return fmt.Errorf("vsock: port %d: target %q is not a loopback host:port", port, target)
		}
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return fmt.Errorf("vsock: port %d: target %q has no valid port", port, target)
		}
		if path := PortPath(cfg.UDSPath, port); len(path) > maxPath {
			return fmt.Errorf("vsock: socket path %q is %d bytes, longer than the %d a Unix socket allows", path, len(path), maxPath)
		}
	}
	dir := filepath.Dir(cfg.UDSPath)
	info, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("vsock: socket directory: %w", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	switch {
	case !info.IsDir():
		return fmt.Errorf("vsock: %s is not a directory", dir)
	case !ok || int(st.Uid) != os.Geteuid():
		return fmt.Errorf("vsock: directory %s does not belong to this user", dir)
	case info.Mode().Perm()&0o022 != 0:
		return fmt.Errorf("vsock: directory %s is writable by group or others", dir)
	}
	return nil
}

// listen binds a socket at path with mode 0600. A stale socket at path is removed first;
// a live one, or any other kind of file, is refused.
func listen(ctx context.Context, path string) (*net.UnixListener, error) {
	switch info, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("vsock: %w", err)
	case info.Mode().Type() != fs.ModeSocket:
		return nil, fmt.Errorf("vsock: %s exists and is not a socket", path)
	default:
		if c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", path); err == nil {
			_ = c.Close()
			return nil, fmt.Errorf("vsock: %s is in use", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("vsock: removing a stale socket: %w", err)
		}
	}
	lis, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("vsock: listen: %w", err)
	}
	// Until the chmod the socket has the umask's mode. No one else can write the
	// directory (check), so no one can swap the file; a directory only this user may
	// enter (0700) also keeps others from connecting in that moment.
	if err := os.Chmod(path, 0o600); err != nil {
		_ = lis.Close()
		return nil, fmt.Errorf("vsock: %w", err)
	}
	return lis, nil
}

// accept takes connections on one port until its listener closes.
func (f *Forwarder) accept(log zerolog.Logger, lis *net.UnixListener, target string) {
	defer f.running.Done()
	for {
		c, err := lis.AcceptUnix()
		if err != nil {
			if !errors.Is(err, net.ErrClosed) {
				log.Warn().Err(err).Msg("vsock: accept failed")
			}
			return
		}
		select {
		case f.slots <- struct{}{}:
		default:
			log.Warn().Str("decision", "refused").Int("max_conns", f.cfg.MaxConns).Msg("vsock: too many connections")
			_ = c.Close()
			continue
		}
		if !f.track(c) {
			<-f.slots
			_ = c.Close()
			return
		}
		f.running.Add(1)
		go func() {
			defer f.running.Done()
			defer func() { <-f.slots }()
			f.forward(log, c, target)
		}()
	}
}

// forward dials target for one guest connection and splices the two.
func (f *Forwarder) forward(log zerolog.Logger, guest net.Conn, target string) {
	defer f.untrack(guest)
	ctx, cancel := context.WithTimeout(context.Background(), f.cfg.DialTimeout)
	defer cancel()
	go func() {
		select {
		case <-f.stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	d := net.Dialer{ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
		if !loopback.Addr(address) {
			return fmt.Errorf("vsock: %s is not a loopback address", address)
		}
		return nil
	}}
	host, err := d.DialContext(ctx, "tcp", target)
	cancel()
	if err != nil {
		log.Warn().Str("decision", "dial_failed").Err(err).Msg("vsock: target unreachable")
		_ = guest.Close()
		return
	}
	if !f.track(host) {
		_ = host.Close()
		_ = guest.Close()
		return
	}
	defer f.untrack(host)
	start := time.Now()
	up, down := splice(guest, host, f.cfg.IdleTimeout)
	log.Info().Str("decision", "forwarded").Int64("bytes_up", up).Int64("bytes_down", down).
		Dur("took", time.Since(start)).Msg("vsock: connection closed")
}

// track records c so Close can end it. It reports false once the forwarder is closed.
func (f *Forwarder) track(c net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.conns[c] = struct{}{}
	return true
}

func (f *Forwarder) untrack(c net.Conn) {
	f.mu.Lock()
	delete(f.conns, c)
	f.mu.Unlock()
}
