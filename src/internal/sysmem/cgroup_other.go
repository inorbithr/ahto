//go:build !linux

package sysmem

// CgroupLimit is 0: only Linux has cgroups.
func CgroupLimit() uint64 { return 0 }
