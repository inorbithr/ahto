package firecracker

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/inorbithr/ahto/src/sandbox"
)

// guestOverheadMiB is what a guest's memory.max holds above its RAM: Firecracker's own
// memory and the jailer's.
const guestOverheadMiB = 128

// guestLimitMiB is a guest's memory.max in MiB for memMiB of guest RAM. The jailer is
// started with it, and the parent's cap is checked against the sum of it.
func guestLimitMiB(memMiB int) int { return memMiB + guestOverheadMiB }

// admit checks that a guest of memMiB fits under the parent cap capMiB beside the guests
// with the given RAM sizes. It returns a *sandbox.FullError naming the setting.
func admit(capMiB, memMiB int, running []int) error {
	want := guestLimitMiB(memMiB)
	if want > capMiB {
		return &sandbox.FullError{Msg: fmt.Sprintf(
			"firecracker: a sandbox with %d MiB of memory needs a memory.max of %d MiB, over the host's cap of %d MiB: raise agents.dispatch.firecracker.parent_memory_mib or ask for less memory",
			memMiB, want, capMiB)}
	}
	used := 0
	for _, m := range running {
		used += guestLimitMiB(m)
	}
	if used+want > capMiB {
		return &sandbox.FullError{Msg: fmt.Sprintf(
			"firecracker: the host is full: %d sandboxes use %d of %d MiB, and this one needs %d MiB more (agents.dispatch.firecracker.parent_memory_mib); try again when one ends",
			len(running), used, capMiB, want)}
	}
	return nil
}

// writeParentLimits sets memory.max and pids.max of the parent cgroup dir from cfg, which
// has its defaults.
func writeParentLimits(dir string, cfg Config) error {
	for _, f := range []struct{ name, val string }{
		{"memory.max", strconv.Itoa(cfg.ParentMemoryMiB << 20)},
		{"pids.max", strconv.Itoa(cfg.ParentPIDs)},
	} {
		if err := os.WriteFile(filepath.Join(dir, f.name), []byte(f.val), 0o644); err != nil { //nolint:gosec // a cgroup control file
			return fmt.Errorf("firecracker: set %s of the parent cgroup: %w (the cgroup's parent must enable the memory and pids controllers)", f.name, err)
		}
	}
	return nil
}
