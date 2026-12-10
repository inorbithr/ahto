//go:build linux

package firecracker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/firecracker/fctest"
)

const (
	// liveCapParent is the parent cgroup of the host TestLiveHostParentCap starts.
	liveCapParent = "ahto-sandbox-cap-live"
	// liveCapGroup names, for the gateway child, that parent group's directory.
	liveCapGroup = "AHTO_LIVE_CAP_PARENT"
	// liveCapReady is the line the gateway prints once its guest runs and every check it
	// makes has passed; it then holds the guest until its stdin closes.
	liveCapReady = "PARENT-CAP-READY"
)

// readCgroupInt reads the number in a cgroup control file.
func readCgroupInt(t *testing.T, path string) int64 {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		t.Fatalf("%s holds %q", path, b)
	}
	return n
}

// TestLiveHostParentCap proves the parent cgroup's cap with real guests: the root host
// started with a parent memory of 1024 MiB (and the default parent pids) sets memory.max
// and pids.max of the parent group to them; one guest of 512 MiB runs under it
// (memory.current above 0 and within memory.max) and a second that would not fit is
// refused with sandbox_host_full, both through Remote, the client `ahto sandbox exec`
// uses; a command runs in the first guest; and SIGTERM, with that guest alive, stops the
// host within HostStopTimeout and leaves no guest group, parent group, folder or process.
// The gateway half runs as the user (TestLiveHostCapGateway), as in TestLiveHost.
func TestLiveHostParentCap(t *testing.T) {
	img := fctest.Stage(t)
	o, uid, gid := liveHostOptions(t, img, liveCapParent)
	const capMiB = 1024
	o.Provider.ParentMemoryMiB = capMiB // ParentPIDs stays at its default
	h, err := StartHost(o)
	if err != nil {
		t.Fatal(err)
	}
	log := &syncBuf{}
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("sandbox host log:\n%s", log.String())
		}
	})
	// The host stops on SIGTERM as `ahto sandbox host` does: Serve's context ends on it.
	sctx, stopSig := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stopSig()
	done := make(chan error, 1)
	go func() { done <- h.Serve(zerolog.New(log).WithContext(sctx)) }()
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			h.requestStop()
			if err := <-done; err != nil {
				t.Errorf("host stop in cleanup: %v", err)
			}
		}
	})

	pdir := filepath.Join(cgroupRoot, liveCapParent)
	if got, want := readCgroupInt(t, filepath.Join(pdir, "memory.max")), int64(capMiB)<<20; got != want {
		t.Fatalf("memory.max of the parent group is %d, the flag says %d", got, want)
	}
	if got, want := readCgroupInt(t, filepath.Join(pdir, "pids.max")), int64(DefaultParentPIDs); got != want {
		t.Fatalf("pids.max of the parent group is %d, the default says %d", got, want)
	}

	gw := startLiveCapGateway(t, img, o.Socket, pdir, uid, gid)
	cmd, in, out, scanned := gw.cmd, gw.in, gw.out, gw.scanned

	// One guest group under the parent while the guest runs.
	es, err := os.ReadDir(pdir)
	if err != nil {
		t.Fatal(err)
	}
	var groups []string
	for _, e := range es {
		if e.IsDir() {
			groups = append(groups, e.Name())
		}
	}
	if len(groups) != 1 {
		t.Fatalf("guest groups under the parent while one guest runs: %v", groups)
	}

	// SIGTERM to this process, as kill does to the host: the host destroys the guest and
	// stops within the bound.
	start := time.Now()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		stopped = true
		took := time.Since(start)
		t.Logf("the host stopped %v after SIGTERM (bound %v)", took, HostStopTimeout)
		if err != nil {
			t.Fatalf("the host stopped with: %v", err)
		}
		if took > HostStopTimeout {
			t.Errorf("the host took %v to stop, over %v", took, HostStopTimeout)
		}
	case <-time.After(HostStopTimeout + 15*time.Second):
		t.Fatalf("the host did not stop within %v of SIGTERM", HostStopTimeout)
	}
	_ = in.Close()
	scanned.Wait()
	if err := cmd.Wait(); err != nil || !strings.Contains(out.String(), "--- PASS: TestLiveHostCapGateway") {
		t.Fatalf("the gateway failed: %v\n%s", err, out.String())
	}
	t.Logf("gateway as uid %d:\n%s", uid, out.String())
	if !strings.Contains(log.String(), `"reason":"signal"`) {
		t.Errorf("the host did not stop on the signal; its log: %s", log.String())
	}

	// Nothing is left: no guest group (the parent group goes with them), no folder, no
	// socket folder, no VMM process.
	for _, p := range []string{pdir, filepath.Dir(o.Socket), o.Dir} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is left: %v", p, err)
		}
	}
	procs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, p := range procs {
		if b, err := os.ReadFile(p); err == nil && bytes.Contains(b, []byte(o.Dir)) {
			t.Errorf("a process of the host is left: %s: %q", p, bytes.ReplaceAll(b, []byte{0}, []byte(" ")))
		}
	}
}

// liveCapGateway is a running TestLiveHostCapGateway child: its guest is up and it holds
// it until in closes.
type liveCapGateway struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     *syncBuf
	scanned *sync.WaitGroup
}

// startLiveCapGateway copies the test binary into img.Dir, runs TestLiveHostCapGateway
// from it as uid, and returns once it printed liveCapReady. It fails t if it did not.
func startLiveCapGateway(t *testing.T, img fctest.Image, socket, pdir string, uid, gid int) liveCapGateway {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gw := filepath.Join(img.Dir, "gateway-cap.test")
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gw, b, 0o755); err != nil { //nolint:gosec // the test binary, run by the user
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, gw, "-test.run=^TestLiveHostCapGateway$", "-test.v", "-test.count=1")
	cmd.Dir = img.Dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + img.Dir, liveGatewaySocket + "=" + socket, liveCapGroup + "=" + pdir}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: []uint32{}}}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out := &syncBuf{}
	ready := make(chan bool, 1)
	scanned := &sync.WaitGroup{}
	scanned.Add(1)
	go func() {
		defer scanned.Done()
		sc := bufio.NewScanner(pipe)
		ok := false
		for sc.Scan() {
			_, _ = out.Write([]byte(sc.Text() + "\n"))
			if !ok && strings.Contains(sc.Text(), liveCapReady) {
				ok = true
				ready <- true
			}
		}
		if !ok {
			ready <- false
		}
	}()
	if !<-ready {
		scanned.Wait()
		_ = cmd.Wait()
		t.Fatalf("the gateway failed before its guest was ready:\n%s", out.String())
	}

	return liveCapGateway{cmd: cmd, in: in, out: out, scanned: scanned}
}

// TestLiveHostCapGateway is the gateway half of TestLiveHostParentCap, run as an ordinary
// user. It makes the guests through Remote, as `ahto sandbox exec` does, and holds the
// first one until its stdin closes.
func TestLiveHostCapGateway(t *testing.T) {
	socket, pdir := os.Getenv(liveGatewaySocket), os.Getenv(liveCapGroup)
	if socket == "" || pdir == "" {
		t.Skip("TestLiveHostParentCap runs it")
	}
	if os.Geteuid() == 0 {
		t.Fatal("the gateway runs as root")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	r, err := NewRemote(ctx, socket)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := r.Create(ctx, sandbox.Spec{ID: "cap-live-1", MemMiB: 512})
	if err != nil {
		t.Fatal(err)
	}
	var outb bytes.Buffer
	code, err := sb.Exec(ctx, sandbox.ExecRequest{
		Argv: []string{"sh", "-c", "echo cap-live-$((6*7))"},
		Env:  sandbox.Env(nil, nil, "PATH=/usr/local/bin:/usr/bin:/bin", "HOME="+sandbox.GuestHome),
		Dir:  "/work", UID: sandbox.GuestUser, GID: sandbox.GuestUser, Timeout: time.Minute,
	}, func(e sandbox.Event) {
		if e.Type == sandbox.EventStdout {
			outb.Write(e.Data)
		}
	})
	if got := strings.TrimSpace(outb.String()); err != nil || code != 0 || got != "cap-live-42" {
		t.Fatalf("exec in the first guest: code %d, %q, %v", code, got, err)
	}
	mem := readCgroupInt(t, filepath.Join(pdir, "memory.current"))
	limit := readCgroupInt(t, filepath.Join(pdir, "memory.max"))
	t.Logf("parent memory.current %d of memory.max %d", mem, limit)
	if mem <= 0 || mem > limit {
		t.Fatalf("memory.current of the parent is %d with one guest running; memory.max is %d", mem, limit)
	}
	// Two guests of 512 MiB need 2 x (512 + 128) MiB of memory.max, over 1024.
	_, err = r.Create(ctx, sandbox.Spec{ID: "cap-live-2", MemMiB: 512})
	if err == nil {
		t.Fatal("a second guest that does not fit under the parent cap was made")
	}
	if reason := sandbox.RefusalReason(err); reason != sandbox.ReasonHostFull {
		t.Fatalf("the second guest was refused with reason %q (%v), want %q", reason, err, sandbox.ReasonHostFull)
	}
	t.Logf("second guest refused: %v", err)
	// Ready: the root test checks the group, signals the host, and closes stdin after.
	_, _ = os.Stdout.WriteString(liveCapReady + "\n")
	_, _ = os.Stdin.Read(make([]byte, 1))
}
