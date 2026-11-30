//go:build linux

package fctest

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Image is a staged image: root-owned copies of the files a jailer starts, in Dir.
type Image struct {
	Dir, Jailer, Firecracker, Kernel, Rootfs string
}

// Stage skips t unless AHTO_FIRECRACKER_LIVE=1. Then it needs root and
// AHTO_FIRECRACKER_IMAGE naming the image directory, and copies vmlinux, rootfs.ext4,
// firecracker and jailer into a fresh root-owned directory under /var/tmp, which the
// provider trusts whoever owns the image. The directory is short, since socket paths live
// under it, and not under /tmp, which is often a nodev tmpfs. It is removed when t ends.
func Stage(t testing.TB) Image {
	t.Helper()
	if os.Getenv("AHTO_FIRECRACKER_LIVE") != "1" {
		t.Skip("set AHTO_FIRECRACKER_LIVE=1 to boot real microVMs")
	}
	if os.Geteuid() != 0 {
		t.Fatal("the live test runs as root")
	}
	src := os.Getenv("AHTO_FIRECRACKER_IMAGE")
	if src == "" {
		t.Fatal("AHTO_FIRECRACKER_IMAGE names the directory with vmlinux, rootfs.ext4, firecracker and jailer")
	}
	dir, err := os.MkdirTemp("/var/tmp", "fc-live-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	img, err := os.OpenRoot(src)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = img.Close() }()
	cp := func(name string, mode os.FileMode) string {
		dst := filepath.Join(dir, name)
		in, err := img.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = in.Close() }()
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(out, in); err != nil {
			t.Fatal(err)
		}
		if err := out.Close(); err != nil {
			t.Fatal(err)
		}
		return dst
	}
	return Image{
		Dir: dir, Jailer: cp("jailer", 0o755), Firecracker: cp("firecracker", 0o755),
		Kernel: cp("vmlinux", 0o644), Rootfs: cp("rootfs.ext4", 0o644),
	}
}
