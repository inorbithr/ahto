//go:build !unix

package procgroup

import (
	"errors"
	"os/exec"
)

// RunAs is not possible on this system.
func RunAs(*exec.Cmd, uint32, uint32) error {
	return errors.New("procgroup: running as another user needs a Unix system")
}
