//go:build !windows

package ui

import "os"

// enableVT is true where a terminal reads escape codes as they are: everywhere but a
// Windows console.
func enableVT(*os.File) bool { return true }
