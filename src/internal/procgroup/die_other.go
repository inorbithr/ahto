//go:build !linux

package procgroup

import "os/exec"

// DieWithParent is Linux only (Pdeathsig). Elsewhere a child outlives a bench that was killed
// with SIGKILL; the caller keeps a pid file and kills the stale child on its next start.
func DieWithParent(*exec.Cmd) {}
