// Package launch runs a sandboxed program in a terminal of its own (RFC 0061, "The real
// asker"). It stands between the outer terminal and the program: the program gets a fresh
// pty as its controlling terminal and no descriptor of the outer one, every process of the
// run is stopped before the outer terminal is given back, and that terminal is cleaned up.
//
// It confines nothing by itself: the start line comes from a provider. It takes over the
// process it runs in (signals, the reaping of children), so it is for a process of its own.
package launch

import (
	"io"
	"os"
	"time"
)

// Options is one run.
type Options struct {
	// In and Out are the outer terminal. Both must be terminals.
	In, Out *os.File
	// Dir is the folder the program starts in.
	Dir string
	// Start answers the argv and environment of the program, for the pty whose path is
	// terminal: the one terminal device it may open besides /dev/tty.
	Start func(terminal string) (argv, env []string, err error)
	// Hold, when set, is told whether a process of the run may be left. Run closes it.
	Hold *Hold
	// Warn takes what the launcher has to say after the terminal is given back.
	Warn io.Writer
	// Grace is how long the processes have to end by themselves before they are
	// killed, and AnswerWait how long the outer terminal has to answer the queries;
	// zero is 2 s.
	Grace, AnswerWait time.Duration
}

const defaultWait = 2 * time.Second
