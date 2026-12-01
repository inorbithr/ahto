//go:build unix

package vsock

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"golang.org/x/sys/unix"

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
	// UDSPath is the vsock device's uds_path on the host. Each port listens on UDSPath +
	// "_" + port. Its directory must exist, belong to this user and give others no access
	// at all. Without Group it gives its group no access either (mode 0700). With Group it
	// must have that group, let the group enter it, and let the group write it only
	// together with the sticky bit (mode 01770, the jail layout): then Firecracker can
	// create uds_path there but cannot remove or replace the forwarder's sockets.
	UDSPath string
	// Group is the numeric gid that may connect besides this user. When it is not zero,
	// each socket is chowned to it and gets mode 0660; zero means this user only (mode
	// 0600). Under Firecracker's jailer it is the jail's --gid, and it should be a group
	// for that jail alone, since every member can reach the ports. This user must be a
	// member of it, or root.
	Group int
	// Chroot is the jail's <chroot_dir> on the host (the jailer's
	// <chroot_base>/<exec_file_name>/<id>/root) when Firecracker runs under the jailer.
	// The socket directory must then sit directly in it with mode 01770, Chroot must have
	// group Group (the jailer chowns it to --uid:--gid), and Group must be set. Firecracker
	// resolves uds_path inside the jail, so it is given "/" + base(dir) + "/" +
	// base(UDSPath). Chroot needs Linux's /proc/self/fd (see Start).
	Chroot string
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
	// Dial, when set, opens the host end of a guest connection instead of a TCP dial:
	// target is the port's Ports value, which is then a name of the caller's choice and
	// need not be an address. A sandbox host uses it to hand the guest's egress to the
	// gateway that asked for the sandbox, over a connection the gateway opened.
	Dial func(ctx context.Context, target string) (net.Conn, error)
}

// Forwarder is a running Config.
type Forwarder struct {
	cfg   Config
	dir   string // the socket directory as the config names it, for messages
	fd    int    // the socket directory, open from the check until Close
	via   string // the path that reaches the directory fd holds (see entryDir)
	byFD  bool   // via reaches the directory through fd, not through its name
	lis   []*net.UnixListener
	names []string // the socket files the forwarder made, relative to fd
	paths map[uint32]string
	slots chan struct{} // one per connection open or being dialed
	stop  chan struct{} // closed on Close; ends dials in flight

	refusedLog Throttle // "too many connections"
	dialLog    Throttle // "target unreachable"

	mu      sync.Mutex
	closed  bool
	conns   map[net.Conn]struct{} // both ends of every open connection
	running sync.WaitGroup        // accept loops and connections
	once    sync.Once
}

// Start checks cfg, listens on one socket per port and forwards until ctx ends or Close.
// Nothing is left listening when it returns an error.
//
// Start opens the socket directory once, checks that descriptor, and makes, chowns,
// chmods and later removes every socket relative to it. On Linux it binds through
// /proc/self/fd/N, so a directory renamed or replaced after the check cannot redirect a
// socket; elsewhere it binds through the directory's name and refuses to go on if that
// name stops naming the directory it checked. Before it chowns or chmods a socket, or
// removes one, it checks that the entry is a socket of this user's with one link.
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
	dir := filepath.Dir(cfg.UDSPath)
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("vsock: socket directory %s: %w", dir, err)
	}
	via, byFD := entryDir(fd, dir)
	if err := checkDir(fd, dir, cfg, byFD); err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	f := &Forwarder{
		cfg:   cfg,
		dir:   dir,
		fd:    fd,
		via:   via,
		byFD:  byFD,
		paths: map[uint32]string{},
		slots: make(chan struct{}, cfg.MaxConns),
		stop:  make(chan struct{}),
		conns: map[net.Conn]struct{}{},
	}
	for _, port := range slices.Sorted(maps.Keys(cfg.Ports)) {
		path := PortPath(cfg.UDSPath, port)
		lis, err := f.listen(ctx, filepath.Base(path))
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

// Close stops every listener, removes its socket file from the directory Start checked,
// ends the connections in flight and waits for every goroutine of the forwarder. It is
// safe to call more than once.
func (f *Forwarder) Close() {
	f.once.Do(func() {
		close(f.stop)
		for _, l := range f.lis {
			_ = l.Close()
		}
		for _, name := range f.names {
			f.removeOwn(name)
		}
		_ = unix.Close(f.fd)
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
		if err := checkTarget(cfg, port, target); err != nil {
			return err
		}
		// Firecracker connects to the port's path as the host names it, or inside the jail
		// as "/" + base(dir) + "/" + name. The path the forwarder binds is measured in listen.
		path := PortPath(cfg.UDSPath, port)
		if cfg.Chroot != "" {
			path = "/" + filepath.Base(filepath.Dir(path)) + "/" + filepath.Base(path)
		}
		if err := fits(path); err != nil {
			return err
		}
	}
	switch {
	case cfg.Group < 0:
		return fmt.Errorf("vsock: group %d is not a gid", cfg.Group)
	case cfg.Chroot != "" && cfg.Group == 0:
		return errors.New("vsock: Chroot needs Group, the jail's gid")
	}
	return nil
}

// checkTarget refuses a target that is not a loopback host:port, or, with Dial, an empty
// one.
func checkTarget(cfg Config, port uint32, target string) error {
	if cfg.Dial != nil {
		if target == "" {
			return fmt.Errorf("vsock: port %d has no target", port)
		}
		return nil
	}
	host, p, err := net.SplitHostPort(target)
	if err != nil || !loopback.Host(host) {
		return fmt.Errorf("vsock: port %d: target %q is not a loopback host:port", port, target)
	}
	if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
		return fmt.Errorf("vsock: port %d: target %q has no valid port", port, target)
	}
	return nil
}

// fits refuses a socket path longer than sun_path holds.
func fits(path string) error {
	if len(path) > maxPath {
		return fmt.Errorf("vsock: socket path %q is %d bytes, longer than the %d a Unix socket allows", path, len(path), maxPath)
	}
	return nil
}

// entryDir returns the path through which the forwarder names entries of the directory
// that fd holds. On Linux that is /proc/self/fd/N, which reaches that directory even when
// its own path has come to name something else; byFD reports that. Elsewhere, or with no
// /proc, it is the directory's path.
func entryDir(fd int, dir string) (via string, byFD bool) {
	if !testByPath && (runtime.GOOS == "linux" || runtime.GOOS == "android") {
		p := "/proc/self/fd/" + strconv.Itoa(fd)
		var a, b unix.Stat_t
		if unix.Stat(p, &a) == nil && unix.Fstat(fd, &b) == nil && a.Dev == b.Dev && a.Ino == b.Ino {
			return p, true
		}
	}
	return dir, false
}

// checkDir refuses a socket directory that is not this user's, that gives others any
// access, or that gives its group more than cfg allows. Since the sockets get their final
// mode only after bind, this is what keeps anyone else from connecting in that moment.
func checkDir(fd int, dir string, cfg Config, byFD bool) error {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("vsock: socket directory %s: %w", dir, err)
	}
	perm := uint32(st.Mode) & 0o7777 //nolint:unconvert // Stat_t.Mode is uint16 on macOS and the BSDs
	switch {
	case int(st.Uid) != os.Geteuid():
		return fmt.Errorf("vsock: directory %s does not belong to this user", dir)
	case perm&0o007 != 0:
		return fmt.Errorf("vsock: directory %s gives others access (mode %#o)", dir, perm)
	case cfg.Group == 0 && perm&0o070 != 0:
		return fmt.Errorf("vsock: directory %s gives its group access and no Group is set (mode %#o)", dir, perm)
	case cfg.Group != 0 && int(st.Gid) != cfg.Group:
		return fmt.Errorf("vsock: directory %s has group %d, not Group %d", dir, st.Gid, cfg.Group)
	case cfg.Group != 0 && perm&0o010 == 0:
		return fmt.Errorf("vsock: directory %s does not let group %d enter it (mode %#o)", dir, cfg.Group, perm)
	case cfg.Group != 0 && perm&0o020 != 0 && perm&0o1000 == 0:
		return fmt.Errorf("vsock: directory %s lets its group write without the sticky bit (mode %#o)", dir, perm)
	}
	if cfg.Chroot == "" {
		return nil
	}
	var parent, root unix.Stat_t
	if err := unix.Fstatat(fd, "..", &parent, 0); err != nil {
		return fmt.Errorf("vsock: socket directory %s: %w", dir, err)
	}
	if err := unix.Stat(cfg.Chroot, &root); err != nil {
		return fmt.Errorf("vsock: chroot %s: %w", cfg.Chroot, err)
	}
	switch {
	case parent.Dev != root.Dev || parent.Ino != root.Ino:
		return fmt.Errorf("vsock: directory %s is not directly in the chroot %s", dir, cfg.Chroot)
	case int(root.Gid) != cfg.Group:
		return fmt.Errorf("vsock: chroot %s has group %d, not Group %d (the jailer gives it --gid)", cfg.Chroot, root.Gid, cfg.Group)
	case perm&0o1030 != 0o1030:
		return fmt.Errorf("vsock: directory %s needs mode 01770 in a jail, so Firecracker can create uds_path there (mode %#o)", dir, perm)
	case !byFD:
		// The jail owns the chroot and can rename the directory at any time, so every
		// step must go through the descriptor.
		return errors.New("vsock: Chroot needs /proc/self/fd, which only Linux has")
	}
	return nil
}

// Set only by tests. The hooks run at the moments another user who can rename the
// directory or its entries would have to win: between the last check and the bind,
// between the bind and the check after it, and between the check of a stale socket and
// the probe that connects to it. testByPath makes entryDir name entries by the
// directory's path even on Linux, so the fallback runs everywhere.
var (
	testHookBeforeBind  func()
	testHookAfterBind   func()
	testHookBeforeProbe func()
	testByPath          bool
)

func hook(h func()) {
	if h != nil {
		h()
	}
}

// notSocket says why st is not a plain socket: another kind of file, or a socket with
// more than one name (a hard link made to point somewhere it should not). It is empty
// for a socket with one link.
func notSocket(st *unix.Stat_t) string {
	switch {
	case st.Mode&unix.S_IFMT != unix.S_IFSOCK:
		return "is not a socket"
	case st.Nlink != 1:
		return "has more than one link"
	}
	return ""
}

// notOwnSocket is notSocket that also requires the socket to belong to this user. In a
// directory others may write, the sticky bit keeps everyone but its owner, the
// directory's owner and root from removing or renaming such an entry, so it stays what
// was checked.
func notOwnSocket(st *unix.Stat_t) string {
	if why := notSocket(st); why != "" {
		return why
	}
	if int(st.Uid) != os.Geteuid() {
		return "belongs to another user"
	}
	return ""
}

// ownSocket checks the entry name of the forwarder's directory itself, not what a
// symlink there points to.
func (f *Forwarder) ownSocket(name string) error {
	var st unix.Stat_t
	if err := unix.Fstatat(f.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	if why := notOwnSocket(&st); why != "" {
		return errors.New(why)
	}
	return nil
}

// removeOwn removes name from the forwarder's directory if it is a socket of this
// user's, and leaves anything else alone.
func (f *Forwarder) removeOwn(name string) {
	if f.ownSocket(name) == nil {
		_ = unix.Unlinkat(f.fd, name, 0)
	}
}

// chmodEntry gives the entry name itself mode, never what a symlink there points to. Linux
// honours AT_SYMLINK_NOFOLLOW for fchmodat only through fchmodat2 (6.6 and later), and
// x/sys reports EOPNOTSUPP on an older kernel; then it chmods without the flag. That is
// safe because the caller has just found a socket of this user's there, which no one but
// this user, the directory's owner (this user, see checkDir) or root can replace.
func chmodEntry(dirfd int, name string, mode uint32) error {
	err := unix.Fchmodat(dirfd, name, mode, unix.AT_SYMLINK_NOFOLLOW)
	if errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTSUP) {
		err = unix.Fchmodat(dirfd, name, mode, 0)
	}
	return err
}

// sameDir refuses to go on when the directory's path no longer names the directory the
// forwarder checked. It is needed only where entries go by that path (byFD is false).
func (f *Forwarder) sameDir() error {
	if f.byFD {
		return nil
	}
	var a, b unix.Stat_t
	if err := unix.Lstat(f.dir, &a); err != nil {
		return fmt.Errorf("vsock: socket directory %s: %w", f.dir, err)
	}
	if err := unix.Fstat(f.fd, &b); err != nil {
		return fmt.Errorf("vsock: socket directory %s: %w", f.dir, err)
	}
	if a.Dev != b.Dev || a.Ino != b.Ino {
		return fmt.Errorf("vsock: socket directory %s was replaced after the check", f.dir)
	}
	return nil
}

// listen binds the socket name in the forwarder's directory and gives it mode 0600, or
// group Group and mode 0660. A stale socket there is removed first; a live one, one of
// another user's, or any other kind of file, is refused.
func (f *Forwarder) listen(ctx context.Context, name string) (*net.UnixListener, error) {
	shown := filepath.Join(f.dir, name)
	at := f.via + "/" + name
	if err := fits(at); err != nil {
		return nil, err
	}
	if err := f.clearStale(ctx, name, shown); err != nil {
		return nil, err
	}
	if err := f.sameDir(); err != nil {
		return nil, err
	}
	hook(testHookBeforeBind)
	lis, err := net.ListenUnix("unix", &net.UnixAddr{Name: at, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("vsock: listen on %s: %w", shown, err)
	}
	lis.SetUnlinkOnClose(false) // Close removes it through fd
	hook(testHookAfterBind)
	if err := f.sameDir(); err != nil {
		_ = lis.Close()
		// The swap may have come after the bind, which then made the socket in the checked
		// directory. One made in the other directory is left there: only its path reaches
		// it, and that path is no longer the forwarder's to follow.
		f.removeOwn(name)
		return nil, err
	}
	// The chown and the chmod reach name in the checked directory, whatever the path did
	// in between. Off Linux the directory can be swapped away before the bind and back
	// after it, so that the bind went elsewhere and someone else's file has the name here.
	// A socket of this user's with one link is the one just bound: no one else can make it.
	if err := f.ownSocket(name); err != nil {
		_ = lis.Close()
		return nil, fmt.Errorf("vsock: %s is not the socket just bound: %w", shown, err)
	}
	f.names = append(f.names, name)
	// Until the chmod the socket has the umask's mode, but checkDir let no one past the
	// directory but this user and, with Group, the group the socket is meant for.
	mode := uint32(0o600)
	if f.cfg.Group != 0 {
		if err := unix.Fchownat(f.fd, name, -1, f.cfg.Group, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			_ = lis.Close()
			return nil, fmt.Errorf("vsock: giving %s to group %d: %w", shown, f.cfg.Group, err)
		}
		mode = 0o660
	}
	if err := chmodEntry(f.fd, name, mode); err != nil {
		_ = lis.Close()
		return nil, fmt.Errorf("vsock: %s: %w", shown, err)
	}
	return lis, nil
}

// clearStale removes the socket name if it is stale: this user's, and nothing listens on
// it. Anything else there is refused and left alone.
func (f *Forwarder) clearStale(ctx context.Context, name, shown string) error {
	var st unix.Stat_t
	switch err := unix.Fstatat(f.fd, name, &st, unix.AT_SYMLINK_NOFOLLOW); {
	case errors.Is(err, unix.ENOENT):
		return nil
	case err != nil:
		return fmt.Errorf("vsock: %s: %w", shown, err)
	}
	if why := notOwnSocket(&st); why != "" {
		return fmt.Errorf("vsock: %s exists and %s", shown, why)
	}
	live, err := f.probe(ctx, name, &st)
	if err != nil {
		return fmt.Errorf("vsock: %s: %w", shown, err)
	}
	if live {
		return fmt.Errorf("vsock: %s is in use", shown)
	}
	// Remove only the entry that was probed.
	var now unix.Stat_t
	if err := unix.Fstatat(f.fd, name, &now, unix.AT_SYMLINK_NOFOLLOW); err != nil || now.Dev != st.Dev || now.Ino != st.Ino {
		return fmt.Errorf("vsock: %s changed while it was checked", shown)
	}
	if err := unix.Unlinkat(f.fd, name, 0); err != nil {
		return fmt.Errorf("vsock: removing the stale socket %s: %w", shown, err)
	}
	return nil
}

// probe reports whether something listens on the socket name, which st describes. On
// Linux it opens that very entry and connects through /proc/self/fd, so no path is
// followed. Elsewhere it connects by path once the path still names st; whoever can
// rename the directory could swap it in the moment before the connect, which then only
// connects and closes (see the RFC's Design).
func (f *Forwarder) probe(ctx context.Context, name string, st *unix.Stat_t) (bool, error) {
	errChanged := errors.New("changed while it was checked")
	path := f.via + "/" + name
	if canPin {
		fd, pst, err := pinSocket(f.fd, name)
		if err != nil {
			return false, err
		}
		defer func() { _ = unix.Close(fd) }()
		if pst.Dev != st.Dev || pst.Ino != st.Ino {
			return false, errChanged
		}
		path = procFD(fd)
		hook(testHookBeforeProbe)
	} else {
		hook(testHookBeforeProbe)
		if err := f.sameDir(); err != nil {
			return false, err
		}
		var lst unix.Stat_t
		if err := unix.Lstat(path, &lst); err != nil || lst.Dev != st.Dev || lst.Ino != st.Ino {
			return false, errChanged
		}
	}
	c, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", path)
	if err != nil {
		return false, nil
	}
	_ = c.Close()
	return true, nil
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
			if ok, n := f.refusedLog.Allow(time.Now()); ok {
				log.Warn().Str("decision", "refused").Int("max_conns", f.cfg.MaxConns).Int("suppressed", n).
					Msg("vsock: too many connections")
			}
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
	host, err := f.dial(ctx, target)
	cancel()
	if err != nil {
		if ok, n := f.dialLog.Allow(time.Now()); ok {
			log.Warn().Str("decision", "dial_failed").Err(err).Int("suppressed", n).Msg("vsock: target unreachable")
		}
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
	up, down := Splice(guest, host, f.cfg.IdleTimeout)
	log.Info().Str("decision", "forwarded").Int64("bytes_up", up).Int64("bytes_down", down).
		Dur("took", time.Since(start)).Msg("vsock: connection closed")
}

// dial opens the host end: Config.Dial when set, else a TCP connection that may only
// reach a loopback address.
func (f *Forwarder) dial(ctx context.Context, target string) (net.Conn, error) {
	if f.cfg.Dial != nil {
		return f.cfg.Dial(ctx, target)
	}
	d := net.Dialer{ControlContext: func(_ context.Context, _, address string, _ syscall.RawConn) error {
		if !loopback.Addr(address) {
			return fmt.Errorf("vsock: %s is not a loopback address", address)
		}
		return nil
	}}
	return d.DialContext(ctx, "tcp", target)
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
