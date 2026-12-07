package sysmem

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// cgroupLimitIn is CgroupLimit for a cgroup file's text self (the "0::/path" line) and the
// cgroup mount root.
func cgroupLimitIn(root, self string) uint64 {
	var path string
	for _, l := range strings.Split(self, "\n") {
		if p, ok := strings.CutPrefix(l, "0::"); ok {
			path = p
		}
	}
	if path == "" {
		return 0
	}
	var lowest uint64
	for dir := filepath.Join(root, filepath.Clean("/"+path)); strings.HasPrefix(dir, root); dir = filepath.Dir(dir) {
		if b, err := os.ReadFile(filepath.Join(dir, "memory.max")); err == nil {
			if n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); err == nil && n > 0 && (lowest == 0 || n < lowest) {
				lowest = n
			}
		}
		if dir == root {
			break
		}
	}
	return lowest
}
