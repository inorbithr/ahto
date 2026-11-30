//go:build linux

// Command ahto-guest is the init and agent of an ahto sandbox. The kernel starts it as
// PID 1; it starts itself again as the agent ("ahto-guest agent"), which serves the host
// over vsock. Build it static: CGO_ENABLED=0.
package main

import (
	"fmt"
	"os"

	"github.com/inorbithr/ahto/src/sandbox/guest"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "agent" {
		err := guest.Agent()
		fmt.Fprintf(os.Stderr, "ahto-guest: agent: %v\n", err)
		os.Exit(1)
	}
	if os.Getpid() != 1 {
		fmt.Fprintln(os.Stderr, "ahto-guest: runs as PID 1 of a sandbox")
		os.Exit(2)
	}
	guest.Init()
}
