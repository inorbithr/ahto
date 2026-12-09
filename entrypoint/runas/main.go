//go:build linux

// Command ahto-runas starts an agent's program as another user, for agents.run_as in a
// container. It is the only program in the image with CAP_SETUID and CAP_SETGID (file
// capabilities), and it is root:ahto 0750 so only the gateway's group can run it; the
// gateway itself holds none. It links the standard library and src/runas only
// (atlas/studies/0065).
package main

import (
	"os"

	"github.com/inorbithr/ahto/src/runas"
)

func main() { os.Exit(runas.Run(os.Args[1:], runas.Default())) }
