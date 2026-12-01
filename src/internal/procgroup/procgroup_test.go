//go:build unix

package procgroup

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

// TestOwnKeepsAttributes proves Own adds the group and keeps what was set.
func TestOwnKeepsAttributes(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Noctty: true}
	Own(cmd)
	if !cmd.SysProcAttr.Setpgid || !cmd.SysProcAttr.Noctty {
		t.Fatalf("attributes = %+v", cmd.SysProcAttr)
	}
}

// TestCancelWithKillsTheGroup proves cancelling reaches a child the command started. The
// shell and its child share the write end of a pipe; the read end sees EOF only when both
// are dead. A dead process closes its files even while nothing reaps it, so a zombie in a
// container without an init does not count as alive.
func TestCancelWithKillsTheGroup(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 30 & echo ready; wait")
	cmd.Stdout = w
	CancelWith(cmd, syscall.SIGKILL)
	err = cmd.Start()
	_ = w.Close()
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(r).ReadString('\n')
	if line != "ready\n" {
		t.Fatalf("first line %q: %v", line, err)
	}
	cancel()
	_ = cmd.Wait()
	if err := r.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(io.Discard, r); err != nil {
		t.Fatalf("the child outlived the group: %v", err)
	}
}
