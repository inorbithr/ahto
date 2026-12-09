//go:build !linux

package peeruid

// Of says it does not know on this system.
func Of(string) (uint32, bool) { return 0, false }
