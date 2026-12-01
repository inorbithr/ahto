//go:build linux

package firecracker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// stageMaxBytes caps a staged copy, so a path to a huge file cannot fill the host's
// disk before its sha256 is found wrong. Tests lower it.
var stageMaxBytes int64 = 8 << 30

// stageFile makes b usable by the provider. With a SHA256 it copies b into dir as name
// and checks the copy: the copy is made fresh (never an existing file), hashed as it is
// written, removed when its sha256 differs, and otherwise left root's with mode. Without
// one, b must already be a file only root can change (trustedPath) and is used in place.
// It returns the path to use. dir must be root's and writable by root alone.
func stageFile(dir, name string, b Binary, mode fs.FileMode) (string, error) {
	if b.SHA256 == "" {
		p, err := trustedPath(b.Path, false)
		if err != nil {
			return "", fmt.Errorf("%w; pass its sha256 to have the sandbox host stage a checked copy", err)
		}
		return p, nil
	}
	want, err := hex.DecodeString(strings.ToLower(b.SHA256))
	if err != nil || len(want) != sha256.Size {
		return "", fmt.Errorf("firecracker: %q is not a sha256 in hex", b.SHA256)
	}
	// O_NONBLOCK keeps a FIFO from blocking the open; the Fstat below refuses it.
	src, err := os.OpenFile(b.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", fmt.Errorf("firecracker: %w", err)
	}
	defer func() { _ = src.Close() }()
	st, err := src.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", fmt.Errorf("firecracker: %s is not a regular file", b.Path)
	}
	if st.Size() > stageMaxBytes {
		return "", fmt.Errorf("firecracker: %s is larger than the %d bytes the sandbox host stages", b.Path, stageMaxBytes)
	}
	dst := filepath.Join(dir, name)
	sum := sha256.New()
	// A file that grows while it is copied stops one byte past the cap: its sum is wrong.
	if err := writeNew(dst, io.TeeReader(io.LimitReader(src, stageMaxBytes+1), sum), mode); err != nil {
		return "", err
	}
	if !bytes.Equal(sum.Sum(nil), want) {
		_ = os.Remove(dst)
		return "", fmt.Errorf("firecracker: %s has sha256 %x, not %s", b.Path, sum.Sum(nil), strings.ToLower(b.SHA256))
	}
	return dst, nil
}

// writeNew makes dst, which must not exist yet (nor be a symlink), with what src gives
// and mode. On any error it removes what it made.
func writeNew(dst string, src io.Reader, mode fs.FileMode) error {
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("firecracker: %w", err)
	}
	_, err = io.Copy(out, src)
	if err == nil {
		err = out.Chmod(mode)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("firecracker: write %s: %w", dst, err)
	}
	return nil
}
