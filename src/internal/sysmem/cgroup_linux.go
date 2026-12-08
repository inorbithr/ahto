//go:build linux

package sysmem

import "os"

// CgroupLimit is the lowest cgroup v2 memory.max from this process's cgroup up to the
// root, in bytes; 0 when there is none ("max", cgroup v1, or no cgroup files).
func CgroupLimit() uint64 { return OwnCgroup().Limit }

// OwnCgroup is what this process's cgroup v2 says about memory: its limit, its use and the
// oom_kill count of its memory.events. All zero without cgroup v2 files.
func OwnCgroup() Cgroup {
	self, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return Cgroup{}
	}
	return cgroupIn("/sys/fs/cgroup", string(self))
}
