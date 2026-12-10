package scratchgw

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/lake"
	"github.com/inorbithr/ahto/src/p2p"
)

// privateDir is a folder of this user's alone: t.TempDir makes subfolders others can read.
func privateDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "scratchgw-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

// The limits env names are the real setting keys: read back as the gateway reads them
// (config.Env over the real settings types), they give 2GB and 512MiB, which are not defaults.
func TestResolvedLimitsAndP2POff(t *testing.T) {
	// The view's keys are the real ones: each is a setting of the real types, and the real
	// defaults are not the scratch values, so a correct read proves the env names reach them.
	var real struct {
		P2P  p2p.Settings  `yaml:"p2p"`
		Lake lake.Settings `yaml:"lake"`
	}
	real.P2P.SetDefaults()
	real.Lake.SetDefaults()
	if real.Lake.Limits.QueryMemory == QueryMemory || real.Lake.Limits.SearchMemory == SearchMemory || !real.Lake.Security.FirstSync || real.P2P.Enabled {
		t.Fatalf("real defaults %+v %+v: the test proves nothing", real.Lake.Limits, real.Lake.Security)
	}
	keys := map[string]bool{}
	for _, f := range config.Fields[struct {
		P2P  p2p.Settings  `yaml:"p2p"`
		Lake lake.Settings `yaml:"lake"`
	}]() {
		keys[f.Key()] = true
	}
	for _, k := range []string{"p2p.enabled", "lake.limits.query_memory", "lake.limits.search_memory", "lake.security.first_sync"} {
		if !keys[k] {
			t.Errorf("%s is not a real setting key", k)
		}
	}
	got, err := Resolve(childEnv(Options{Dir: privateDir(t)}))
	if err != nil {
		t.Fatal(err)
	}
	if got.QueryMemory != "2GB" || got.SearchMemory != "512MiB" || got.P2PEnabled || got.FirstSync {
		t.Errorf("resolved %+v, want 2GB, 512MiB, p2p off, no feed sync", got)
	}
}

// Start refuses a child that would reach the network, by what its settings resolve to.
func TestCheckIsolatedRefuses(t *testing.T) {
	base := childEnv(Options{Dir: privateDir(t)})
	if err := CheckIsolated("127.0.0.1:1", base); err != nil {
		t.Fatalf("the scratch child's own settings: %v", err)
	}
	for name, c := range map[string]struct {
		addr string
		env  []string
	}{
		"p2p on":        {"127.0.0.1:1", append(base, "AHTO_P2P_ENABLED=true")},
		"feed sync":     {"127.0.0.1:1", append(base, "AHTO_LAKE_SECURITY_FIRST_SYNC=true")},
		"all addresses": {"0.0.0.0:1", base},
		"empty host":    {":1", base},
		"a host name":   {"example.com:1", base},
	} {
		if err := CheckIsolated(c.addr, c.env); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// Start itself refuses before any process: a caller's env that turns p2p on, a --config, an open folder.
	ctx := context.Background()
	dir := privateDir(t)
	for name, o := range map[string]Options{
		"env":    {Bin: "/nonexistent", Dir: dir, Env: []string{"AHTO_P2P_ENABLED=true"}},
		"config": {Bin: "/nonexistent", Dir: dir, Args: []string{"--config", "x.yaml"}},
		"addr":   {Bin: "/nonexistent", Dir: dir, Addr: "0.0.0.0:9"},
	} {
		if _, err := Start(ctx, o); err == nil || strings.Contains(err.Error(), "no such file") || strings.Contains(err.Error(), "open to others") {
			t.Errorf("%s: %v, want a refusal before the binary runs", name, err)
		}
	}
	open := t.TempDir()
	if err := os.Chmod(open, 0o755); err != nil { //nolint:gosec // the test needs a folder others can read
		t.Fatal(err)
	}
	if _, err := Start(ctx, Options{Bin: "/nonexistent", Dir: open}); err == nil || !strings.Contains(err.Error(), "open to others") {
		t.Errorf("a 0755 folder: %v", err)
	}
}

func TestLogTailMasksPeerIDsAndKeepsFewLines(t *testing.T) {
	log := "one\ntwo\nnode 12D3KooWAbCdEfGhJkMnPqRsTuVwXyZ123456789ABCDEFG up\nfour\nfive\nsix\n"
	got := LogTail(log, 3)
	if strings.Contains(got, "12D3KooW") || strings.Contains(got, "one") || strings.Count(got, "\n") != 2 {
		t.Errorf("tail %q", got)
	}
	if !strings.Contains(LogTail(log, 10), "node <peer> up") {
		t.Error("peer id not masked")
	}
}

// With a real ahto binary (AHTO_SCRATCH_BIN), the child listens on its loopback address only:
// no other TCP or UDP socket is open, which p2p's default TCP and QUIC listeners would be.
func TestRealChildListensOnLoopbackOnly(t *testing.T) {
	bin := os.Getenv("AHTO_SCRATCH_BIN")
	if bin == "" {
		t.Skip("set AHTO_SCRATCH_BIN to a built ahto to run this")
	}
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("no lsof")
	}
	g, err := Start(t.Context(), Options{Bin: bin, Dir: privateDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	defer g.Stop()
	raw, err := os.ReadFile(g.pidFile)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := exec.CommandContext(t.Context(), "lsof", "-nP", "-a", "-p", strings.TrimSpace(string(raw)), "-i").CombinedOutput() //nolint:gosec // the test's own child
	var socks []string
	for _, l := range strings.Split(string(out), "\n") {
		if strings.Contains(l, "TCP") || strings.Contains(l, "UDP") {
			socks = append(socks, l)
			if !strings.Contains(l, "127.0.0.1") && !strings.Contains(l, "[::1]") {
				t.Errorf("a socket off loopback: %s", l)
			}
		}
	}
	if len(socks) == 0 {
		t.Fatalf("lsof saw no socket of the child:\n%s", out)
	}
	if strings.Contains(string(out), "4100") {
		t.Errorf("p2p's default port is open:\n%s", out)
	}
}

// TestMain lets the test binary stand in for `ahto serve`: started as `<binary> serve ...` with
// SCRATCHGW_FAKE set, it only sleeps.
func TestMain(m *testing.M) {
	if os.Getenv("SCRATCHGW_FAKE") != "" && len(os.Args) > 1 && os.Args[1] == "serve" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeServe starts the stand-in as `<this binary> serve --listen addr --otlp-listen off` in cwd.
func fakeServe(t *testing.T, cwd, addr string) (*exec.Cmd, <-chan error) {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bin, "serve", "--listen", addr, "--otlp-listen", "off") //nolint:gosec // the test binary itself
	cmd.Dir, cmd.Env = cwd, append(os.Environ(), "SCRATCHGW_FAKE=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // as Start's children: KillStale kills the group
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd, done
}

func alive(done <-chan error) bool {
	select {
	case err := <-done:
		_ = err // the child's exit error does not matter here, only that it ended
		return false
	default:
		return true
	}
}

// KillStale kills a child a dead bench left only when the pid file's identity matches in full:
// the process start time, the exact command line with the recorded address, and the scratch
// folder as its working directory. A decoy that looks like a real `ahto serve` (same binary,
// same arguments) but sits elsewhere, listens elsewhere or started at another time must live.
func TestKillStale(t *testing.T) {
	dir := privateDir(t)
	other := privateDir(t)
	const addr = "127.0.0.1:41999"
	bin, _ := os.Executable()
	ctx := t.Context()

	write := func(rec pidRecord) {
		t.Helper()
		b, _ := json.Marshal(rec)
		if err := os.WriteFile(filepath.Join(dir, PIDFile), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The decoy stands for the REAL gateway: this binary, `serve --listen`, but its own folder.
	decoy, decoyDone := fakeServe(t, other, addr)
	start, err := ps(ctx, "lstart", decoy.Process.Pid)
	if err != nil {
		t.Skipf("no ps -o lstart here: %v", err)
	}
	waitCwd := func(pid int, want string) {
		for range 100 {
			if r, _ := filepath.EvalSymlinks(want); procCwd(ctx, pid) == r {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Skipf("cannot read the working directory of %d here", pid)
	}
	waitCwd(decoy.Process.Pid, other)
	// 1. a pid file that names the decoy, with the scratch folder in it: the decoy's working
	// directory is another folder, so it is not killed.
	write(pidRecord{PID: decoy.Process.Pid, Start: start, Addr: addr, Dir: dir})
	KillStale(dir, bin)
	// 2. the old format (a bare pid) is not trusted either.
	if err := os.WriteFile(filepath.Join(dir, PIDFile), []byte(strconv.Itoa(decoy.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	KillStale(dir, bin)
	// 3. this test process is no `serve`.
	write(pidRecord{PID: os.Getpid(), Start: start, Addr: addr, Dir: dir})
	KillStale(dir, bin)
	if !alive(decoyDone) {
		t.Fatal("the decoy that looks like a real ahto serve was killed")
	}

	// The real stale child: in dir, at the recorded address.
	stale, staleDone := fakeServe(t, dir, addr)
	waitCwd(stale.Process.Pid, dir)
	st, err := ps(ctx, "lstart", stale.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	for name, rec := range map[string]pidRecord{
		"another start time": {PID: stale.Process.Pid, Start: "Mon Jan  1 00:00:00 2001", Addr: addr, Dir: dir},
		"another address":    {PID: stale.Process.Pid, Start: st, Addr: "127.0.0.1:1", Dir: dir},
		"another folder":     {PID: stale.Process.Pid, Start: st, Addr: addr, Dir: other},
	} {
		write(rec)
		KillStale(dir, bin)
		if !alive(staleDone) {
			t.Fatalf("killed on a pid file with %s", name)
		}
	}
	KillStale(dir, "/nonexistent") // not our binary
	write(pidRecord{PID: stale.Process.Pid, Start: st, Addr: addr, Dir: dir})
	if !alive(staleDone) {
		t.Fatal("killed by another binary's name")
	}
	KillStale(dir, bin)
	select {
	case err := <-staleDone:
		t.Logf("the stale child ended: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the stale child was not killed")
	}
	if !alive(decoyDone) {
		t.Fatal("the decoy died with it")
	}
}
