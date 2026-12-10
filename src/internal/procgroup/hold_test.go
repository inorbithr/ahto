//go:build unix

package procgroup

import (
	"os/exec"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// A child started with StartHeld and DieWithParent outlives the churn of the runtime's
// threads (goroutines that lock a thread and end take it with them), and the channel gives
// Wait's result when the child is killed. On Linux the child's Pdeathsig is tied to the
// thread that started it, which the holding goroutine keeps for as long as the child runs.
func TestStartHeldOutlivesThreadChurn(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "sleep", "60")
	DieWithParent(cmd)
	waited, err := StartHeld(cmd)
	if err != nil {
		t.Fatal(err)
	}
	for range 200 {
		done := make(chan struct{})
		go func() { runtime.LockOSThread(); close(done) }() // the thread ends with the goroutine
		<-done
	}
	runtime.GC()
	time.Sleep(200 * time.Millisecond)
	select {
	case err := <-waited:
		t.Fatalf("the child ended early: %v", err)
	default:
	}
	if err := cmd.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-waited:
		if err == nil {
			t.Error("a killed child reported success")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("no result after the kill")
	}
}

func TestStartHeldReportsAStartError(t *testing.T) {
	if _, err := StartHeld(exec.CommandContext(t.Context(), "/nonexistent/cmd")); err == nil {
		t.Error("a command that cannot start gave no error")
	}
}
