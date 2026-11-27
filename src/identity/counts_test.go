package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func openTestCounters(t *testing.T, dir string) *counters {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	c, err := openCounters(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.close() })
	return c
}

func set(t *testing.T, c *counters, key string, n uint32) {
	t.Helper()
	if err := c.move([]byte(key), n, func(uint32) error { return nil }); err != nil {
		t.Fatal(err)
	}
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// TestCounters: the log replays across opens, a legacy JSON file moves in and is removed,
// a torn tail is cut, a refused move writes nothing, and the file stays bounded.
func TestCounters(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, countsFile)
	legacy := `{"` + hex.EncodeToString([]byte("old")) + `":7}`
	if err := os.WriteFile(filepath.Join(dir, legacyCounts), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}

	c := openTestCounters(t, dir)
	if got := c.m[keyOf("old")]; got != 7 {
		t.Fatalf("legacy counter = %d, want 7", got)
	}
	if _, err := os.Stat(filepath.Join(dir, legacyCounts)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("legacy file still there: %v", err)
	}
	set(t, c, "a", 1)
	set(t, c, "a", 2)
	set(t, c, "a", 2) // same value: no record
	if got := fileSize(t, log); got != 3*countRec {
		t.Fatalf("log = %d bytes, want %d", got, 3*countRec)
	}
	refused := errors.New("refused")
	if err := c.move([]byte("a"), 9, func(uint32) error { return refused }); !errors.Is(err, refused) {
		t.Fatalf("move = %v, want refused", err)
	}
	_ = c.close()

	// A torn tail (a crash mid-write) is cut; the records before it hold.
	f, err := os.OpenFile(log, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	c = openTestCounters(t, dir)
	if c.m[keyOf("a")] != 2 || c.m[keyOf("old")] != 7 {
		t.Fatalf("after reopen: %v", c.m)
	}
	if got := fileSize(t, log); got != 2*countRec {
		t.Fatalf("log after cut = %d bytes, want %d", got, 2*countRec)
	}

	// Many moves of one key compact the file to one record per key.
	for n := uint32(3); n < 200; n++ {
		set(t, c, "a", n)
	}
	if got, limit := fileSize(t, log), int64((2*len(c.m)+65)*countRec); got > limit {
		t.Fatalf("log = %d bytes, want at most %d", got, limit)
	}
	_ = c.close()
	c = openTestCounters(t, dir)
	if c.m[keyOf("a")] != 199 || c.m[keyOf("old")] != 7 || len(c.m) != 2 {
		t.Fatalf("after compaction: %v", c.m)
	}
}

func keyOf(s string) [sha256.Size]byte { return sha256.Sum256([]byte(s)) }
