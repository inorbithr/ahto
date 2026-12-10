package firecracker

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/sandbox"
)

func TestParentLimitsWritten(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{ParentMemoryMiB: 1024, ParentPIDs: 99}
	if err := writeParentLimits(dir, cfg); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"memory.max": "1073741824", "pids.max": "99"} {
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(b) != want {
			t.Errorf("%s = %q, %v; want %q", name, b, err, want)
		}
	}
	if err := writeParentLimits(filepath.Join(dir, "missing"), cfg); err == nil {
		t.Error("a missing group was written")
	}
}

func TestParentDefaults(t *testing.T) {
	c := Config{Jailer: "/a", Firecracker: "/b", Kernel: "/c", Rootfs: "/d", BaseDir: "/e"}
	c, err := c.withDefaults()
	if err != nil {
		t.Fatal(err)
	}
	if c.ParentMemoryMiB != 2048 || c.ParentPIDs != 256 {
		t.Errorf("defaults = %d MiB, %d pids", c.ParentMemoryMiB, c.ParentPIDs)
	}
	c.ParentPIDs = -1
	if _, err := c.withDefaults(); err == nil {
		t.Error("a negative parent_pids was accepted")
	}
}

func TestAdmit(t *testing.T) {
	// 512 MiB guests use 640 MiB of memory.max each: three fit in 2048, a fourth does not.
	if err := admit(2048, 512, []int{512, 512}); err != nil {
		t.Errorf("a guest that fits was refused: %v", err)
	}
	err := admit(2048, 512, []int{512, 512, 512})
	if !errors.Is(err, sandbox.ErrHostFull) || !strings.Contains(err.Error(), "parent_memory_mib") {
		t.Errorf("the guest over the cap: %v", err)
	}
	// One guest alone over the cap is refused at once, naming the setting.
	err = admit(512, 512, nil)
	if !errors.Is(err, sandbox.ErrHostFull) || !strings.Contains(err.Error(), "agents.dispatch.firecracker.parent_memory_mib") {
		t.Errorf("the guest over an empty host: %v", err)
	}
}
