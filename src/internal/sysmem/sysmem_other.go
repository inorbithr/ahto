//go:build !linux && !darwin

package sysmem

// Machine is unknown on this system.
func Machine() (total, avail *uint64) { return nil, nil }
