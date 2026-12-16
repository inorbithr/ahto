package firecracker

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/inorbithr/ahto/src/sandbox"
)

// guestOverheadMiB is what a guest's memory.max holds above its RAM: Firecracker's own
// memory and the jailer's.
const guestOverheadMiB = 128

// jailPIDs is the jail's pids.max: Firecracker's own threads with room to spare. The
// guest's processes live in the guest and do not count.
const jailPIDs = 64

// The host's flags that set the parent group's caps; the messages name them.
const (
	flagParentMemory = "--parent-memory-mib of `ahto sandbox host`"
	flagParentPIDs   = "--parent-pids of `ahto sandbox host`"
)

// guestLimitMiB is a guest's memory.max in MiB for memMiB of guest RAM. The jailer is
// started with it, and the parent's cap is checked against the sum of it. It is an int64
// so the byte math (<<20) cannot overflow an int on a 32-bit build.
func guestLimitMiB(memMiB int) int64 { return int64(memMiB) + guestOverheadMiB }

// checkParentCaps refuses, at host start, a cap that cannot hold one default guest (its
// memory.max, or the jail's pids.max). Without it every Create would fail one by one.
func checkParentCaps(capMiB, capPIDs int) error {
	if min := guestLimitMiB(DefaultMemMiB); int64(capMiB) < min {
		return fmt.Errorf("firecracker: %s is %d MiB, under the %d MiB one default sandbox needs (%d MiB of memory and %d MiB of overhead); raise it",
			flagParentMemory, capMiB, min, DefaultMemMiB, guestOverheadMiB)
	}
	if capPIDs < jailPIDs {
		return fmt.Errorf("firecracker: %s is %d, under the %d processes one sandbox may run; raise it", flagParentPIDs, capPIDs, jailPIDs)
	}
	return nil
}

// admit checks that a guest of memMiB fits under the parent caps beside the guests with
// the given RAM sizes: the sum of their memory.max under capMiB, and the sum of their
// pids.max (jailPIDs each, the VMM's own threads) under capPIDs. It returns a
// *sandbox.FullError naming the flag.
func admit(capMiB, capPIDs, memMiB int, running []int) error {
	want := guestLimitMiB(memMiB)
	if want > int64(capMiB) {
		return &sandbox.FullError{Msg: fmt.Sprintf(
			"firecracker: a sandbox with %d MiB of memory needs a memory.max of %d MiB, over the host's cap of %d MiB: raise %s or ask for less memory",
			memMiB, want, capMiB, flagParentMemory)}
	}
	var used int64
	for _, m := range running {
		used += guestLimitMiB(m)
	}
	if used+want > int64(capMiB) {
		return &sandbox.FullError{Msg: fmt.Sprintf(
			"firecracker: the host is full: %d sandboxes use %d of %d MiB, and this one needs %d MiB more (%s); try again when one ends",
			len(running), used, capMiB, want, flagParentMemory)}
	}
	if int64(len(running)+1)*jailPIDs > int64(capPIDs) {
		return &sandbox.FullError{Msg: fmt.Sprintf(
			"firecracker: the host is full: %d sandboxes may run %d processes each, and the cap is %d processes (%s); try again when one ends",
			len(running)+1, jailPIDs, capPIDs, flagParentPIDs)}
	}
	return nil
}

// checkParentGroup refuses a parent cgroup dir that exists but that ahto cannot prove it
// made, so a typo in --parent-cgroup cannot cap, sweep or remove another runtime's
// group. cgroupfs holds no marker file, so the proof is the shape: the group has no
// process of its own, and every group below it is a sandbox of this host, which means a
// folder of the same name under jails (the jail ahto made for it). A group with no
// group below it passes: Sweep has nothing to kill in it, and an empty group is what a
// host that died after its sandboxes ended leaves. A missing dir is fine: the host makes
// it. claim calls it with the lock on dir held, so the group cannot change between the
// check and the writes.
func checkParentGroup(dir, jails string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "cgroup.procs")); err == nil && len(bytes.TrimSpace(b)) > 0 {
		return fmt.Errorf("firecracker: the cgroup %s already exists and holds processes of its own, so ahto did not make it; use another --parent-cgroup", dir)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if !sandbox.ValidID(e.Name()) {
			return fmt.Errorf("firecracker: the cgroup %s already exists with a group %q that is not a sandbox's, so ahto did not make it; use another --parent-cgroup", dir, e.Name())
		}
		if fi, err := os.Lstat(filepath.Join(jails, e.Name())); err != nil || !fi.IsDir() {
			return fmt.Errorf("firecracker: the cgroup %s already exists with a group %q that has no jail of this host, so ahto did not make it; use another --parent-cgroup", dir, e.Name())
		}
	}
	return nil
}

// writeParentLimits sets memory.max and pids.max of the parent cgroup dir from cfg, which
// has its defaults.
func writeParentLimits(dir string, cfg Config) error {
	for _, f := range []struct{ name, val string }{
		{"memory.max", strconv.FormatInt(int64(cfg.ParentMemoryMiB)<<20, 10)},
		{"pids.max", strconv.Itoa(cfg.ParentPIDs)},
	} {
		if err := os.WriteFile(filepath.Join(dir, f.name), []byte(f.val), 0o644); err != nil { //nolint:gosec // a cgroup control file
			return fmt.Errorf("firecracker: set %s of the parent cgroup: %w (the cgroup's parent must enable the memory and pids controllers)", f.name, err)
		}
	}
	return nil
}

// flagMaxDisk is the host's flag that bounds its folder; the messages name it.
const flagMaxDisk = "--max-disk-mib of `ahto sandbox host`"

// checkDisk refuses a sandbox with a work disk of workMiB when the folder, which holds
// usedMiB, would then pass capMiB. A work disk is sparse, so the check counts what the
// folder holds now plus the whole of the new disk, the most this sandbox may add. It
// returns a *sandbox.FullError with Disk set, which the host sends as sandbox_disk_full.
func checkDisk(usedMiB int64, workMiB, capMiB int) error {
	if usedMiB+int64(workMiB) > int64(capMiB) {
		return &sandbox.FullError{Disk: true, Msg: fmt.Sprintf(
			"firecracker: the host's disk is full: its folder holds %d of %d MiB, and this sandbox's work disk may add %d MiB (%s); try again when a sandbox ends",
			usedMiB, capMiB, workMiB, flagMaxDisk)}
	}
	return nil
}
