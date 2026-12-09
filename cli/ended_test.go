//go:build unix

package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// A SIGTERM ends the context with the signal as its cause, and Ended says so with exit 0.
func TestSignalEndsWithCause(t *testing.T) {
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
