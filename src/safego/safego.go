// Package safego starts the long-lived goroutines of a gateway so that a panic in one is
// logged before the process ends (issue 1339).
//
// Go ends the whole process when a goroutine other than main panics, with its default trace
// on stderr and no log line, and the deferred recover of main (cli.LogPanic, issue 1334)
// never sees it. Recover logs the panic as one structured line, with the redacted value
// (see Text), the stack and the goroutine's name, and then panics again with the
// same value. It does not swallow it: a goroutine that died half way leaves the gateway in a
// state nothing can vouch for (a lock held, a worker gone), so the process ends with exit
// code 2 and Go's own all-goroutine trace, as it would have. Because the process ends here,
// the restart record (restartlog) is never closed with Stop, so the next start reads the run
// as unclean and reports it.
//
// safego imports nothing heavy, so the light build's packages (src/protocol) can use it.
// The redaction of the value (internal/redact, which pulls the secret scanner and the git
// package) therefore lives behind SetText, which restartlog calls from its init: a binary
// that links restartlog logs the redacted value, and one that does not logs only the value's
// type, never the value. TestDepsStayLight fails if safego imports restartlog again.
//
// Use it for goroutines that live as long as the gateway or a job: the syncer's loops, the
// workers of a pool. Do not wrap every short goroutine.
package safego

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync/atomic"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// text is the redactor of panic values; nil until SetText, and then the value is withheld.
var text atomic.Pointer[func(any) string]

// SetText installs the function that turns a panic value into log-safe text (masked of
// secrets and cut). restartlog installs PanicText; call it once, at init.
func SetText(f func(any) string) { text.Store(&f) }

// Text is v as log-safe text: through the installed redactor, or, when none is linked, only
// its type, so an unredacted value never reaches a log.
func Text(v any) string {
	if f := text.Load(); f != nil {
		return (*f)(v)
	}
	return fmt.Sprintf("%T (value withheld: no redaction linked)", v)
}

// LogPanic is the one place that builds the line for a panic that ends the process: the
// value as Text, the stack and exit code 2, under msg. Call it from the deferred function
// that recovered v, so the stack still shows the panic. fields may add more, or be nil.
func LogPanic(l zerolog.Logger, msg string, v any, fields func(*zerolog.Event)) {
	e := l.Error()
	if fields != nil {
		fields(e)
	}
	e.Str("panic", Text(v)).Bytes("stack", debug.Stack()).Int("exit_code", 2).Msg(msg)
}

// Go runs fn in a new goroutine under Recover(name).
func Go(name string, fn func()) {
	go func() {
		defer Recover(name)
		fn()
	}()
}

// Bounded runs fn on its own goroutine under Recover(name) and answers when fn returns or
// ctx ends, whichever is first. It is for calls that hold on past their context, such as the
// MCP SDK's 5 s wait to cancel and close against a server that never answers (issues 1363,
// 1376). When ctx ends first it answers the zero value and context.Cause(ctx), and the same
// goroutine hands a late success to release, so nothing leaks. release may be nil.
func Bounded[T any](ctx context.Context, name string, fn func() (T, error), release func(T)) (T, error) {
	type result struct {
		v   T
		err error
	}
	done := make(chan result, 1)
	Go(name, func() {
		v, err := fn()
		done <- result{v, err}
	})
	select {
	case r := <-done:
		return r.v, r.err
	case <-ctx.Done():
		if release != nil {
			Go(name+": release late result", func() {
				if r := <-done; r.err == nil {
					release(r.v)
				}
			})
		}
		var zero T
		return zero, context.Cause(ctx)
	}
}

// Recover is for `defer safego.Recover(name)` at the top of a goroutine (it must be the
// deferred call itself, or recover sees nothing). With no panic it does nothing. With one it
// logs the panic and panics again with the same value.
func Recover(name string) {
	v := recover()
	if v == nil {
		return
	}
	LogPanic(log.Logger, "ahto: a goroutine panicked; the process ends", v,
		func(e *zerolog.Event) { e.Str("goroutine", name) })
	panic(v)
}
