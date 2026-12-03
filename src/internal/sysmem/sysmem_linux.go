//go:build linux

package sysmem

import (
	"bufio"
	"bytes"
	"os"
	"strconv"
	"strings"
)

// Machine is MemTotal and MemAvailable from /proc/meminfo, in bytes.
func Machine() (total, avail *uint64) {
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
