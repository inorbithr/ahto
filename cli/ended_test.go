//go:build unix

package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/restartlog"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// A SIGTERM ends the context with the signal as its cause, and Ended says so with exit 0.
func TestSignalEndsWithCause(t *testing.T) {
	var logged bytes.Buffer
	old := log.Logger
	log.Logger = zerolog.New(&logged)
	defer func() { log.Logger = old }()
	ctx, stop := SignalContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the signal did not end the context")
	}
	if out := logged.String(); !strings.Contains(out, "ahto: stopping on a signal") || !strings.Contains(out, `"signal":"terminated"`) {
		t.Errorf("signal line = %q", out)
	}
	if got := Signal(ctx); got != "terminated" {
		t.Fatalf("signal = %q", got)
	}
	var buf bytes.Buffer
	if code := Ended(ctx, zerolog.New(&buf), nil, false); code != 0 {
		t.Errorf("code = %d", code)
	}
	if out := buf.String(); !strings.Contains(out, `"signal":"terminated"`) || !strings.Contains(out, `"exit_code":0`) {
		t.Errorf("line = %s", out)
	}
}

// Every other way out leaves one line with its code: an error, a locked lake, a panic, and
// a return with no signal.
func TestEndedLines(t *testing.T) {
	cases := []struct {
		name string
		run  func(l zerolog.Logger) int
		code int
		want string
	}{
		{"error", func(l zerolog.Logger) int { return Ended(context.Background(), l, errors.New("boom"), false) }, 1, "boom"},
		{"locked", func(l zerolog.Logger) int { return Ended(context.Background(), l, errors.New("held"), true) }, 75, "locked"},
		{"no signal", func(l zerolog.Logger) int { return Ended(context.Background(), l, nil, false) }, 0, "the command returned"},
		{"panic", func(l zerolog.Logger) int { return LogPanic(l, "kaput") }, 2, "kaput"},
	}
	for _, c := range cases {
		var buf bytes.Buffer
		if got := c.run(zerolog.New(&buf)); got != c.code {
			t.Errorf("%s: code = %d", c.name, got)
		}
		out := buf.String()
		if strings.Count(out, "\n") != 1 || !strings.Contains(out, c.want) {
			t.Errorf("%s: line = %q", c.name, out)
		}
	}
}

func TestIsServe(t *testing.T) {
	for args, want := range map[string]bool{
		"serve --listen 127.0.0.1:8088": true, "serve --stop": false, "serve --status": false,
		"serve -b": false, "serve --stdio": false, "query": false,
	} {
		if got := IsServe(strings.Fields(args)); got != want {
			t.Errorf("%q = %v", args, got)
		}
	}
}

// A panic that unwinds through serve after a signal leaves the record unclean; a return after
// a signal is the only clean stop.
func TestFinishRunPanicIsUnclean(t *testing.T) {
	sigCtx, cancel := context.WithCancelCause(context.Background())
	cancel(signalCause{syscall.SIGTERM})
	path := filepath.Join(t.TempDir(), restartlog.File)
	begin := func() *restartlog.Run {
		r, _, err := restartlog.Begin(path, restartlog.Options{})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	run := begin()
	func() {
		defer func() {
			if recover() != "kaput" {
				t.Error("the panic did not go on")
			}
		}()
		defer func() { finishRun(sigCtx, run, nil, recover()) }()
		panic("kaput")
	}()
	if _, rep, _ := restartlog.Begin(path, restartlog.Options{}); !rep.Unclean() {
		t.Error("a panic after a signal was recorded as a clean stop")
	}
	run = begin()
	finishRun(sigCtx, run, nil, nil)
	if _, rep, _ := restartlog.Begin(path, restartlog.Options{}); rep.Unclean() {
		t.Error("a return after a signal was not a clean stop")
	}
}

// A panic value is cut and its secrets masked before it is logged.
func TestLogPanicRedacts(t *testing.T) {
	var buf bytes.Buffer
	LogPanic(zerolog.New(&buf), "dial https://user:hunter2secret@example.com/x?token=abc "+strings.Repeat("z", 2000))
	out := buf.String()
	if strings.Contains(out, "hunter2secret") || strings.Contains(out, "token=abc") || strings.Contains(out, strings.Repeat("z", 600)) {
		t.Errorf("line = %.300s", out)
	}
}

// A RestartGateway stop is an asked-for stop: the gateway's context ends by cancel with no
// signal, and serve returning after it records a clean stop (ADR 0069), never an unclean end.
func TestFinishRunRestartIsCleanStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	rs := newRestarter(cancel)
	rs.started = time.Now().Add(-time.Minute)
	oldDelay := restartDelay
	restartDelay = time.Millisecond
	defer func() { restartDelay = oldDelay }()
	path := filepath.Join(t.TempDir(), restartlog.File)
	run, _, err := restartlog.Begin(path, restartlog.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rs.Request("p1", "rest"); err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
	if Signal(ctx) != "" {
		t.Fatal("a restart is not a signal")
	}
	finishRun(ctx, run, nil, nil)
	if _, rep, _ := restartlog.Begin(path, restartlog.Options{}); rep.Unclean() {
		t.Error("a restart was recorded as an unclean end")
	}
}
