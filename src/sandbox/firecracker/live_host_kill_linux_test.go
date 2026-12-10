//go:build linux

package firecracker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/sandbox/firecracker/fctest"
)

const (
	// liveKillHost carries the staged image and the host's options to TestLiveHostKillChild.
	liveKillHost = "AHTO_LIVE_KILL_IMAGE"
	// liveKillReady is the line the host child prints once it serves.
	liveKillReady = "KILL-HOST-READY"
	liveKillGroup = "ahto-sandbox-kill-live"
)

// TestLiveHostKilledSweep proves what a SIGKILLed host leaves is removed by the next
// start. The root host runs as a child process (a copy of this test binary running
// TestLiveHostKillChild) with a live guest held by the user's gateway; the test kills the
// host with SIGKILL, sets the parent group's limits to other values, starts a new host on
// the same folder and parent group, and checks the guest group, the guest's jail folder
// and the VMM process are gone and the parent limits are written again.
func TestLiveHostKilledSweep(t *testing.T) {
	img := fctest.Stage(t)
	o, uid, gid := liveHostOptions(t, img, liveKillGroup)
	const capMiB = 1024
	o.Provider.ParentMemoryMiB = capMiB
	pdir := filepath.Join(cgroupRoot, liveKillGroup)

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	hctx, hcancel := context.WithTimeout(context.Background(), 10*time.Minute)
	t.Cleanup(hcancel)
	host := exec.CommandContext(hctx, self, "-test.run=^TestLiveHostKillChild$", "-test.v", "-test.count=1")
	host.Dir = img.Dir
	host.Env = append(os.Environ(), liveKillHost+"="+strings.Join([]string{img.Dir, img.Jailer, img.Firecracker, img.Kernel, img.Rootfs}, "\n"))
	pipe, err := host.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	hostOut := &syncBuf{}
	host.Stderr = hostOut
	if err := host.Start(); err != nil {
		t.Fatal(err)
	}
	killed := false
	t.Cleanup(func() {
		if !killed {
			_ = host.Process.Kill()
			_ = host.Wait()
		}
		if t.Failed() {
			t.Logf("host child output:\n%s", hostOut.String())
		}
	})
	ready := make(chan bool, 1)
	go func() {
		sc := bufio.NewScanner(pipe)
		ok := false
		for sc.Scan() {
			_, _ = hostOut.Write([]byte(sc.Text() + "\n"))
			if !ok && strings.Contains(sc.Text(), liveKillReady) {
				ok = true
				ready <- true
			}
		}
		if !ok {
			ready <- false
		}
	}()
	if !<-ready {
		t.Fatalf("the host child did not serve:\n%s", hostOut.String())
	}

	gw := startLiveCapGateway(t, img, o.Socket, pdir, uid, gid)
	vmm := func() (pids []string) {
		procs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
		for _, p := range procs {
			if b, err := os.ReadFile(p); err == nil && bytes.Contains(b, []byte(o.Dir)) && !bytes.Contains(b, []byte("-test.run")) {
				pids = append(pids, strings.Split(p, "/")[2])
			}
		}
		return pids
	}
	before := vmm()
	if len(before) == 0 {
		t.Fatal("no VMM process of the host while its guest runs")
	}

	if err := host.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	killed = true
	_ = host.Wait()
	_ = gw.in.Close()
	gw.scanned.Wait()
	_ = gw.cmd.Wait() // the gateway lost its host: its verdict does not matter here

	// What the dead host left: the guest group stays under the parent group.
	left, _ := os.ReadDir(pdir)
	t.Logf("after SIGKILL: %d entries under the parent group, VMM processes %v", len(left), before)
	// Different limits, to see the new host write its own.
	for _, f := range []string{"memory.max", "pids.max"} {
		if err := os.WriteFile(filepath.Join(pdir, f), []byte("max"), 0o644); err != nil { //nolint:gosec // a cgroup control file
			t.Fatal(err)
		}
	}

	h, err := StartHost(o)
	if err != nil {
		t.Fatalf("the next host did not start after a SIGKILL: %v", err)
	}
	sctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	log := &syncBuf{}
	go func() { done <- h.Serve(zerolog.New(log).WithContext(sctx)) }()
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("the second host stopped with: %v", err)
			}
		case <-time.After(HostStopTimeout + 15*time.Second):
			t.Errorf("the second host did not stop within %v", HostStopTimeout)
		}
	}
	t.Cleanup(stop)

	if got := readCgroupInt(t, filepath.Join(pdir, "memory.max")); got != int64(capMiB)<<20 {
		t.Errorf("memory.max of the parent group is %d after the sweep, want %d", got, int64(capMiB)<<20)
	}
	if got := readCgroupInt(t, filepath.Join(pdir, "pids.max")); got != int64(DefaultParentPIDs) {
		t.Errorf("pids.max of the parent group is %d after the sweep, want %d", got, DefaultParentPIDs)
	}
	es, _ := os.ReadDir(pdir)
	for _, e := range es {
		if e.IsDir() {
			t.Errorf("a guest group is left under the parent group: %s", e.Name())
		}
	}
	jails, _ := os.ReadDir(filepath.Join(o.Dir, "base", filepath.Base(img.Firecracker)))
	for _, e := range jails {
		t.Errorf("a jail folder is left: %s", e.Name())
	}
	for _, pid := range before {
		if _, err := os.Stat("/proc/" + pid); err == nil {
			if b, err := os.ReadFile("/proc/" + pid + "/cmdline"); err == nil && bytes.Contains(b, []byte(o.Dir)) {
				t.Errorf("VMM process %s is left: %q", pid, bytes.ReplaceAll(b, []byte{0}, []byte(" ")))
			}
		}
	}
	stop()
	for _, p := range []string{pdir, filepath.Dir(o.Socket), o.Dir} {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s is left after the second host stopped: %v", p, err)
		}
	}
}

// TestLiveHostKillChild is the host half of TestLiveHostKilledSweep: it runs the root host
// until it is killed.
func TestLiveHostKillChild(t *testing.T) {
	v := os.Getenv(liveKillHost)
	if v == "" {
		t.Skip("TestLiveHostKilledSweep runs it")
	}
	f := strings.Split(v, "\n")
	if len(f) != 5 {
		t.Fatalf("%s holds %d fields", liveKillHost, len(f))
	}
	img := fctest.Image{Dir: f[0], Jailer: f[1], Firecracker: f[2], Kernel: f[3], Rootfs: f[4]}
	o, _, _ := liveHostOptions(t, img, liveKillGroup)
	o.Provider.ParentMemoryMiB = 1024
	h, err := StartHost(o)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = os.Stdout.WriteString(liveKillReady + "\n") // StartHost listens already
	if err := h.Serve(zerolog.New(os.Stderr).WithContext(context.Background())); err != nil {
		t.Fatal(err)
	}
}
