//go:build linux

package firecracker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/inorbithr/ahto/src/sandbox"
)

// capped is a provider with room for n slots and the given parent caps, with no root.
func capped(n, capMiB, capPIDs int) (*Provider, *host) {
	h := &host{slots: make([]*vm, n), sweeping: map[string]bool{}, jails: "/jails", cgroups: "/cg"}
	return &Provider{cfg: Config{UIDBase: 900000, MaxSandboxes: n, ParentMemoryMiB: capMiB, ParentPIDs: capPIDs}, h: h}, h
}

func fakeVM(p *Provider) *vm {
	v := &vm{p: p}
	v.cancel = func() {}
	return v
}

// reserve admits against the cap and takes a slot; the refused guest takes none.
func TestReserveAdmitsAndTakesASlot(t *testing.T) {
	p, h := capped(8, 2048, 256)
	for i := range 3 { // three 640 MiB guests fit in 2048
		if err := h.reserve(fakeVM(p), size{id: "g" + strconv.Itoa(i), machine: machine{MemMiB: 512}}); err != nil {
			t.Fatalf("guest %d: %v", i, err)
		}
	}
	err := h.reserve(fakeVM(p), size{id: "g3", machine: machine{MemMiB: 512}})
	if !errors.Is(err, sandbox.ErrHostFull) {
		t.Fatalf("the fourth guest: %v", err)
	}
	used := 0
	for _, v := range h.slots {
		if v != nil {
			used++
		}
	}
	if used != 3 {
		t.Errorf("%d slots taken, want 3", used)
	}
}

// Two Creates at once where only one fits: exactly one is admitted.
func TestReserveConcurrentOnlyOneFits(t *testing.T) {
	p, h := capped(8, 800, 256) // one 640 MiB guest fits, two do not
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = h.reserve(fakeVM(p), size{id: "c" + strconv.Itoa(i), machine: machine{MemMiB: 512}})
		}()
	}
	wg.Wait()
	ok, full := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, sandbox.ErrHostFull):
			full++
		}
	}
	if ok != 1 || full != 1 {
		t.Errorf("admitted %d, refused %d: %v", ok, full, errs)
	}
}

// Destroy frees the room: the refused guest fits after one ends.
func TestDestroyFreesRoom(t *testing.T) {
	isolate(t)
	p, h := capped(8, 800, 256)
	first := fakeVM(p)
	if err := h.reserve(first, size{id: "one", machine: machine{MemMiB: 512}}); err != nil {
		t.Fatal(err)
	}
	if err := h.reserve(fakeVM(p), size{id: "two", machine: machine{MemMiB: 512}}); !errors.Is(err, sandbox.ErrHostFull) {
		t.Fatalf("the second guest: %v", err)
	}
	if err := first.Destroy(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := h.reserve(fakeVM(p), size{id: "two", machine: machine{MemMiB: 512}}); err != nil {
		t.Errorf("after Destroy: %v", err)
	}
}

// A parent group that holds a process of its own is refused by claim, so a typo in
// --parent-cgroup cannot cap another runtime's group; its files stay as they were.
func TestClaimRefusesAForeignParentGroup(t *testing.T) {
	d := isolate(t)
	cg := filepath.Join(cgroupRoot, "ahto-sandbox")
	if err := os.MkdirAll(cg, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(cg, "cgroup.procs"), "42\n")
	if err := os.Mkdir(filepath.Join(d, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	h := &host{base: filepath.Join(d, "a")}
	err := h.claim(Config{ParentCgroup: "ahto-sandbox", UIDBase: 900000, MaxSandboxes: 4, ParentMemoryMiB: 2048, ParentPIDs: 256})
	_ = h.unlock()
	if err == nil || !strings.Contains(err.Error(), "--parent-cgroup") {
		t.Fatalf("claim: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cg, "memory.max")); err == nil {
		t.Error("the foreign group was written")
	}
}

func claimDocker(t *testing.T, d string) (*host, error) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(d, "a"), 0o700); err != nil {
		t.Fatal(err)
	}
	h := &host{base: filepath.Join(d, "a"), jails: filepath.Join(d, "a", "firecracker")}
	if err := os.MkdirAll(h.jails, 0o700); err != nil {
		t.Fatal(err)
	}
	err := h.claim(Config{ParentCgroup: "docker", UIDBase: 900000, MaxSandboxes: 4, ParentMemoryMiB: 2048, ParentPIDs: 256})
	return h, err
}

// A foreign group with no process of its own whose children have ValidID names is refused
// and left as it was: no limit files, children still there.
func TestClaimRefusesAForeignGroupOfShapedChildren(t *testing.T) {
	d := isolate(t)
	cg := filepath.Join(cgroupRoot, "docker")
	for _, c := range []string{"burstable", "besteffort"} {
		if err := os.MkdirAll(filepath.Join(cg, c), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h, err := claimDocker(t, d)
	_ = h.unlock()
	if err == nil || !strings.Contains(err.Error(), "--parent-cgroup") {
		t.Fatalf("claim: %v", err)
	}
	for _, f := range []string{"memory.max", "pids.max"} {
		if _, err := os.Stat(filepath.Join(cg, f)); err == nil {
			t.Errorf("the foreign group got %s", f)
		}
	}
	for _, c := range []string{"burstable", "besteffort"} {
		if _, err := os.Stat(filepath.Join(cg, c)); err != nil {
			t.Errorf("child %s of the foreign group: %v", c, err)
		}
		if _, err := os.Stat(filepath.Join(cg, c, "cgroup.kill")); err == nil {
			t.Errorf("child %s was killed", c)
		}
	}
}

// A restart over ahto's own leftovers (children with a jail of the same name) is accepted
// and the next Sweep removes them; an empty existing group is accepted too.
func TestClaimAcceptsItsOwnLeftoversAndAnEmptyGroup(t *testing.T) {
	d := isolate(t)
	cg := filepath.Join(cgroupRoot, "docker")
	if err := os.MkdirAll(filepath.Join(cg, "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(d, "a", "firecracker", "old", "root"), 0o700); err != nil {
		t.Fatal(err)
	}
	h, err := claimDocker(t, d)
	if err != nil {
		_ = h.unlock()
		t.Fatalf("own leftovers: %v", err)
	}
	h.slots, h.sweeping = make([]*vm, 2), map[string]bool{}
	p := &Provider{cfg: Config{UIDBase: 900000, MaxSandboxes: 2}, h: h}
	// cgroup2.Kill needs a real cgroupfs to finish; here it is enough that it was asked to
	// kill the leftover group (cgroup.kill written), which Sweep does only for what it owns.
	_ = p.Sweep(context.Background())
	if _, err := os.Stat(filepath.Join(cg, "old", "cgroup.kill")); err != nil { // made mode 0: only its existence is read
		t.Errorf("Sweep did not kill the leftover group: %v", err)
	}
	_ = h.unlock()

	d2 := isolate(t) // an empty existing group
	if err := os.MkdirAll(filepath.Join(cgroupRoot, "docker"), 0o755); err != nil {
		t.Fatal(err)
	}
	h2, err := claimDocker(t, d2)
	_ = h2.unlock()
	if err != nil {
		t.Fatalf("an empty group: %v", err)
	}
}
