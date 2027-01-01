package cli

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"syscall"
	"testing"
	"time"
)

// With p2p off, SIGHUP ends a gateway that has a terminal and does not end one without.
// The child is this test binary, sending itself the signal.
func TestHangupWithP2POff(t *testing.T) {
	if mode := os.Getenv("AHTO_TEST_HANGUP"); mode != "" {
		hasTerminal = func() bool { return mode == "terminal" }
		_, svc, stop, err := serveP2P(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		if svc.On() || len(svc.Nodes()) != 0 {
			t.Fatal("networking is on")
		}
		if err := sendReload(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		return
	}
	if runtime.GOOS == "windows" {
		t.Skip("no SIGHUP")
	}
	if signal.Ignored(syscall.SIGHUP) {
		t.Skip("SIGHUP is ignored here, and the child would inherit that")
	}
	for _, mode := range []string{"terminal", "none"} {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestHangupWithP2POff$") //nolint:gosec // this test binary
		cmd.Env = append(os.Environ(), "AHTO_TEST_HANGUP="+mode)
		out, err := cmd.CombinedOutput()
		if mode == "none" {
			if err != nil {
				t.Errorf("without a terminal: %v\n%s", err, out)
			}
			continue
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Errorf("with a terminal SIGHUP did not end the process: %v\n%s", err, out)
		} else if ws, ok := exit.Sys().(syscall.WaitStatus); !ok || ws.Signal() != syscall.SIGHUP {
			t.Errorf("with a terminal: %v, want the end by SIGHUP\n%s", err, out)
		}
	}
}
