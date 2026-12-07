package sysmem

import (
	"os"
	"path/filepath"
	"testing"
)

// A service under a parent with a lower memory.max is held to the lower one; "max" is no
// limit. Before the cgroup was read, Total was the machine's memory whatever the unit set.
func TestCgroupLimitIn(t *testing.T) {
	root := t.TempDir()
	write := func(dir, v string) {
		t.Helper()
		d := filepath.Join(root, dir)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "memory.max"), []byte(v+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("", "max")
	write("system.slice", "max")
	write("system.slice/ahto.service", "10737418240")
	if got := cgroupLimitIn(root, "0::/system.slice/ahto.service\n"); got != 10<<30 {
		t.Errorf("limit = %d, want 10GiB", got)
	}
	write("system.slice", "4294967296")
	if got := cgroupLimitIn(root, "0::/system.slice/ahto.service\n"); got != 4<<30 {
		t.Errorf("limit with a lower parent = %d, want 4GiB", got)
	}
	if got := cgroupLimitIn(root, "0::/nowhere\n"); got != 0 {
		t.Errorf("limit of an unlimited chain = %d, want 0", got)
	}
	if got := cgroupLimitIn(root, "12:memory:/x\n"); got != 0 {
		t.Errorf("limit of a cgroup v1 file = %d, want 0", got)
	}
}
