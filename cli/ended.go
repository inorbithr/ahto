package cli

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"runtime/debug"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// signalCause is the cause of a context that a signal cancelled.
type signalCause struct{ sig os.Signal }

func (c signalCause) Error() string { return "signal: " + c.sig.String() }

// SignalContext is a context that ends when one of sigs arrives. It logs one line naming the
// signal (a container's stop is then explained in its own log) and keeps it as the cause,
// which Ended reads. The CancelFunc stops the watch.
func SignalContext(parent context.Context, sigs ...os.Signal) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, sigs...)
	done := make(chan struct{})
	go func() {
		select {
		case s := <-ch:
			log.Warn().Str("signal", s.String()).Msg("ahto: stopping on a signal")
			cancel(signalCause{s})
		case <-done:
		}
	}()
	return ctx, func() {
		signal.Stop(ch)
		close(done)
		cancel(context.Canceled)
	}
}

// Signal is the signal that ended ctx, "" when none did.
func Signal(ctx context.Context) string {
	var c signalCause
	if errors.As(context.Cause(ctx), &c) {
		return c.sig.String()
	}
	return ""
}

// Ended logs the one line that says why the process ends, and returns the exit code: 0 for a
// clean return (after a signal, or with none), 75 for a lake another crawl holds, 1 for any
// other error. A return with no error and no signal is logged at WRN: for `serve` it is
// not a stop anyone asked for.
func Ended(ctx context.Context, l zerolog.Logger, err error, locked bool) int {
	sig := Signal(ctx)
	switch {
	case err != nil && locked:
		l.Error().Err(err).Int("exit_code", 75).Str("signal", sig).Msg("ahto: ended: the lake is locked")
		return 75
	case err != nil:
		l.Error().Err(err).Int("exit_code", 1).Str("signal", sig).Msg("ahto: ended with an error")
		return 1
	case sig != "":
		l.Info().Int("exit_code", 0).Str("signal", sig).Msg("ahto: ended after a signal")
	default:
		l.Info().Int("exit_code", 0).Msg("ahto: ended: the command returned")
	}
	return 0
}

// LogPanic logs a panic of the main goroutine with its stack, as one line, and returns the
// exit code 2 a Go panic has. Call it from a deferred function with recover's value.
func LogPanic(l zerolog.Logger, v any) int {
	l.Error().Interface("panic", v).Bytes("stack", debug.Stack()).Int("exit_code", 2).Msg("ahto: ended by a panic")
	return 2
}

// IsServe is whether args (without the program name) run the gateway itself: `serve`, not
// its --stop, --status and --background forms, which only talk to one.
func IsServe(args []string) bool {
	serve := false
	for _, a := range args {
		switch a {
		case "serve":
			serve = true
		case "--stop", "--status", "--background", "-b", "--stdio":
			return false
		}
	}
	return serve
}
