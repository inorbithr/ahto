//go:build !linux

// Command ahto-runas is Linux only.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "ahto-runas: needs Linux")
	os.Exit(1)
}
