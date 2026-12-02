// Package sysmem reads the machine's memory: what nodestats reports and what a memory
// budget given as a share of the machine (lake.limits.answer_memory: "5%") is a share of.
package sysmem

// Total is the machine's memory in bytes, 0 when the system does not say.
func Total() uint64 {
	t, _ := Machine()
	if t == nil {
		return 0
	}
	return *t
}
