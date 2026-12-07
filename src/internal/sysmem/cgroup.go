package sysmem

import (
	"io"
	"os"
	pathpkg "path"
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
	// os.Root keeps every read under root, whatever the cgroup file says.
	r, err := os.OpenRoot(root)
	if err != nil {
		return 0
	}
	defer func() { _ = r.Close() }()
	var lowest uint64
	for dir := strings.TrimPrefix(pathpkg.Clean("/"+path), "/"); ; dir = pathpkg.Dir(dir) {
		if f, err := r.Open(pathpkg.Join(dir, "memory.max")); err == nil {
			b, _ := io.ReadAll(io.LimitReader(f, 64))
			_ = f.Close()
			if n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64); err == nil && n > 0 && (lowest == 0 || n < lowest) {
				lowest = n
			}
		}
		if dir == "." || dir == "" {
			break
		}
	}
	return lowest
}
