package cgroup2

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
)

// writeEvents replaces dir/cgroup.events whole, as the kernel presents it: a read sees the
// old content or the new, never a truncated file.
func writeEvents(dir, s string) error {
	return atomicfile.Write(filepath.Join(dir, "cgroup.events"), []byte(s))
}

func events(t *testing.T, dir, s string) {
	t.Helper()
	if err := writeEvents(dir, s); err != nil {
		t.Fatal(err)
	}
}

func TestPopulated(t *testing.T) {
	d := t.TempDir()
	for s, want := range map[string]bool{"populated 1\nfrozen 0\n": true, "populated 0\nfrozen 0\n": false} {
		events(t, d, s)
		if got, err := Populated(d); err != nil || got != want {
			t.Fatalf("%q: %v %v", s, got, err)
		}
	}
	for _, s := range []string{"frozen 0\n", ""} {
		events(t, d, s)
		if _, err := Populated(d); err == nil {
			t.Fatalf("%q: no populated line accepted", s)
		}
	}
	if got, err := Populated(filepath.Join(d, "gone")); err != nil || got {
		t.Fatalf("a gone group: %v %v", got, err)
	}
}

// The group stays busy while its events file is rewritten many times, and WaitEmpty
// returns only once it says populated 0.
func TestWaitEmpty(t *testing.T) {
	d := t.TempDir()
	events(t, d, "populated 1\n")
	var emptied atomic.Bool
	done := make(chan struct{})
	defer func() { <-done }()
	go func() {
		defer close(done)
		for range 200 {
			if err := writeEvents(d, "populated 1\n"); err != nil {
				t.Error(err)
			}
			time.Sleep(100 * time.Microsecond)
		}
		emptied.Store(true)
		if err := writeEvents(d, "populated 0\n"); err != nil {
			t.Error(err)
		}
	}()
	if err := WaitEmpty(context.Background(), d); err != nil {
		t.Fatal(err)
	}
	if !emptied.Load() {
		t.Fatal("WaitEmpty returned while the group was busy")
	}
	events(t, d, "populated 1\n")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := WaitEmpty(ctx, d); err == nil {
		t.Fatal("a busy group passed")
	}
}

func TestKill(t *testing.T) {
	d := t.TempDir()
	if err := Kill(context.Background(), filepath.Join(d, "gone"), time.Second); err != nil {
		t.Fatalf("killing a gone group: %v", err)
	}
	g := filepath.Join(d, "g")
	if err := os.Mkdir(g, 0o700); err != nil {
		t.Fatal(err)
	}
	events(t, g, "populated 1\n")
	if err := os.WriteFile(filepath.Join(g, "cgroup.kill"), nil, 0o600); err != nil { // cgroupfs has it
		t.Fatal(err)
	}
	start := time.Now()
	if err := Kill(context.Background(), g, 50*time.Millisecond); err == nil {
		t.Fatal("a group that stays busy was removed")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("Kill waited past its bound")
	}
	if b, err := os.ReadFile(filepath.Join(g, "cgroup.kill")); err != nil || string(b) != "1" {
		t.Fatalf("cgroup.kill = %q, %v", b, err)
	}
}

// Groups below a group are removed, deepest first; rmdir alone refuses the parent. The
// group's own files are left.
func TestRemoveTreeRemovesGroupsBelow(t *testing.T) {
	d := filepath.Join(t.TempDir(), "g")
	if err := os.MkdirAll(filepath.Join(d, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	events(t, filepath.Join(d, "a", "b"), "populated 0\n") // a file of a group below goes with it
	if err := removeTree(filepath.Join(d, "a")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(d, "a")); !os.IsNotExist(err) {
		t.Fatalf("the group stayed: %v", err)
	}
	if err := removeTree(d); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(d); !os.IsNotExist(err) {
		t.Fatalf("the top group stayed: %v", err)
	}
}
