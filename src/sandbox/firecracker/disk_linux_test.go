//go:build linux

package firecracker

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/inorbithr/ahto/src/sandbox"
)

// noise returns n bytes a file system cannot compress away.
func noise(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

// The folder's use counts the blocks files really take: a sparse disk counts what was
// written to it, and a file every jail links (the staged kernel and image) counts once.
func TestDirUsedMiBCountsBlocksOnceAndSparseAsWritten(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "image"), noise(t, 4<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"j1", "j2", "j3"} {
		if err := os.Link(filepath.Join(d, "image"), filepath.Join(d, n)); err != nil {
			t.Fatal(err)
		}
	}
	sparse, err := os.Create(filepath.Join(d, "work.ext4"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sparse.Truncate(1 << 30); err != nil { // 1 GiB, nothing written
		t.Fatal(err)
	}
	_ = sparse.Close()
	got, err := dirUsedMiB(d)
	if err != nil {
		t.Fatal(err)
	}
	if got < 4 || got > 6 {
		t.Fatalf("the folder holds %d MiB, want about 4 (one image, four names, a sparse 1 GiB disk)", got)
	}
	if _, err := dirUsedMiB(filepath.Join(d, "nothing")); err == nil {
		t.Fatal("a missing folder was measured")
	}
}

// Create is refused over the disk bound before anything is made, with the reason
// sandbox_disk_full; with room it passes this check.
func TestProviderAdmitDisk(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "image"), noise(t, 8<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	p := &Provider{cfg: Config{MaxDiskMiB: 20}, h: &host{base: d}}
	err := p.admitDisk(context.Background(), 16) // 8 + 16 > 20
	if !errors.Is(err, sandbox.ErrDiskFull) || sandbox.RefusalReason(err) != sandbox.ReasonDiskFull {
		t.Fatalf("over the bound: %v", err)
	}
	if err := p.admitDisk(context.Background(), 10); err != nil { // 8 + 10 <= 20
		t.Fatalf("under the bound: %v", err)
	}
}
