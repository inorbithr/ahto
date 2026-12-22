//go:build unix

package identity

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// trustDir is a folder only this user can write, as ReadTrustFile wants it.
func trustDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "keys")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

// A FIFO is refused at once: without O_NONBLOCK the open waits for a writer that never comes.
func TestReadTrustFileRefusesAFIFO(t *testing.T) {
	path := filepath.Join(trustDir(t), "keys")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := ReadTrustFile(path)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("a FIFO: %v, want not a regular file", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a FIFO blocks")
	}
}

// A file at the cap is read whole; one byte more is refused, never cut to the cap.
func TestReadTrustFileSize(t *testing.T) {
	path := filepath.Join(trustDir(t), "keys")
	full := bytes.Repeat([]byte("k"), maxTrustFile)
	if err := os.WriteFile(path, full, 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadTrustFile(path); err != nil || !bytes.Equal(b, full) {
		t.Fatalf("a file at the cap: %d bytes, %v", len(b), err)
	}
	if err := os.WriteFile(path, append(full, 'k'), 0o600); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadTrustFile(path); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("a file over the cap: %d bytes, %v, want a refusal", len(b), err)
	}
}

// The folder's owner can swap the file, so it must be the user or root.
func TestCheckTrustDirOwner(t *testing.T) {
	dir := trustDir(t)
	stat := func(path string, uid uint32) os.FileInfo {
		t.Helper()
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		fi.Sys().(*syscall.Stat_t).Uid = uid
		return fi
	}
	const me, other = 1000, 1001
	for _, c := range []struct {
		name string
		uid  uint32
		want string
	}{
		{"mine", me, ""},
		{"root's", 0, ""},
		{"another user's", other, "belongs to another user"},
	} {
		err := checkTrustDir(dir, stat(dir, c.uid), me)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("a folder that is %s: %v, want %q", c.name, err, c.want)
		}
	}
	if err := os.Chmod(dir, 0o770); err != nil { //nolint:gosec // the loose mode is the case
		t.Fatal(err)
	}
	if err := checkTrustDir(dir, stat(dir, me), me); err == nil || !strings.Contains(err.Error(), "written by others") {
		t.Errorf("a folder others can write: %v", err)
	}
}
