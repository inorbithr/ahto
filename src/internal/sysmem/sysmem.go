// Package sysmem reads the machine's memory: what nodestats reports and what a memory
// budget given as a share of the machine (lake.limits.answer_memory: "5%") is a share of.
package sysmem

// Total is the memory this process may use in bytes: the machine's, or the cgroup v2
// memory.max it runs under when that is lower (a systemd MemoryMax, a container limit).
// 0 when the system does not say. Machine stays the machine's own figure.
func Total() uint64 {
	t, _ := Machine()
	var n uint64
	if t != nil {
		n = *t
	}
	if c := CgroupLimit(); c > 0 && (n == 0 || c < n) {
		n = c
	}
	return n
}
