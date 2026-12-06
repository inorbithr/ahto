//go:build !windows

package upgrade

// busy is false off Windows, where replace is a single atomic rename.
func busy(error) bool { return false }
