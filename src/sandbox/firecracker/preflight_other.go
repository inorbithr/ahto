//go:build !linux

package firecracker

func cgroupRootDir() string { return defaultCgDir }

// checkConfig checks nothing off Linux; Preflight returns before it is called.
func checkConfig(Config) []Finding { return nil }
