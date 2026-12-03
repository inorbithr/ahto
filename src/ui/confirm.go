package ui

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// ErrNoTerminal is Confirm's answer when stdin is not a terminal: there is no one to ask.
var ErrNoTerminal = errors.New("not a terminal to ask on")

// Confirm asks q on w and reads one line from in. in must be a terminal by the one rule
// (Terminal); otherwise it returns ErrNoTerminal without writing anything, so a pipe or CI
// never blocks. Only y or yes (any case) is true; the default is no.
func Confirm(in *os.File, w io.Writer, q string) (bool, error) {
	if Terminal(in) == nil {
		return false, ErrNoTerminal
	}
	return Ask(in, w, q), nil
}

// Ask writes "q [y/N] " to w and reads one answer from r. It does not check for a terminal;
// Confirm does. A read error or end of input is no.
func Ask(r io.Reader, w io.Writer, q string) bool {
	_, _ = fmt.Fprintf(w, "%s [y/N] ", q)
	line, _ := bufio.NewReader(r).ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "y" || a == "yes"
}
