//go:build unix

package decide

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
)

func humanRequest() Request {
	return Request{State: "x", Questions: map[string]Question{"kind": {Kind: Choice, Options: []string{"bug"}}}}
}

// The command gets a short environment: the gateway's own keys do not reach it.
func TestCommandApproverEnvironment(t *testing.T) {
	t.Setenv("AHTO_TEST_SECRET", "hunter2")
	t.Setenv("PATH", os.Getenv("PATH"))
	dir := t.TempDir()
	out := filepath.Join(dir, "env.txt")
	script := filepath.Join(dir, "ask.sh")
	body := "#!/bin/sh\nenv > " + out + "\necho '{\"answers\":{}}'\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := NewCommandApprover([]string{script}).Ask(context.Background(), humanRequest()); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(out)
	if strings.Contains(string(b), "AHTO_TEST_SECRET") || strings.Contains(string(b), "hunter2") {
		t.Errorf("the gateway's environment reached the command:\n%s", b)
	}
	if !strings.Contains(string(b), "PATH=") {
		t.Errorf("PATH was dropped:\n%s", b)
	}
}

// A timeout kills the command and what it started.
func TestCommandApproverKillsGrandchildren(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	script := filepath.Join(dir, "ask.sh")
	body := "#!/bin/sh\nsleep 300 &\necho $! > " + pidFile + "\nwait\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	go func() { // the request ends once the grandchild runs, however slowly the machine starts it
		for ctx.Err() == nil {
			if b, err := os.ReadFile(pidFile); err == nil && strings.HasSuffix(string(b), "\n") {
				cancel()
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	_, err := NewCommandApprover([]string{script}).Ask(ctx, humanRequest())
	if err == nil {
		t.Fatal("a command that hangs answered")
	}
	b, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	deadline := time.Now().Add(3 * time.Second)
	for alive(pid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if alive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("grandchild %d survived the timeout", pid)
	}
}

// alive says whether pid runs. A killed process nobody reaped (a container without an
// init) is a zombie: it is dead.
func alive(pid int) bool {
	out, err := exec.CommandContext(context.Background(), "ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	st := strings.TrimSpace(string(out))
	return err == nil && st != "" && !strings.HasPrefix(st, "Z")
}
