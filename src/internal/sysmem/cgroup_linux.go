//go:build linux

package sysmem

import (
	"os"
	"sync"
)

// CgroupLimit is the lowest cgroup v2 memory.max from this process's cgroup up to the
// root, in bytes; 0 when there is none ("max", cgroup v1, or no cgroup files).
func CgroupLimit() uint64 {
	self, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return 0
	}
	return cgroupLimitIn("/sys/fs/cgroup", string(self))
}

// bootID is the id of the running boot, read once: it cannot change under a process.
var bootID = sync.OnceValue(func() string {
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return string(b)
})

// OwnCgroup is what this process's cgroup v2 says about memory: its limit, its use and the
// oom_kill count of its memory.events (zero without cgroup v2 files), and the machine's own
// count of memory kills.
func OwnCgroup() (c Cgroup) {
	if self, err := os.ReadFile("/proc/self/cgroup"); err == nil {
		c = cgroupIn("/sys/fs/cgroup", string(self))
	}
	if vmstat, err := os.ReadFile("/proc/vmstat"); err == nil {
		c.addMachine(string(vmstat), bootID())
	}
	return c
}
