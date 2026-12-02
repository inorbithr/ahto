//go:build unix

package decide

import (
	"os/exec"
	"syscall"

	"github.com/inorbithr/ahto/src/internal/procgroup"
)

// group starts the command in its own process group, and cancelling kills the whole
// group, so what the command started dies with it.
func group(cmd *exec.Cmd) { procgroup.CancelWith(cmd, syscall.SIGKILL) }
