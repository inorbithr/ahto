//go:build linux

package nodestats

import (
	"os"
	"strconv"
	"strings"
)

// load1m is the one-minute load average from /proc/loadavg.
func load1m() *float64 {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return nil
	}
	f, _, _ := strings.Cut(string(b), " ")
	v, err := strconv.ParseFloat(f, 64)
	if err != nil {
		return nil
	}
	return &v
}
