//go:build linux

package agent

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const dieHelperEnv = "AHTO_AGENT_DIE_HELPER"

// A CLI child dies with the host that started it, also after a SIGKILL (Pdeathsig, from a
// thread the run holds): a bench that is killed leaves no claude behind. The test runs this
// test binary again as the "host", which starts a fake CLI that records its pid and sleeps.
func TestCLIChildDiesWithAKilledHost(t *testing.T) {
	if dir := os.Getenv(dieHelperEnv); dir != "" { // the host
		cli := filepath.Join(dir, "cli")
		a := newClaude(Config{Auth: AuthSubscription, Sandbox: SandboxReadOnly, Model: ClaudeSonnet, Binary: cli, Timeout: time.Minute}, nil, true)
		if _, err := a.Run(context.Background(), Task{Prompt: "x"}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		return
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	body := "#!/bin/sh\necho $$ > " + pidFile + ".tmp && mv " + pidFile + ".tmp " + pidFile + "\nexec sleep 60\n"
	if err := os.WriteFile(filepath.Join(dir, "cli"), []byte(body), 0o755); err != nil { //nolint:gosec // a test script
		t.Fatal(err)
	}
	host := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestCLIChildDiesWithAKilledHost$") //nolint:gosec // this test binary
	host.Env = append(os.Environ(), dieHelperEnv+"="+dir)
	if err := host.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = host.Process.Kill(); _ = host.Wait() }()
	var pid int
	for range 100 {
		if b, err := os.ReadFile(pidFile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the host never started its CLI")
	}
	if err := syscall.Kill(pid, 0); err != nil {
		t.Fatalf("the CLI is not running before the kill: %v", err)
	}
	_ = host.Process.Kill() // SIGKILL: no deferred cleanup runs in the host
	_, _ = host.Process.Wait()
	for range 100 {
		if pidGone(pid) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Errorf("the CLI (pid %d) outlived its killed host", pid)
}

// pidGone says the process no longer runs (a zombie nobody has reaped yet counts as gone).
func pidGone(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return true
	}
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	return err != nil || strings.Contains(string(b), ") Z ")
}
