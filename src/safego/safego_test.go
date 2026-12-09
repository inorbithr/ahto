package safego

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestRecoverNoPanic(t *testing.T) {
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = old }()
	func() { defer Recover("quiet") }()
	if buf.Len() != 0 {
		t.Errorf("logged without a panic: %s", buf.String())
	}
}

// A panic is logged with its goroutine name, redacted value and stack, and goes on (not swallowed).
func TestRecoverLogsAndRepanics(t *testing.T) {
	var buf bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = old }()
	var got any
	func() {
		defer func() { got = recover() }()
		func() {
			defer Recover("syncer jobs")
			panic("dial https://user:hunter2secret@example.com/x failed")
		}()
	}()
	if got == nil {
		t.Fatal("the panic was swallowed")
	}
	out := buf.String()
	for _, want := range []string{`"goroutine":"syncer jobs"`, `"exit_code":2`, `"stack"`, "TestRecoverLogsAndRepanics"} {
		if !strings.Contains(out, want) {
			t.Errorf("log lacks %s: %s", want, out)
		}
	}
	if strings.Contains(out, "hunter2secret") {
		t.Errorf("the password is in the log: %s", out)
	}
}

// A panic in a goroutine from Go ends the process with exit code 2 after the log line.
func TestGoEndsProcessWithExit2(t *testing.T) {
	if os.Getenv("SAFEGO_CHILD") == "1" {
		Go("child worker", func() { panic("kaput") })
		select {}
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestGoEndsProcessWithExit2$")
	cmd.Env = append(os.Environ(), "SAFEGO_CHILD=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 2 {
		t.Fatalf("want exit 2, got %v", err)
	}
	s := stderr.String()
	if !strings.Contains(s, `"goroutine":"child worker"`) || !strings.Contains(s, "kaput") {
		t.Errorf("no log line: %s", s)
	}
	// The exit must come from the panic going on, not from select{} deadlocking: Go prints
	// "panic: kaput" for a re-panic, and "all goroutines are asleep" for a deadlock.
	if !strings.Contains(s, "panic: kaput") || strings.Contains(s, "all goroutines are asleep") {
		t.Errorf("the process did not end through the panic: %s", s)
	}
}
