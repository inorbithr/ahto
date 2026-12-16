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
	if err := admit(2048, 256, 512, []int{512, 512}); err != nil {
		t.Errorf("a guest that fits was refused: %v", err)
	}
	err := admit(2048, 256, 512, []int{512, 512, 512})
	if !errors.Is(err, sandbox.ErrHostFull) || !strings.Contains(err.Error(), "--parent-memory-mib") {
		t.Errorf("the guest over the cap: %v", err)
	}
	// One guest alone over the cap is refused at once, naming the flag.
	err = admit(512, 256, 512, nil)
	if !errors.Is(err, sandbox.ErrHostFull) || !strings.Contains(err.Error(), "--parent-memory-mib") {
		t.Errorf("the guest over an empty host: %v", err)
	}
}

// Each guest counts its pids.max (jailPIDs); the pids cap refuses a guest the memory cap
// would admit.
func TestAdmitPIDs(t *testing.T) {
	if err := admit(1<<20, 128, 128, []int{128}); err != nil {
		t.Errorf("two guests of 64 pids under 128: %v", err)
	}
	err := admit(1<<20, 128, 128, []int{128, 128})
	if !errors.Is(err, sandbox.ErrHostFull) || !strings.Contains(err.Error(), "--parent-pids") {
		t.Errorf("a third guest over 128 pids: %v", err)
	}
}

// The byte math is int64: 4 GiB of memory.max overflows a 32-bit int.
func TestParentBytesDoNotOverflow(t *testing.T) {
	dir := t.TempDir()
	if err := writeParentLimits(dir, Config{ParentMemoryMiB: 1 << 22, ParentPIDs: 1}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "memory.max"))
	if string(b) != "4398046511104" {
		t.Errorf("memory.max = %q", b)
	}
	if got := guestLimitMiB(8192) << 20; got != (8192+128)<<20 {
		t.Errorf("guestLimitMiB<<20 = %d", got)
	}
}

// A cap under one default guest is refused when the host starts (withDefaults runs in New),
// naming the flag, not at each Create.
func TestStartRefusesACapUnderOneGuest(t *testing.T) {
	base := Config{Jailer: "/a", Firecracker: "/b", Kernel: "/c", Rootfs: "/d", BaseDir: "/e"}
	for name, c := range map[string]Config{
		"memory": {ParentMemoryMiB: 639},
		"pids":   {ParentPIDs: jailPIDs - 1},
	} {
		cfg := base
		cfg.ParentMemoryMiB, cfg.ParentPIDs = c.ParentMemoryMiB, c.ParentPIDs
		_, err := cfg.withDefaults()
		want := "--parent-memory-mib"
		if name == "pids" {
			want = "--parent-pids"
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	cfg := base
	cfg.ParentMemoryMiB = 640
	if _, err := cfg.withDefaults(); err != nil {
		t.Errorf("exactly one default guest was refused: %v", err)
	}
}

func TestParentGroupOwnership(t *testing.T) {
	d := t.TempDir()
	jails := filepath.Join(d, "jails")
	if err := os.MkdirAll(filepath.Join(jails, "run-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkParentGroup(filepath.Join(d, "missing"), jails); err != nil {
		t.Errorf("a missing group: %v", err)
	}
	empty := filepath.Join(d, "empty") // an existing group with no group below it is accepted
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkParentGroup(empty, jails); err != nil {
		t.Errorf("an empty group: %v", err)
	}
	mine := filepath.Join(d, "mine") // what a dead host left: sandbox folders with jails, no process
	if err := os.MkdirAll(filepath.Join(mine, "run-1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mine, "cgroup.procs"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkParentGroup(mine, jails); err != nil {
		t.Errorf("a group of sandbox folders: %v", err)
	}
	withProc := filepath.Join(d, "proc")
	if err := os.Mkdir(withProc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(withProc, "cgroup.procs"), []byte("42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkParentGroup(withProc, jails); err == nil || !strings.Contains(err.Error(), "--parent-cgroup") {
		t.Errorf("a group with a process: %v", err)
	}
	foreign := filepath.Join(d, "foreign")
	if err := os.MkdirAll(filepath.Join(foreign, "ssh.service"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkParentGroup(foreign, jails); err == nil || !strings.Contains(err.Error(), "ssh.service") {
		t.Errorf("a group of another runtime: %v", err)
	}
	// Children whose names pass ValidID but that have no jail here (docker's kubepods
	// style groups) are not ahto's.
	shaped := filepath.Join(d, "shaped")
	for _, c := range []string{"burstable", "besteffort"} {
		if err := os.MkdirAll(filepath.Join(shaped, c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := checkParentGroup(shaped, jails); err == nil || !strings.Contains(err.Error(), "--parent-cgroup") {
		t.Errorf("a group of ValidID-shaped children with no jails: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(shaped, "run-1"), 0o755); err != nil { // one with a jail does not save the rest
		t.Fatal(err)
	}
	if err := checkParentGroup(shaped, jails); err == nil {
		t.Error("one child with a jail made a mixed group pass")
	}
}

// A write that fails for another reason than a missing folder names the file and the fix.
func TestParentLimitsWriteFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "memory.max"), 0o755); err != nil { // writing a folder fails
		t.Fatal(err)
	}
	err := writeParentLimits(dir, Config{ParentMemoryMiB: 1024, ParentPIDs: 99})
	if err == nil || !strings.Contains(err.Error(), "memory.max") || errors.Is(err, os.ErrNotExist) {
		t.Errorf("write failure: %v", err)
	}
}

// A sandbox is refused over the disk bound with a FullError that carries the reason
// sandbox_disk_full and names the flag; under it, or exactly at it, it is admitted.
func TestCheckDisk(t *testing.T) {
	if err := checkDisk(7000, 1024, 8192); err != nil {
		t.Fatalf("exactly at the bound: %v", err)
	}
	err := checkDisk(7200, 1024, 8192)
	if err == nil || !errors.Is(err, sandbox.ErrDiskFull) || sandbox.RefusalReason(err) != sandbox.ReasonDiskFull {
		t.Fatalf("over the bound: %v", err)
	}
	if !strings.Contains(err.Error(), "--max-disk-mib") {
		t.Errorf("the refusal does not name the flag: %v", err)
	}
	if sandbox.RefusalReason(&sandbox.FullError{Msg: "x"}) != sandbox.ReasonHostFull || sandbox.RefusalReason(errors.New("x")) != "" {
		t.Error("RefusalReason names the wrong reason")
	}
}
