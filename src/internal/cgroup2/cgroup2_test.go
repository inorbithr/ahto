package cgroup2

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func events(t *testing.T, dir, s string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "cgroup.events"), []byte(s), 0o600); err != nil {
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
	events(t, d, "frozen 0\n")
	if _, err := Populated(d); err == nil {
		t.Fatal("no populated line accepted")
	}
	if got, err := Populated(filepath.Join(d, "gone")); err != nil || got {
		t.Fatalf("a gone group: %v %v", got, err)
	}
}

func TestWaitEmpty(t *testing.T) {
	d := t.TempDir()
	events(t, d, "populated 1\n")
	go func() {
		time.Sleep(30 * time.Millisecond)
		events(t, d, "populated 0\n")
	}()
	if err := WaitEmpty(context.Background(), d); err != nil {
		t.Fatal(err)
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
