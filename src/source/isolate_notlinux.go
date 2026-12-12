//go:build unix && !linux

package source

import "os/exec"

// parentDeath is a no-op: only Linux has a parent-death signal; watchWorker checks the
// parent here.
func parentDeath(*exec.Cmd) {}

// currentRSS is not known here: usage falls back to the peak (Maxrss).
func currentRSS() (uint64, bool) { return 0, false }
