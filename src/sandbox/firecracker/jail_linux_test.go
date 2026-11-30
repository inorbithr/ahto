//go:build linux

package firecracker

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// The provider runs as root and runs or boots what Config names. A path that a user
// can change, directly or through a directory or link on the way, would let that user
// run code as root, so trustedPath refuses it. Each refused case below was accepted
// before the check existed.
func TestTrustedPath(t *testing.T) {
	me := uint32(os.Getuid())
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil { // whatever the umask made it
		t.Fatal(err)
	}
	ok := filepath.Join(d, "ok")
	mustMkdir(t, ok, 0o755)
	bin := filepath.Join(ok, "firecracker")
	mustWrite(t, bin, 0o755)

	check := func(name, p string, dir, want bool) {
		t.Helper()
		got, err := trustedPathFor(p, dir, me)
		if want && err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
		if !want && err == nil {
			t.Errorf("%s: accepted %s", name, got)
		}
	}
	check("good file", bin, false, true)
	check("good dir", ok, true, true)
	check("file as dir", bin, true, false)
	check("dir as file", ok, false, false)

	// A directory others may write: anyone could swap the binary.
	open := filepath.Join(d, "open")
	mustMkdir(t, open, 0o777)
	mustWrite(t, filepath.Join(open, "firecracker"), 0o755)
	check("in a writable dir", filepath.Join(open, "firecracker"), false, false)
	check("writable dir as base", open, true, false)

	// A file others may write.
	loose := filepath.Join(ok, "loose")
	mustWrite(t, loose, 0o755)
	if err := os.Chmod(loose, 0o757); err != nil {
		t.Fatal(err)
	}
	check("writable file", loose, false, false)

	// A link from a good place into a writable one: the link resolves, and the place it
	// leads to is what counts.
	link := filepath.Join(ok, "link")
	if err := os.Symlink(filepath.Join(open, "firecracker"), link); err != nil {
		t.Fatal(err)
	}
	check("link into a writable dir", link, false, false)
	good := filepath.Join(ok, "good-link")
	if err := os.Symlink(bin, good); err != nil {
		t.Fatal(err)
	}
	if got, err := trustedPathFor(good, false, me); err != nil || got != mustReal(t, bin) {
		t.Errorf("link to a good file: %q %v", got, err)
	}

	// A sticky directory others may write, like /tmp, is fine on the way but not as the
	// target.
	sticky := filepath.Join(d, "sticky")
	mustMkdir(t, sticky, 0o777|os.ModeSticky)
	mustWrite(t, filepath.Join(sticky, "firecracker"), 0o755)
	check("under a sticky dir", filepath.Join(sticky, "firecracker"), false, true)
	check("sticky dir as base", sticky, true, false)

	// Root accepts only root's files.
	if os.Geteuid() == 0 {
		mine := filepath.Join(ok, "users")
		mustWrite(t, mine, 0o755)
		if err := os.Chown(mine, 12345, 12345); err != nil {
			t.Fatal(err)
		}
		if _, err := trustedPath(mine, false); err == nil {
			t.Error("a user's file: accepted")
		}
	}
}

// The jailer leaves Firecracker in the network namespace it starts in. Started from the
// host's, a VMM the guest took over could reach the host's sockets and networks. This
// test failed before the jailer got namespaces of its own.
func TestJailerCommand(t *testing.T) {
	p := &Provider{cfg: Config{ParentCgroup: "ahto-sandbox"},
		h: &host{jailer: "/opt/fc/jailer", firecracker: "/opt/fc/firecracker", base: "/srv/jails"}}
	j := jail{id: "sb-1", uid: 900003, workMiB: 64, machine: machine{VCPU: 2, MemMiB: 256}}
	cmd := p.jailerCmd(context.Background(), j)
	want := uintptr(syscall.CLONE_NEWNET | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS)
	if cmd.SysProcAttr == nil || cmd.SysProcAttr.Cloneflags&want != want {
		t.Fatalf("the jailer does not get its own network, IPC and UTS namespaces: %+v", cmd.SysProcAttr)
	}
	if cmd.Env == nil || len(cmd.Env) != 0 {
		t.Fatalf("the jailer inherits an environment: %v", cmd.Env)
	}
	args := strings.Join(cmd.Args, " ")
	for _, w := range []string{
		"--id sb-1", "--exec-file /opt/fc/firecracker", "--uid 900003 --gid 900003",
		"--chroot-base-dir /srv/jails", "--cgroup-version 2", "--parent-cgroup ahto-sandbox",
		"--cgroup memory.max=" + strconv.Itoa(384<<20), "--cgroup cpu.max=200000 100000",
		"--cgroup pids.max=64", "--resource-limit fsize=" + strconv.Itoa(64<<20), "--new-pid-ns",
		"-- --api-sock /run/firecracker.socket",
	} {
		if !strings.Contains(args, w) {
			t.Errorf("args lack %q: %s", w, args)
		}
	}
	if cmd.Path != "/opt/fc/jailer" {
		t.Errorf("path %s", cmd.Path)
	}
}

func TestCgroupFiles(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "cgroup.procs"), []byte("12\n34\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pids, err := cgroupPIDs(d); err != nil || !slices.Equal(pids, []int{12, 34}) {
		t.Fatalf("%v %v", pids, err)
	}
	if _, err := jailPID(d, 0); err == nil {
		t.Fatal("two processes accepted")
	}
	if err := os.WriteFile(filepath.Join(d, "cgroup.procs"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if pid, err := jailPID(d, os.Getuid()); err != nil || pid != os.Getpid() {
		t.Fatalf("%d %v", pid, err)
	}
	if _, err := jailPID(d, os.Getuid()+1); err == nil {
		t.Fatal("a process of another uid accepted")
	}
	for _, c := range []struct {
		events string
		want   bool
	}{{"populated 1\nfrozen 0\n", true}, {"populated 0\nfrozen 0\n", false}} {
		if err := os.WriteFile(filepath.Join(d, "cgroup.events"), []byte(c.events), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := populated(d); err != nil || got != c.want {
			t.Fatalf("%q: %v %v", c.events, got, err)
		}
	}
	if got, err := populated(filepath.Join(d, "gone")); err != nil || got {
		t.Fatalf("a gone cgroup: %v %v", got, err)
	}
	if err := killCgroup(context.Background(), filepath.Join(d, "gone")); err != nil {
		t.Fatalf("killing a gone cgroup: %v", err)
	}
}

func TestPlaceImageCopies(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "src")
	if err := os.WriteFile(src, []byte("kernel"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(d, "dst")
	if err := placeImage(src, dst); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(dst)
	if err != nil || string(b) != "kernel" {
		t.Fatalf("%q %v", b, err)
	}
	if os.Geteuid() != 0 { // a user's file is copied, never linked
		if st, _ := os.Stat(dst); st.Mode().Perm() != 0o444 || os.SameFile(st, mustStat(t, src)) {
			t.Fatalf("mode %v, same file %v", st.Mode(), os.SameFile(st, mustStat(t, src)))
		}
	}
	if err := placeImage(src, dst); err == nil {
		t.Fatal("an existing target was overwritten")
	}
}

func mustMkdir(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.Mkdir(p, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func mustWrite(t *testing.T, p string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
}

func mustReal(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mustStat(t *testing.T, p string) os.FileInfo {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// Jails on a nodev file system boot as far as InstanceStart, where Firecracker cannot
// open /dev/kvm. New refuses such a BaseDir up front.
func TestDevicesAllowed(t *testing.T) {
	if err := devicesAllowed("/proc"); err == nil { // proc is always mounted nodev
		t.Error("a nodev file system accepted")
	}
	if err := devicesAllowed("/"); err != nil {
		t.Logf("the root file system is nodev here: %v", err)
	}
}
