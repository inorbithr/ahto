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

// The own group's use and oom_kill come from its own files, the limit from the lowest of the chain.
func TestCgroupIn(t *testing.T) {
	root := t.TempDir()
	write := func(dir, name, v string) {
		t.Helper()
		d := filepath.Join(root, dir)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, name), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("system.slice", "memory.max", "max\n")
	write("system.slice", "memory.events", "oom_kill 9\n")
	write("system.slice/ahto.service", "memory.max", "314572800\n")
	write("system.slice/ahto.service", "memory.current", "300000000\n")
	write("system.slice/ahto.service", "memory.events", "low 0\nhigh 0\nmax 12\noom 3\noom_kill 2\noom_group_kill 0\n")
	got := cgroupIn(root, "0::/system.slice/ahto.service\n")
	if want := (Cgroup{Limit: 300 << 20, Current: 300000000, OOMKill: 2}); got != want {
		t.Errorf("cgroup = %+v, want %+v", got, want)
	}
	if got := cgroupIn(root, "0::/missing\n"); got != (Cgroup{}) {
		t.Errorf("cgroup of a missing group = %+v, want zero", got)
	}
	if got := cgroupIn(root, "1:name=x:/y\n"); got != (Cgroup{}) {
		t.Errorf("cgroup of a v1 file = %+v, want zero", got)
	}
}

// The machine's count comes from /proc/vmstat, and says nothing without the boot id.
func TestAddMachine(t *testing.T) {
	const vmstat = "nr_free_pages 1\npgmajfault 3\noom_kill 17\nnuma_hit 5\n"
	for _, tc := range []struct{ vmstat, boot, wantBoot string }{
		{vmstat, "b1\n", "b1"},
		{vmstat, "", ""},
		{"nr_free_pages 1\n", "b1\n", ""},
	} {
		var c Cgroup
		c.addMachine(tc.vmstat, tc.boot)
		if c.Boot != tc.wantBoot || (tc.wantBoot != "" && c.MachineOOMKill != 17) {
			t.Errorf("addMachine(%q, %q) = %+v", tc.vmstat, tc.boot, c)
		}
	}
}

// BenchmarkOwnCgroup is the read a running gateway does at every beat (3 s).
func BenchmarkOwnCgroup(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		_ = OwnCgroup()
	}
}
