// Package safego starts the long-lived goroutines of a gateway so that a panic in one is
// logged before the process ends (issue 1339).
//
// Go ends the whole process when a goroutine other than main panics, with its default trace
// on stderr and no log line, and the deferred recover of main (cli.LogPanic, issue 1334)
// never sees it. Recover logs the panic as one structured line, with the redacted value
// (restartlog.PanicText), the stack and the goroutine's name, and then panics again with the
// same value. It does not swallow it: a goroutine that died half way leaves the gateway in a
// state nothing can vouch for (a lock held, a worker gone), so the process ends with exit
// code 2 and Go's own all-goroutine trace, as it would have. Because the process ends here,
// the restart record (restartlog) is never closed with Stop, so the next start reads the run
// as unclean and reports it.
//
// Use it for goroutines that live as long as the gateway or a job: the syncer's loops, the
// workers of a pool. Do not wrap every short goroutine.
package safego

import (
	"runtime/debug"

	"github.com/inorbithr/ahto/src/restartlog"
	"github.com/rs/zerolog/log"
)

// Go runs fn in a new goroutine under Recover(name).
func Go(name string, fn func()) {
	go func() {
		defer Recover(name)
		fn()
	}()
}

// Recover is for `defer safego.Recover(name)` at the top of a goroutine (it must be the
// deferred call itself, or recover sees nothing). With no panic it does nothing. With one it
// logs the panic and panics again with the same value.
func Recover(name string) {
	v := recover()
	if v == nil {
		return
	}
	log.Error().Str("goroutine", name).Str("panic", restartlog.PanicText(v)).Bytes("stack", debug.Stack()).
		Int("exit_code", 2).Msg("ahto: a goroutine panicked; the process ends")
	panic(v)
}
