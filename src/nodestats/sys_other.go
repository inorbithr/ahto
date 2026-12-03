//go:build !unix

package nodestats

func cpuSeconds() *float64 { return nil }
func peakRSS() *uint64     { return nil }
