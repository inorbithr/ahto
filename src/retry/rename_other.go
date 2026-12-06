//go:build !windows

package retry

// busy is false off Windows, where a rename is one atomic call.
func busy(error) bool { return false }
