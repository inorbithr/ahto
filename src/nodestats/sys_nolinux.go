//go:build !linux && !darwin

package nodestats

func load1m() *float64 { return nil }
