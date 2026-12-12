package safego

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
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

// A panic is logged with its goroutine name, value (withheld here: safego alone links no
// redactor, restartlog installs one) and stack, and goes on (not swallowed).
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

func TestBoundedAnswersAtContextAndReleasesLate(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	proceed := make(chan struct{})
	released := make(chan int, 1)
	cancel()
	_, err := Bounded(ctx, "test", func() (int, error) { <-proceed; return 7, nil }, func(v int) { released <- v })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	close(proceed)
	if v := <-released; v != 7 {
		t.Errorf("released %d, want 7", v)
	}
	v, err := Bounded(context.Background(), "test", func() (int, error) { return 3, nil }, nil)
	if v != 3 || err != nil {
		t.Errorf("got %d, %v", v, err)
	}
}

// safego is for light packages (src/protocol is in the light build): it must not import
// restartlog, which pulls the secret scanner, the git package and its settings (issue 1339,
// measured on #1497: the race test binary grew from 41 MB to 53 MB).
func TestDepsStayLight(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Skipf("go list unavailable: %v", err)
	}
	deps := strings.Fields(string(out))
	for _, bad := range []string{"restartlog", "internal/redact", "src/secscan", "src/git", "duckdb"} {
		if i := slices.IndexFunc(deps, func(d string) bool { return strings.Contains(d, bad) }); i >= 0 {
			t.Errorf("safego imports %s; keep it light", deps[i])
		}
	}
	if len(deps) > 150 {
		t.Errorf("safego has %d dependencies (about 100 expected); a heavy import came back", len(deps))
	}
}

func TestTextWithholdsValueWithoutRedactor(t *testing.T) {
	if got := Text("hunter2secret"); strings.Contains(got, "hunter2secret") {
		t.Errorf("Text leaked the value: %q", got)
	}
}
