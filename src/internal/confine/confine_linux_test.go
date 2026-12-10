//go:build linux

package confine

import (
	"context"
	"github.com/inorbithr/ahto/src/internal/confine/confinetest"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// serve accepts and closes connections on l until it is closed.
func serve(l net.Listener) {
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
}

// A pathname unix socket outside the view (a file in a temp folder standing for docker.sock
// or the ssh agent's) cannot be reached from the view: its folder is not there. The same
// probe outside the view reaches it (the control), and so does one inside the view.
func TestViewCannotReachAUnixSocketOutside(t *testing.T) {
	w := newWorld(t)
	out := filepath.Join(filepath.Dir(w.fakeHome), "run", "docker.sock")
	in := filepath.Join(w.clone, "in.sock")
	for _, p := range []string{out, in} {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		l, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", p)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		serve(l)
	}
	exe, _ := os.Executable()
	plain := exec.CommandContext(context.Background(), exe, "connect", out) //nolint:gosec // the test's own binary
	plain.Env = []string{"AHTO_TEST_PROBE=1"}
	if err := plain.Run(); err != nil {
		t.Fatalf("control: the probe cannot reach the socket outside the view: %v", err)
	}
	for _, open := range []bool{false, true} { // the network namespace does not matter to a pathname socket
		if got := w.run(t, open, "connect", out); got != 1 {
			t.Errorf("open=%v: the socket outside the view was reached (exit %d)", open, got)
		}
	}
	if got := w.run(t, false, "connect", in); got != 0 {
		t.Errorf("control: the socket inside the view was not reached (exit %d)", got)
	}
}

// An abstract socket belongs to the network namespace: with the network closed the view has
// its own and cannot reach the host's; with it open (-grader-network-open) it shares the
// host's and can. That is why the open mode is stated loudly.
func TestViewAbstractSocketFollowsTheNetwork(t *testing.T) {
	w := newWorld(t)
	name := "ahto-confine-test-" + strconv.Itoa(os.Getpid())
	l, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", "@"+name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	serve(l)
	if got := w.run(t, false, "abstract", name); got != 1 {
		t.Errorf("closed network: the host's abstract socket was reached (exit %d)", got)
	}
	if got := w.run(t, true, "abstract", name); got != 0 {
		t.Errorf("open network: expected to share the host's abstract sockets (exit %d)", got)
	}
}

// In the view the command runs as the caller's own uid with no capability and no way to
// gain one, sees only its own processes in /proc, and has no /run, /root or /var, and a /tmp it can write.
func TestViewCommandHasNoPrivilegesAndNoHostProcesses(t *testing.T) {
	w := newWorld(t)
	script := `grep -q '^CapEff:\s0*$' /proc/self/status && grep -q '^CapBnd:\s0*$' /proc/self/status && grep -q '^NoNewPrivs:\s1' /proc/self/status || exit 11
test "$(id -u)" = "$WANT_UID" || exit 12
n=$(ls /proc | grep -c '^[0-9]'); test "$n" -le 10 && test "$$" -lt 50 || exit 13
test ! -e /run && test ! -e /root && test ! -e /var && test ! -e /mnt || exit 14
touch /tmp/probe-file || exit 15
exit 0`
	cmd := exec.CommandContext(context.Background(), "/bin/bash", "-c", script)
	cmd.Dir, cmd.Env = w.clone, []string{"PATH=" + SystemPath, "WANT_UID=" + strconv.Itoa(os.Getuid())}
	if err := Cmd(cmd, w.v, false); err != nil {
		confinetest.SkipOrFail(t, err)
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, strings.TrimSpace(string(out)))
	}
}
