// Package ui is how the command line talks to a person on stderr: one rule for colour, one
// renderer for log lines, steps, spinners, bars and ok, warn and fail marks, and one progress
// event (RFC 0044). It is built on golang.org/x/term only. stdout stays data.
package ui

import (
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/inorbithr/ahto/src/internal/words"
)

// Mode is how a Renderer writes.
type Mode int

const (
	// Auto picks Fancy or Plain by Detect.
	Auto Mode = iota
	// Plain is one line per event, no escape codes: a pipe, CI, NO_COLOR, TERM=dumb.
	Plain
	// Fancy is colour, a live line with a spinner or a bar, and marks.
	Fancy
	// JSON is one progress event per line (see Event); nothing else from the renderer.
	JSON
)

// ParseMode reads a --progress value: auto, plain or json. Fancy cannot be asked for, only
// detected.
func ParseMode(s string) (Mode, error) {
	switch s {
	case "", "auto":
		return Auto, nil
	case "plain":
		return Plain, nil
	case "json":
		return JSON, nil
	}
	return Auto, fmt.Errorf("--progress: %q is not auto, plain or json", s)
}

// Colors is the one NO_COLOR rule: colour needs a terminal on w, NO_COLOR unset or empty
// (https://no-color.org) and TERM neither unset nor dumb. The renderer asks it; the logger follows the
// renderer's mode. env is os.Getenv in a program and a map in a test.
func Colors(tty bool, env func(string) string) bool {
	if env == nil {
		env = os.Getenv
	}
	t := env("TERM")
	return tty && env("NO_COLOR") == "" && t != "" && t != "dumb"
}

// Terminal returns the terminal w writes to, or nil when it is not one. A writer that
// wraps another (Unwrap() io.Writer) is looked through.
func Terminal(w io.Writer) *os.File {
	for {
		u, ok := w.(interface{ Unwrap() io.Writer })
		if !ok {
			break
		}
		w = u.Unwrap()
	}
	f, ok := w.(*os.File)
	if !ok {
		return nil
	}
	// A character device is not enough: /dev/null is one and nobody answers there.
	if !term.IsTerminal(int(f.Fd())) { //nolint:gosec // a file descriptor fits an int
		return nil
	}
	return f
}

// takesEscapes is the one decision whether a terminal file may be drawn on with escape
// codes: it must be a terminal (f not nil) and, where the platform asks for it (a Windows
// console), virtual terminal processing must switch on. When it does not, the renderer
// stays Plain. enable is enableVT in a program and a stub in a test.
func takesEscapes(f *os.File, enable func(*os.File) bool) bool {
	return f != nil && enable(f)
}

// Clean is s safe to print on one terminal line: control characters (an escape sequence
// that moves the cursor or sets the title), bidirectional overrides and bytes that are not
// UTF-8 are dropped, and a newline or tab becomes a space. Text that comes from outside the
// program (a version string, a path, a check's message) goes through it before it is painted.
func Clean(s string) string {
	s = words.Printable(s)
	if strings.ContainsAny(s, "\n\t") {
		s = strings.NewReplacer("\n", " ", "\t", " ").Replace(s)
	}
	return s
}
