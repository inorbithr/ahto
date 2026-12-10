//go:build linux

package procgroup

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A child started with StartPinned and DieWithParent dies when its parent is killed with SIGKILL.
func TestPinnedChildDiesWithAKilledParent(t *testing.T) {
	if os.Getenv("AHTO_PG_HELPER") == "1" { // the parent
		cmd := exec.CommandContext(t.Context(), "sleep", "60")
		DieWithParent(cmd)
		if _, err := StartPinned(cmd); err != nil {
			t.Fatal(err)
		}
		_, _ = os.Stdout.WriteString(strconv.Itoa(cmd.Process.Pid) + "\n")
		time.Sleep(time.Minute)
		return
	}
	parent := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestPinnedChildDiesWithAKilledParent$") //nolint:gosec // this test binary
	parent.Env = append(os.Environ(), "AHTO_PG_HELPER=1")
	out, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = parent.Process.Kill(); _ = parent.Wait() }()
	buf := make([]byte, 64)
	n, err := out.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(string(buf[:n]), "\n", 2)[0]))
	if err != nil {
		t.Fatalf("no pid in %q", buf[:n])
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the child is not running before the kill: %v", err)
	}
	_ = parent.Process.Kill()
	_, _ = parent.Process.Wait()
	for range 100 {
		if pidGone(pid) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Errorf("the child (pid %d) outlived its killed parent", pid)
}

// pidGone says the process no longer runs (a zombie nobody has reaped yet counts as gone).
func pidGone(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return true
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return err != nil || strings.Contains(string(b), ") Z ")
}
