//go:build linux

package nodestats

import (
	"bufio"
	"bytes"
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

// machineMemory is MemTotal and MemAvailable from /proc/meminfo, in bytes.
func machineMemory() (total, avail *uint64) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return nil, nil
	}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest) // "16316412 kB"
		if len(f) == 0 {
			continue
		}
		kb, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		v := kb << 10
		switch name {
		case "MemTotal":
			total = &v
		case "MemAvailable":
			avail = &v
		}
	}
	return total, avail
}
