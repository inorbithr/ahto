//go:build !linux

package query

// onTmpfs is false off Linux: there is no tmpfs guard.
func onTmpfs(string) bool { return false }
