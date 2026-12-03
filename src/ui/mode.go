// Package ui is how the command line talks to a person on stderr: one rule for colour, one
// renderer for log lines, steps, spinners, bars and ok, warn and fail marks, and one progress
// event (RFC 0044). It is built on golang.org/x/term only. stdout stays data.
package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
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
// (https://no-color.org) and TERM neither unset nor dumb. The logger and the renderer
// both ask it. env is os.Getenv in a program and a map in a test.
func Colors(tty bool, env func(string) string) bool {
	if env == nil {
		env = os.Getenv
	}
	t := env("TERM")
	return tty && env("NO_COLOR") == "" && t != "" && t != "dumb"
}

// Color reports whether w is a terminal that should get colours, with the process
// environment.
func Color(w io.Writer) bool { return Colors(Terminal(w) != nil, nil) }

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
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return nil
	}
	return f
}

// utf8 reports whether the locale can draw the Unicode marks.
func utf8Locale(env func(string) string) bool {
	for _, k := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := env(k); v != "" {
			v = strings.ToLower(v)
			return strings.Contains(v, "utf-8") || strings.Contains(v, "utf8")
		}
	}
	return false
}
