//go:build linux

package firecracker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/inorbithr/ahto/src/egress"
	"github.com/inorbithr/ahto/src/internal/cgroup2"
	"github.com/inorbithr/ahto/src/internal/tail"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
	"github.com/inorbithr/ahto/src/vsock"
)

// Provider runs sandboxes as Firecracker microVMs. It is safe for concurrent use.
type Provider struct {
	cfg Config
	h   *host
}

// action is the body of a PUT to /actions.
type action struct {
	ActionType string `json:"action_type"`
}

// host is the provider's state on Linux: the checked paths, the locks on the base
// directory, the parent cgroup and the uid range, and the live sandboxes.
type host struct {
	jailer, firecracker, kernel, rootfs, base, mkfs string // resolved and checked
	jails                                           string // base/<firecracker file name>
	cgroups                                         string // the parent cgroup's directory
	locks                                           []*os.File
	madeBase                                        bool // New made base, so Close removes it when empty

	mu       sync.Mutex
	slots    []*vm           // index is the uid slot; nil is free
	sweeping map[string]bool // ids Sweep is removing; Create refuses them meanwhile
}

// unlock lets another provider take what this one held.
func (h *host) unlock() error {
	var errs []error
	for _, f := range h.locks {
		errs = append(errs, f.Close())
	}
	h.locks = nil
	return errors.Join(errs...)
}

// Bounds on waiting for a cgroup to empty. Tests shorten them.
var (
	// stopWait bounds how long Stop waits for the guest to power off before it kills it.
	stopWait = 10 * time.Second
	// killWait bounds how long a killed cgroup may take to empty.
	killWait = 10 * time.Second
	// sweepHook runs in Sweep between listing a directory and removing what it found.
	sweepHook func()
)

// New checks cfg and takes the base directory for this provider. It needs root. Jails
// and cgroups an earlier provider left in the base directory are removed.
func New(cfg Config) (*Provider, error) {
	if os.Geteuid() != 0 {
		return nil, errors.New("firecracker: the jailer needs root")
	}
	cfg, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	h := &host{slots: make([]*vm, cfg.MaxSandboxes), sweeping: map[string]bool{}}
	for _, f := range []struct {
		dst *string
		src string
	}{{&h.jailer, cfg.Jailer}, {&h.firecracker, cfg.Firecracker}, {&h.kernel, cfg.Kernel}, {&h.rootfs, cfg.Rootfs}} {
		if *f.dst, err = trustedPath(f.src, false); err != nil {
			return nil, err
		}
	}
	mkfs := cfg.Mkfs
	if mkfs == "" {
		mkfs = "/usr/sbin/mkfs.ext4"
		if _, err := os.Stat(mkfs); err != nil {
			mkfs = "/sbin/mkfs.ext4"
		}
	}
	if h.mkfs, err = trustedPath(mkfs, false); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(cfg.BaseDir); errors.Is(err, fs.ErrNotExist) {
		h.madeBase = true
	}
	if err := os.MkdirAll(cfg.BaseDir, 0o700); err != nil {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	if h.base, err = trustedPath(cfg.BaseDir, true); err != nil {
		return nil, err
	}
	if err := devicesAllowed(h.base); err != nil {
		return nil, err
	}
	h.jails = filepath.Join(h.base, filepath.Base(h.firecracker))
	if err := os.Mkdir(h.jails, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fmt.Errorf("firecracker: %w", err)
	}
	if _, err := trustedPath(h.jails, true); err != nil {
		return nil, err
	}
	if err := h.claim(cfg); err != nil {
		_ = h.unlock()
		return nil, err
	}
	p := &Provider{cfg: cfg, h: h}
	if err := p.Sweep(context.Background()); err != nil {
		_ = h.unlock()
		return nil, err
	}
	return p, nil
}

// claim takes, for this provider alone, the base directory, the parent cgroup and the
// uid range, after checking that no user or group of the host has an id in that range.
// Two providers that share any of them would sweep or run as each other's sandboxes.
func (h *host) claim(cfg Config) error {
	if err := idsFree(cfg.UIDBase, cfg.MaxSandboxes); err != nil {
		return err
	}
	base, err := os.OpenFile(filepath.Join(h.base, ".lock"), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	h.locks = append(h.locks, base)
	if err := syscall.Flock(int(base.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { //nolint:gosec // a file descriptor fits an int
		return fmt.Errorf("firecracker: another provider uses %s: %w", h.base, err)
	}
	if err := stillAt(base, filepath.Join(h.base, ".lock")); err != nil {
		return err
	}
	h.cgroups = filepath.Join(cgroupRoot, cfg.ParentCgroup)
	cg, err := lockCgroup(h.cgroups)
	if err != nil {
		return err
	}
	h.locks = append(h.locks, cg)
	ids, err := lockIDs(idLockFile, cfg.UIDBase, cfg.MaxSandboxes)
	if err != nil {
		return err
	}
	h.locks = append(h.locks, ids)
	return nil
}

// Sweep removes every jail and sandbox cgroup this provider does not run: what a
// provider that died left behind. New calls it. Each id is checked against the live
// sandboxes right before it is removed and held from Create while it is, so a sandbox
// created while Sweep runs is never swept.
func (p *Provider) Sweep(ctx context.Context) error {
	var errs []error
	for _, dir := range []string{p.h.cgroups, p.h.jails} {
		entries, err := os.ReadDir(dir)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
		if sweepHook != nil {
			sweepHook()
		}
		for _, e := range entries {
			id := e.Name()
			if !e.IsDir() || !sandbox.ValidID(id) || !p.h.startSweep(id) {
				continue
			}
			if err := cgroup2.Kill(ctx, filepath.Join(p.h.cgroups, id), killWait); err != nil {
				errs = append(errs, err)
			} else if err := os.RemoveAll(filepath.Join(p.h.jails, id)); err != nil {
				errs = append(errs, err)
			}
			p.h.endSweep(id)
		}
	}
	return errors.Join(errs...)
}

// startSweep marks id as being swept, unless a sandbox with that id is live.
func (h *host) startSweep(id string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, v := range h.slots {
		if v != nil && v.j.id == id {
			return false
		}
	}
	h.sweeping[id] = true
	return true
}

func (h *host) endSweep(id string) {
	h.mu.Lock()
	delete(h.sweeping, id)
	h.mu.Unlock()
}

// Close destroys every sandbox still alive, removes what the provider made once it is
// empty (the parent cgroup, the jails directory, and the base directory when New made
// it) and lets another provider take the base directory. What is not empty is left in
// place and named in the error, never forced.
func (p *Provider) Close() error {
	p.h.mu.Lock()
	var live []*vm
	for _, v := range p.h.slots {
		if v != nil {
			live = append(live, v)
		}
	}
	p.h.mu.Unlock()
	var errs []error
	for _, v := range live {
		errs = append(errs, v.Destroy(context.Background()))
	}
	errs = append(errs, p.h.tidy(), p.h.unlock())
	return errors.Join(errs...)
}

// tidy removes the parent cgroup, the jails directory and, when New made it, the base
// directory, each only when empty. It runs while this provider still holds every lock,
// so no other provider can be using them: a provider that wants the same base or
// cgroup locks it first and then checks, with stillAt, that what it locked is still the
// one at that path. One that opened the lock file or the cgroup before tidy removed
// it therefore gives up instead of holding a lock on something no longer there. The
// locks are taken in one order (base, cgroup, uids), and tidy removes in the reverse
// (cgroup, jails, the base's lock file, base), so the base lock, taken first, is the
// last thing to go and a provider that wins it next starts from a clean slate.
func (h *host) tidy() error {
	if h.cgroups == "" || h.jails == "" || len(h.locks) == 0 {
		return nil // claim never finished; nothing here is this provider's
	}
	var left []string
	gone := func(dir string) bool {
		err := os.Remove(dir)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			return true
		}
		left = append(left, dir)
		return false
	}
	gone(h.cgroups)
	if gone(h.jails) && h.madeBase {
		if err := os.Remove(filepath.Join(h.base, ".lock")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			left = append(left, h.base)
		} else {
			gone(h.base)
		}
	}
	if len(left) > 0 {
		return fmt.Errorf("firecracker: left in place, not empty: %s", strings.Join(left, ", "))
	}
	return nil
}

// stillAt checks that f, just locked, is still the file at path: a provider that closed
// may have removed it between this one's open and its lock (see tidy).
func stillAt(f *os.File, path string) error {
	var held, now unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &held); err != nil { //nolint:gosec // a file descriptor fits an int
		return fmt.Errorf("firecracker: %w", err)
	}
	if err := unix.Lstat(path, &now); err != nil || held.Dev != now.Dev || held.Ino != now.Ino {
		return fmt.Errorf("firecracker: %s was removed by a provider that closed meanwhile; try again", path)
	}
	return nil
}

// Create starts a sandbox: a jail, Firecracker in it under the jailer, the VM
// configured and checked, and the guest agent's hello.
func (p *Provider) Create(ctx context.Context, spec sandbox.Spec) (sandbox.Sandbox, error) {
	s, err := resolve(spec)
	if err != nil {
		return nil, err
	}
	v := &vm{p: p}
	v.ctx, v.cancel = context.WithCancel(context.Background())
	if err := p.h.reserve(v, s); err != nil {
		v.cancel()
		return nil, err
	}
	if err := v.boot(ctx, spec.Egress); err != nil {
		if derr := v.Destroy(context.Background()); derr != nil {
			err = errors.Join(err, derr)
		}
		return nil, err
	}
	return v, nil
}

// reserve gives v a free uid slot and its jail, refusing an id in use.
func (h *host) reserve(v *vm, s size) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sweeping[s.id] {
		return fmt.Errorf("firecracker: sandbox %s is being swept; try again", s.id)
	}
	free := -1
	for i, o := range h.slots {
		switch {
		case o != nil && o.j.id == s.id:
			return fmt.Errorf("firecracker: sandbox %s exists", s.id)
		case o == nil && free < 0:
			free = i
		}
	}
	if free < 0 {
		return fmt.Errorf("firecracker: all %d sandboxes are in use", len(h.slots))
	}
	v.slot = free
	v.j = jail{
		id: s.id, uid: v.p.cfg.UIDBase + free,
		dir:     filepath.Join(h.jails, s.id),
		cgroup:  filepath.Join(h.cgroups, s.id),
		workMiB: s.workMiB, machine: s.machine,
	}
	v.j.root = filepath.Join(v.j.dir, "root")
	h.slots[free] = v
	return nil
}

// vm is one sandbox.
type vm struct {
	p      *Provider
	j      jail
	slot   int
	ctx    context.Context // ends on Destroy; the gate and forwarder run under it
	cancel context.CancelFunc

	api   *client
	agent wire.Client
	proxy string // the guest's proxy URL; empty without egress
	gate  *egress.Server
	fwd   *vsock.Forwarder
	log   tail.Buffer // the jailer's and Firecracker's last output

	pid      int           // Firecracker, as the host sees it
	bootTime time.Duration // from the jailer's start to the agent's hello

	mu        sync.Mutex
	destroyed bool
}

var _ sandbox.Sandbox = (*vm)(nil)

func (v *vm) ID() string { return v.j.id }

// boot builds the jail, starts Firecracker in it and waits for the agent.
func (v *vm) boot(ctx context.Context, eg *sandbox.Egress) error {
	j, h := v.j, v.p.h
	v.log.Max = 4096
	if err := os.Mkdir(j.dir, 0o700); err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	// The chroot stays root's, readable by the jail's group, until the jailer gives it to
	// the jail; everything in it is made before then.
	if err := mkdirOwned(j.root, 0o750, j.uid); err != nil {
		return err
	}
	if err := placeImage(h.kernel, j.root+jailKernel); err != nil {
		return err
	}
	if err := placeImage(h.rootfs, j.root+jailRootfs); err != nil {
		return err
	}
	if err := makeWork(ctx, h.mkfs, j.root+jailWork, j.workMiB, j.uid); err != nil {
		return err
	}
	// Firecracker makes its vsock socket here and the forwarder makes one per port; the
	// sticky bit keeps the jail from removing the forwarder's.
	if err := mkdirOwned(filepath.Dir(j.root+jailVsock), 0o1770, j.uid); err != nil {
		return err
	}
	if eg != nil {
		if err := v.startEgress(eg); err != nil {
			return err
		}
	}
	bootCtx, cancel := context.WithTimeout(ctx, v.p.cfg.BootTimeout)
	defer cancel()
	start := time.Now()
	if err := v.jailer(bootCtx); err != nil {
		return err
	}
	pid, err := jailPID(j.cgroup, j.uid)
	if err != nil {
		return err
	}
	v.pid = pid
	v.api = newClient(func(ctx context.Context) (net.Conn, error) { return vsock.DialUnix(ctx, j.root+jailAPI) })
	v.agent = wire.Client{Dial: func(ctx context.Context) (net.Conn, error) {
		return vsock.Dial(ctx, j.root+jailVsock, wire.AgentPort)
	}}
	info, err := v.api.waitReady(bootCtx)
	if err != nil {
		return v.fail(err)
	}
	if err := checkVersion(info.VMMVersion); err != nil {
		return err
	}
	for _, c := range j.machine.configure() {
		if err := v.api.put(bootCtx, c.path, c.body); err != nil {
			return v.fail(err)
		}
	}
	got, err := v.api.vmConfig(bootCtx)
	if err != nil {
		return v.fail(err)
	}
	if err := j.machine.checkConfig(got); err != nil {
		return err
	}
	if err := v.api.put(bootCtx, "/actions", action{ActionType: "InstanceStart"}); err != nil {
		return v.fail(err)
	}
	if err := v.waitAgent(bootCtx); err != nil {
		return v.fail(err)
	}
	v.bootTime = time.Since(start)
	return nil
}

// fail adds Firecracker's last output to err.
func (v *vm) fail(err error) error { return fmt.Errorf("%w%s", err, v.log.Suffix()) }

// startEgress starts the sandbox's gate and the forwarder from the guest's EgressPort to
// it.
func (v *vm) startEgress(eg *sandbox.Egress) error {
	gate, err := egress.StartGate(v.ctx, egress.Gate{Hosts: eg.Hosts, Ports: eg.Ports, Decided: eg.Report, Route: eg.Route})
	if err != nil {
		return fmt.Errorf("firecracker: egress gate: %w", err)
	}
	v.gate = gate
	u, err := url.Parse(gate.URL())
	if err != nil {
		return fmt.Errorf("firecracker: egress gate: %w", err)
	}
	v.fwd, err = vsock.Start(v.ctx, vsock.Config{
		UDSPath: v.j.root + jailVsock, Group: v.j.uid, Chroot: v.j.root,
		Ports: map[uint32]string{wire.EgressPort: u.Host},
	})
	if err != nil {
		return fmt.Errorf("firecracker: egress forwarder: %w", err)
	}
	v.proxy = (&url.URL{Scheme: "http", User: url.UserPassword("ahto", gate.Token()), Host: wire.ProxyAddr}).String()
	return nil
}

// jailer runs the jailer, which forks Firecracker into the jail and exits.
func (v *vm) jailer(ctx context.Context) error {
	r, w, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	cmd := v.p.jailerCmd(ctx, v.j)
	cmd.Stdout, cmd.Stderr = w, w
	cmd.WaitDelay = time.Second
	err = cmd.Start()
	_ = w.Close() // Firecracker keeps the write end until it exits
	if err != nil {
		_ = r.Close()
		return fmt.Errorf("firecracker: start the jailer: %w", err)
	}
	go func() {
		_, _ = io.Copy(&v.log, r)
		_ = r.Close()
	}()
	if err := cmd.Wait(); err != nil {
		time.Sleep(50 * time.Millisecond) // let the last words arrive
		return fmt.Errorf("firecracker: jailer: %w%s", err, v.log.Suffix())
	}
	return nil
}

// waitAgent pings the agent until it answers.
func (v *vm) waitAgent(ctx context.Context) error {
	for {
		try, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := v.agent.Ping(try)
		cancel()
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("firecracker: the guest agent never answered: %w", err)
		case <-time.After(5 * time.Millisecond):
		}
	}
}

// noProxy is the guest's NO_PROXY: only the loopback names.
const noProxy = "127.0.0.1,localhost"

// Exec runs req in the guest. With egress, the proxy variables are added to req.Env, and
// the loopback names skip the proxy: a client sends an Egress.Route request straight to
// the proxy's address, which a proxy client would wrap in a CONNECT the gate refuses.
func (v *vm) Exec(ctx context.Context, req sandbox.ExecRequest, emit func(sandbox.Event)) (int, error) {
	if err := req.Validate(); err != nil {
		return 0, err
	}
	if v.proxy != "" {
		req.Env = sandbox.WithEnv(req.Env,
			"HTTPS_PROXY="+v.proxy, "HTTP_PROXY="+v.proxy, "https_proxy="+v.proxy, "http_proxy="+v.proxy,
			"NO_PROXY="+noProxy, "no_proxy="+noProxy)
	}
	return v.agent.Exec(ctx, req, emit)
}

func (v *vm) CopyIn(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	if _, err := sandbox.CleanPath(path); err != nil {
		return err
	}
	return v.agent.Put(ctx, path, data, mode)
}

func (v *vm) CopyOut(ctx context.Context, path string) ([]byte, error) {
	if _, err := sandbox.CleanPath(path); err != nil {
		return nil, err
	}
	return v.agent.Get(ctx, path)
}

// Stop asks the guest agent to power off, which flushes the work disk and ends
// Firecracker, and waits for that; when ctx ends first, the jail is killed. The wait is
// bounded by stopWait even when ctx has no deadline: a guest that does not power off by
// then is killed, and Stop says so in its error. When the
// agent does not answer, Firecracker's Ctrl+Alt+Del is tried instead: the guest's init
// takes it as a power off, though a guest kernel whose keyboard driver does not bind
// never sees it (the pinned 6.18 kernel's i8042 probe fails), so it is only the fallback.
func (v *vm) Stop(ctx context.Context) error {
	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	err := v.agent.PowerOff(short)
	cancel()
	if err != nil && v.api != nil {
		short, cancel = context.WithTimeout(ctx, 2*time.Second)
		_ = v.api.put(short, "/actions", action{ActionType: "SendCtrlAltDel"})
		cancel()
	}
	wait, cancel := context.WithTimeout(ctx, stopWait)
	defer cancel()
	if err := cgroup2.WaitEmpty(wait, v.j.cgroup); err == nil {
		return nil
	}
	kerr := cgroup2.Kill(context.Background(), v.j.cgroup, killWait)
	if ctx.Err() == nil { // the bound ran out, not the caller's ctx
		return errors.Join(fmt.Errorf("firecracker: sandbox %s did not power off within %s; killed it", v.j.id, stopWait), kerr)
	}
	return kerr
}

// Destroy kills what is left of the sandbox and removes its cgroup and jail.
func (v *vm) Destroy(ctx context.Context) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.destroyed {
		return nil
	}
	v.cancel()
	if v.fwd != nil {
		v.fwd.Close()
	}
	if v.gate != nil {
		v.gate.Close()
	}
	if v.api != nil {
		v.api.close()
	}
	if err := cgroup2.Kill(ctx, v.j.cgroup, killWait); err != nil {
		return err // the slot stays taken: its uid may still run
	}
	if err := os.RemoveAll(v.j.dir); err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	v.destroyed = true
	h := v.p.h
	h.mu.Lock()
	if h.slots[v.slot] == v {
		h.slots[v.slot] = nil
	}
	h.mu.Unlock()
	return nil
}

// mkdirOwned makes dir as root with group gid and mode.
func mkdirOwned(dir string, mode fs.FileMode, gid int) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	if err := os.Lchown(dir, 0, gid); err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	perm := mode.Perm()
	if mode&0o1000 != 0 {
		perm |= os.ModeSticky
	}
	if err := os.Chmod(dir, perm); err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	return nil
}
