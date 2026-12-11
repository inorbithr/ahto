//go:build linux

package firecracker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/firecracker/fctest"
)

// liveGatewaySocket names, for the child test, the host socket the gateway uses.
const liveGatewaySocket = "AHTO_SANDBOX_HOST_GATEWAY_SOCKET"

// liveHostOptions skips unless the test runs under sudo as an ordinary user, then returns
// the options of a host for that user (the gateway's uid and gid) in img's folder, with
// its parent cgroup named parent.
func liveHostOptions(t *testing.T, img fctest.Image, parent string) (o HostOptions, uid, gid int) {
	t.Helper()
	uid, uerr := strconv.Atoi(os.Getenv("SUDO_UID"))
	gid, gerr := strconv.Atoi(os.Getenv("SUDO_GID"))
	if uerr != nil || gerr != nil || uid == 0 {
		t.Skip("run it with sudo as an ordinary user: the gateway runs as SUDO_UID")
	}
	// The user reaches the socket and the gateway binary through img.Dir; the host's
	// own folder in it stays root's and 0700.
	if err := os.Chmod(img.Dir, 0o755); err != nil { //nolint:gosec // the test's own folder
		t.Fatal(err)
	}
	sum := func(p string) string {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		s := sha256.Sum256(b)
		return hex.EncodeToString(s[:])
	}
	return HostOptions{
		Socket: filepath.Join(img.Dir, "s", "h.sock"), Dir: filepath.Join(img.Dir, "h"), UID: uid, GID: gid,
		Jailer:      Binary{Path: img.Jailer, SHA256: sum(img.Jailer)},
		Firecracker: Binary{Path: img.Firecracker, SHA256: sum(img.Firecracker)},
		Kernel:      Binary{Path: img.Kernel}, Rootfs: Binary{Path: img.Rootfs},
		Provider: Config{ParentCgroup: parent},
	}, uid, gid
}

// TestLiveHost runs the sandbox host as root (mise run sandbox:live builds the test
// binary as you and runs it under sudo) and a gateway as the user who ran sudo: a copy of this test binary, started with that user's uid,
// runs TestLiveHostGateway, which boots a sandbox through the host, uses it and asks the
// host to stop. The test then checks the host refused root's own connection, and that no
// process, cgroup or folder of the host is left.
func TestLiveHost(t *testing.T) {
	img := fctest.Stage(t)
	const parent = "ahto-sandbox-host-live"
	o, uid, gid := liveHostOptions(t, img, parent)
	h, err := StartHost(o)
	if err != nil {
		t.Fatal(err)
	}
	// The host runs its own checked copies of what it was given a sha256 for, never the
	// paths it was given (the kernel and rootfs here have none: root owns them, so they
	// are used in place).
	bin, err := filepath.EvalSymlinks(filepath.Join(o.Dir, "bin"))
	if err != nil {
		t.Fatal(err)
	}
	ph := h.be.(providerBackend).p.h
	for _, p := range []string{ph.jailer, ph.firecracker} {
		if filepath.Dir(p) != bin {
			t.Errorf("the host runs %s, not its copy in %s", p, bin)
		}
	}
	log := &syncBuf{}
	// A failed create names only an error id; the cause is in the host's log (#1310).
	// Registered first, so it runs after the host has stopped and shows all of it.
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("sandbox host log:\n%s", log.String())
		}
	})
	done := make(chan error, 1)
	go func() { done <- h.Serve(zerolog.New(log).WithContext(context.Background())) }()
	served := false
	t.Cleanup(func() {
		if !served {
			h.requestStop()
			if err := <-done; err != nil {
				t.Errorf("the host stopped with: %v", err)
			}
		}
	})

	// Root is not the host's user: its connection is refused, unanswered.
	var d net.Dialer
	c, err := d.DialContext(t.Context(), "unix", o.Socket)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, `{"op":"info"}`+"\n")
	if b, err := io.ReadAll(c); len(b) != 0 || (err != nil && !unanswered(err)) {
		t.Fatalf("root's connection was answered: %q, %v", b, err)
	}
	_ = c.Close()

	// The gateway, as the user.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gw := filepath.Join(img.Dir, "gateway.test")
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gw, b, 0o755); err != nil { //nolint:gosec // the test binary, run by the user
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, gw, "-test.run=^TestLiveHostGateway$", "-test.v", "-test.count=1")
	cmd.Dir = img.Dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + img.Dir, liveGatewaySocket + "=" + o.Socket}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: []uint32{}}}
	out, err := cmd.CombinedOutput()
	t.Logf("gateway as uid %d:\n%s", uid, out)
	if err != nil || !bytes.Contains(out, []byte("--- PASS: TestLiveHostGateway")) {
		t.Fatalf("the gateway failed: %v", err)
	}

	// The gateway asked the host to stop: Serve returns, having removed everything.
	select {
	case err := <-done:
		served = true
		if err != nil {
			t.Fatalf("the host stopped with: %v", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("the host did not stop on the user's request")
	}
	if !strings.Contains(log.String(), "refused a connection from another user") || !strings.Contains(log.String(), `"reason":"request"`) {
		t.Errorf("host log: %s", log.String())
	}
	for _, p := range []string{filepath.Dir(o.Socket), o.Dir, filepath.Join(cgroupRoot, parent)} {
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

// TestLiveHostGateway is the gateway half of TestLiveHost, run as an ordinary user. It
// runs only when TestLiveHost starts it.
func TestLiveHostGateway(t *testing.T) {
	socket := os.Getenv(liveGatewaySocket)
	if socket == "" {
		t.Skip("TestLiveHost runs it")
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
	sb, err := r.Create(ctx, sandbox.Spec{ID: "host-live-1", Egress: &sandbox.Egress{Hosts: []string{"github.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	env := sandbox.Env(nil, nil, "PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/ahto", "LANG=C.UTF-8")
	run := func(argv ...string) (int, string) {
		t.Helper()
		var out bytes.Buffer
		code, err := sb.Exec(ctx, sandbox.ExecRequest{Argv: argv, Env: env, Dir: "/work", UID: sandbox.GuestUser, GID: sandbox.GuestUser,
			Timeout: time.Minute}, func(e sandbox.Event) {
			if e.Type == sandbox.EventStdout || e.Type == sandbox.EventStderr {
				out.Write(e.Data)
			}
		})
		if err != nil {
			t.Fatalf("%v: %v", argv, err)
		}
		return code, strings.TrimSpace(out.String())
	}
	if err := sb.CopyIn(ctx, "/work/in.txt", []byte("hello host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := run("sh", "-c", "tr a-z A-Z < in.txt > out.txt && id -u"); code != 0 || out != strconv.Itoa(sandbox.GuestUser) {
		t.Fatalf("exec: %d %q", code, out)
	}
	if got, err := sb.CopyOut(ctx, "/work/out.txt"); err != nil || string(got) != "HELLO HOST\n" {
		t.Fatalf("copy out: %q, %v", got, err)
	}
	// Egress goes through the host's relay to the gate here: allowed, and refused.
	if code, out := run("git", "ls-remote", "https://github.com/git/git.git", "HEAD"); code != 0 || !strings.HasSuffix(out, "HEAD") {
		t.Fatalf("egress to an allowed host: %d %q", code, out)
	}
	if code, _ := run("git", "ls-remote", "https://gitlab.com/gitlab-org/gitlab.git", "HEAD"); code == 0 {
		t.Fatal("egress to a host not allowed went through")
	}
	if err := sb.Destroy(ctx); err != nil {
		t.Fatal(err)
	}
	// A second sandbox stays alive for the stop to destroy.
	if _, err := r.Create(ctx, sandbox.Spec{ID: "host-live-2"}); err != nil {
		t.Fatal(err)
	}
	if err := StopHost(ctx, socket); err != nil {
		t.Fatal(err)
	}
	if _, err := NewRemote(ctx, socket); err == nil {
		t.Fatal("the host still answers after it stopped")
	}
}
