//go:build windows

package ui

import (
	"os"

	"golang.org/x/sys/windows"
)

// enableVT switches virtual terminal processing on for the console f, so escape codes draw
// and are not printed. It is false when the console refuses (a legacy console): the
// renderer then stays Plain. Switching on twice is harmless.
func enableVT(f *os.File) bool {
	h := windows.Handle(f.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) != nil {
		return false
	}
	if mode&windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING != 0 {
		return true
	}
	return windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) == nil
}
