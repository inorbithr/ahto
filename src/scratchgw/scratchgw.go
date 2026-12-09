// Package scratchgw starts a scratch `ahto serve` as a child process: a private data folder
// and a home of its own, a free loopback port, and an environment of a few variables plus what
// the caller adds, so no token, config or port of the machine reaches it. It is isolated from
// the network on purpose (RFC 0031, issue 1355): p2p is off, so the child has no node identity,
// no key, no listen address but the loopback one, no DHT, NAT mapping or bootstrap dial, and
// the advisory feed's first sync is off. Start resolves the child's settings first and refuses
// to run one that would enable p2p or listen off loopback. The bench's per-task cut gateway
// and the gateway probes of src/protocol both use it.
package scratchgw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/internal/procgroup"
	"github.com/inorbithr/ahto/src/testwait"
)

// Query and search memory of a scratch gateway, as for any local serve (the owner's limits).
const (
	QueryMemory  = "2GB"
	SearchMemory = "512MiB"
)

// PIDFile is the file in Options.Dir that holds the child's pid while it runs, for KillStale.
const PIDFile = "scratchgw.pid"

// Options is how to start one gateway.
type Options struct {
	Bin  string   // the ahto binary
	Dir  string   // HOME and XDG_DATA_HOME of the gateway: its lake is Dir/ahto/lake; a folder of this user's alone (mode 0700)
	Addr string   // a loopback host:port; empty takes a free one
	Args []string // more arguments after `serve`; --config is refused, as a file could turn p2p on
	Env  []string // more KEY=VALUE variables
	// Wait is how long the gateway has to listen and answer /readyz; zero is 30 s.
	Wait time.Duration
}

// Gateway is a running scratch gateway.
type Gateway struct {
	URL     string // http://host:port
	Addr    string
	cancel  context.CancelFunc
	done    chan struct{}
	out     *testwait.Buffer
	pidFile string
}

// Log is what the gateway has printed so far.
func (g *Gateway) Log() string { return g.out.String() }

// FreeAddr is a loopback address nothing listens on right now.
func FreeAddr(ctx context.Context) (string, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	addr := l.Addr().String()
	return addr, l.Close()
}

// Start runs the gateway and returns once the child itself has logged that it listens on its
// address and /readyz answers 200: a gateway that already holds the address answers too, but
// the child then fails to bind and never logs it, so Start cannot pass against another
// gateway. On any failure the child is killed and waited for before Start returns.
func Start(ctx context.Context, o Options) (*Gateway, error) {
	addr := o.Addr
	if addr == "" {
		var err error
		if addr, err = FreeAddr(ctx); err != nil {
			return nil, err
		}
	}
	if o.Wait == 0 {
		o.Wait = 30 * time.Second
	}
	if err := datadir.Private(o.Dir); err != nil {
		return nil, fmt.Errorf("the scratch gateway's folder: %w", err)
	}
	for _, a := range o.Args {
		if a == "--config" || strings.HasPrefix(a, "--config=") {
			return nil, errors.New("a scratch gateway takes no --config: a file could turn p2p on")
		}
	}
	env := childEnv(o)
	if err := CheckIsolated(addr, env); err != nil {
		return nil, err
	}
	KillStale(o.Dir, o.Bin)
	args := append([]string{"serve", "--listen", addr, "--otlp-listen", "off"}, o.Args...)
	cctx, cancel := context.WithCancel(ctx)
	cmd := exec.CommandContext(cctx, o.Bin, args...) //nolint:gosec // the caller's ahto binary
	cmd.Dir = o.Dir
	cmd.Env = env
	out := &testwait.Buffer{}
	cmd.Stdout, cmd.Stderr = out, out
	procgroup.Kill(cmd) // cancelling cctx kills the whole group
	procgroup.DieWithParent(cmd)
	cmd.WaitDelay = 5 * time.Second
	// Started from a goroutine that holds its thread while the child runs: Pdeathsig fires
	// when that thread exits.
	waited, err := procgroup.StartHeld(cmd)
	if err != nil {
		cancel()
		return nil, err
	}
	pidFile := filepath.Join(o.Dir, PIDFile)
	_ = writePID(ctx, o.Dir, cmd.Process.Pid, addr)
	g := &Gateway{URL: "http://" + addr, Addr: addr, cancel: cancel, done: make(chan struct{}), out: out, pidFile: pidFile}
	go func() {
		// How the gateway ended goes to its own log, so a crash shows in Log() and LogTail.
		if err := <-waited; err != nil {
			_, _ = fmt.Fprintf(out, "ahto serve ended: %v\n", err)
		}
		close(g.done)
	}()
	if err := g.waitReady(ctx, o.Wait); err != nil {
		g.Stop()
		return nil, fmt.Errorf("%w; the last lines of the gateway log (peer ids masked):\n%s", err, LogTail(out.String(), 5))
	}
	return g, nil
}

// childEnv is the child's whole environment: three paths, the isolation (p2p off, no advisory
// feed sync), the owner's memory limits, then the caller's variables, which come last and win.
func childEnv(o Options) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + o.Dir, "XDG_DATA_HOME=" + o.Dir,
		"AHTO_P2P_ENABLED=false",
		"AHTO_LAKE_SECURITY_FIRST_SYNC=false",
		"AHTO_LAKE_LIMITS_QUERY_MEMORY=" + QueryMemory,
		"AHTO_LAKE_LIMITS_SEARCH_MEMORY=" + SearchMemory,
	}
	return append(env, o.Env...)
}

// settingsView is the part of the gateway's settings the isolation depends on, under the
// real keys (p2p.enabled, lake.limits.query_memory, ...): a test reads them from the real
// settings types, so a renamed key fails there. It cannot be the real types: package p2p
// imports protocol, whose own tests start a gateway through this package.
type settingsView struct {
	P2P struct {
		Enabled bool `yaml:"enabled"`
	} `yaml:"p2p"`
	Lake struct {
		Limits struct {
			QueryMemory  string `yaml:"query_memory"`
			SearchMemory string `yaml:"search_memory"`
		} `yaml:"limits"`
		Security struct {
			FirstSync bool `yaml:"first_sync"`
		} `yaml:"security"`
	} `yaml:"lake"`
}

// SetDefaults is the default of the one key that is on by default: the advisory feed sync.
func (v *settingsView) SetDefaults(config.Environment) { v.Lake.Security.FirstSync = true }

// Resolved is the settings of a child started with env, read the way `ahto serve` reads
// them from the environment (config.Env, prefix AHTO_), and no config file: the child's
// folder is new and Start refuses --config.
type Resolved struct {
	P2PEnabled   bool
	QueryMemory  string
	SearchMemory string
	FirstSync    bool
}

// Resolve reads the settings env gives a child.
func Resolve(env []string) (Resolved, error) {
	lookup := func(k string) (string, bool) {
		var v string
		var ok bool
		for _, kv := range env { // the last one wins, as in a process environment
			if name, val, found := strings.Cut(kv, "="); found && name == k {
				v, ok = val, true
			}
		}
		return v, ok
	}
	v, err := config.Load[settingsView](context.Background(), config.Test, config.Env("AHTO_", lookup))
	if err != nil {
		return Resolved{}, err
	}
	return Resolved{P2PEnabled: v.P2P.Enabled, QueryMemory: v.Lake.Limits.QueryMemory, SearchMemory: v.Lake.Limits.SearchMemory, FirstSync: v.Lake.Security.FirstSync}, nil
}

// CheckIsolated refuses a child that would reach the network: the settings env resolves to
// p2p on (a node identity, bootstrap dials, DHT, NAT mapping) or to a feed sync, or addr is
// not a loopback address. It checks what the settings resolve to, not the text of a file.
func CheckIsolated(addr string, env []string) error {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("a scratch gateway listens on a loopback address only, not %q", addr)
	}
	r, err := Resolve(env)
	if err != nil {
		return fmt.Errorf("resolving the scratch gateway's settings: %w", err)
	}
	if r.P2PEnabled {
		return errors.New("the scratch gateway's settings turn p2p on (AHTO_P2P_ENABLED): it would run a node identity and dial out; refused")
	}
	if r.FirstSync {
		return errors.New("the scratch gateway's settings let it fetch the advisory feeds (AHTO_LAKE_SECURITY_FIRST_SYNC); refused")
	}
	return nil
}

var peerID = regexp.MustCompile(`12D3KooW[A-Za-z0-9]+|Qm[A-Za-z0-9]{44}`)

// LogTail is the last n lines of a log with peer ids masked and each line cut short, for an
// error message: the whole log is never put in one.
func LogTail(log string, n int) string {
	lines := strings.Split(strings.TrimSpace(log), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for i, l := range lines {
		l = peerID.ReplaceAllString(l, "<peer>")
		if len(l) > 200 {
			l = l[:200] + "..."
		}
		lines[i] = l
	}
	return strings.Join(lines, "\n")
}

// pidRecord is what the pid file holds: the child's identity, so a stale file can never name
// another program's process (a pid is reused; the real gateway also runs `ahto serve`).
type pidRecord struct {
	PID   int    `json:"pid"`
	Start string `json:"start"` // `ps -o lstart=` of the child when it was started
	Addr  string `json:"addr"`  // its --listen address
	Dir   string `json:"dir"`   // its folder, which is also its working directory
}

// ps is the output of `ps -o <field>= -p pid` with the C locale, trimmed.
func ps(ctx context.Context, field string, pid int) (string, error) {
	cmd := exec.CommandContext(ctx, "ps", "-o", field+"=", "-p", strconv.Itoa(pid)) //nolint:gosec // a pid read from our own file
	cmd.Env = []string{"LC_ALL=C", "PATH=" + os.Getenv("PATH")}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

// procCwd is the working directory of pid with its links resolved: /proc where there is one,
// else lsof. It is "" when it cannot be told, and KillStale then kills nothing.
func procCwd(ctx context.Context, pid int) string {
	if p, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd"); err == nil {
		r, _ := filepath.EvalSymlinks(p)
		return r
	}
	out, err := exec.CommandContext(ctx, "lsof", "-a", "-d", "cwd", "-p", strconv.Itoa(pid), "-Fn").Output() //nolint:gosec // a pid read from our own file
	if err != nil {
		return ""
	}
	for l := range strings.SplitSeq(string(out), "\n") {
		if p, ok := strings.CutPrefix(l, "n"); ok {
			r, _ := filepath.EvalSymlinks(p)
			return r
		}
	}
	return ""
}

// writePID records the child's identity in dir's pid file.
func writePID(ctx context.Context, dir string, pid int, addr string) string {
	start, err := ps(ctx, "lstart", pid)
	if err != nil || start == "" {
		return "" // no identity, so nothing for KillStale to trust: it will kill nothing
	}
	b, _ := json.Marshal(pidRecord{PID: pid, Start: start, Addr: addr, Dir: dir})
	f := filepath.Join(dir, PIDFile)
	_ = os.WriteFile(f, b, 0o600)
	return f
}

// KillStale kills a scratch gateway a bench that died without cleanup left behind. It kills the
// process named by the pid file in dir only when ALL of this holds: the process started at the
// time the file records (a reused pid started later); its command line is exactly
// `<bin> serve --listen <the recorded address> ...` (the real gateway listens elsewhere); and its
// working directory is dir itself (the scratch folder, which is cmd.Dir; `ahto serve` takes the
// folder from its environment and not from an argument, so the working directory is where the
// folder shows). Anything else, or anything that cannot be told, is left alone. Linux children
// also die with their parent (Pdeathsig); elsewhere, and after a SIGKILL of the bench, this is
// the cleanup.
func KillStale(dir, bin string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw, err := os.ReadFile(filepath.Join(dir, PIDFile)) //nolint:gosec // a folder the bench made
	if err != nil {
		return
	}
	var rec pidRecord
	if json.Unmarshal(raw, &rec) != nil || rec.PID <= 1 || rec.Start == "" || rec.Addr == "" {
		return
	}
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return
	}
	if recDir, err := filepath.EvalSymlinks(rec.Dir); err != nil || recDir != realDir {
		return
	}
	if start, err := ps(ctx, "lstart", rec.PID); err != nil || start != rec.Start {
		return // gone, or the pid is another process's now
	}
	cmd, err := ps(ctx, "command", rec.PID)
	if err != nil {
		return
	}
	f := strings.Fields(cmd)
	if len(f) < 4 || f[0] != bin || f[1] != "serve" || f[2] != "--listen" || f[3] != rec.Addr {
		return
	}
	if procCwd(ctx, rec.PID) != realDir {
		return
	}
	_ = procgroup.Signal(rec.PID, 9)
	for range 50 {
		if exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(rec.PID)).Run() != nil { //nolint:gosec // as above
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (g *Gateway) alive() bool {
	select {
	case <-g.done:
		return false
	default:
		return true
	}
}

func (g *Gateway) waitReady(ctx context.Context, wait time.Duration) error {
	listening := "gateway is listening address=" + g.Addr
	deadline := time.Now().Add(wait)
	for !strings.Contains(g.out.String(), listening) {
		if !g.alive() {
			return errors.New("the gateway exited before it listened on " + g.Addr)
		}
		if time.Now().After(deadline) {
			return errors.New("the gateway did not log that it listens on " + g.Addr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
	for {
		if !g.alive() {
			return errors.New("the gateway exited")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.URL+"/readyz", nil)
		if err != nil {
			return err
		}
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return errors.New("the gateway's /readyz did not answer 200 on " + g.Addr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Stop kills the gateway and its process group and waits until it is gone. It may be called
// again.
func (g *Gateway) Stop() {
	g.cancel()
	<-g.done
	_ = os.Remove(g.pidFile)
}
