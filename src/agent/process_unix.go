//go:build unix

package agent

import (
	"os/exec"
	"syscall"

	"github.com/inorbithr/ahto/src/internal/procgroup"
)

// group starts the CLI in its own process group, and cancelling kills the whole group,
// so the tools a CLI started die with it.
func group(cmd *exec.Cmd) { procgroup.CancelWith(cmd, syscall.SIGKILL) }
