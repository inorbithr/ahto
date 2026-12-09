package scratchgw

import (
	"context"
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

// A child a dead bench left is killed from the pid file on the next start, and a pid that is
// another program's now is not.
func TestKillStale(t *testing.T) {
	dir := privateDir(t)
	cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", "sleep 30; sleep 1", "serve", "x") //nolint:gosec // a stand-in for a stale `ahto serve`
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	pidFile := filepath.Join(dir, PIDFile)
	write := func(pid int) {
		if err := os.WriteFile(pidFile, []byte(strconv.Itoa(pid)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(os.Getpid())
	KillStale(dir, "/bin/sh") // this test process is no `/bin/sh ... serve`: it must live
	write(cmd.Process.Pid)
	KillStale(dir, "/nonexistent") // not our binary
	select {
	case err := <-done:
		t.Fatalf("the stand-in was killed though the pid file named another binary: %v", err)
	default:
	}
	KillStale(dir, "/bin/sh")
	select {
	case err := <-done:
		t.Logf("the stale child ended: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the stale child was not killed")
	}
}
