//go:build !linux && !darwin && !windows

package sandbox

// hostItems is empty where ahto has no native sandbox: only the Firecracker item remains.
func hostItems() []Item { return nil }
