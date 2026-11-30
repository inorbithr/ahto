//go:build !linux

// Command ahto-guest is the init and agent of an ahto sandbox. It runs only in a Linux
// guest.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "ahto-guest: runs only as PID 1 of a Linux sandbox")
	os.Exit(2)
}
