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
	"time"
)

// The provider runs as root and runs or boots what Config names. A path that a user
// can change, directly or through a directory or link on the way, would let that user
// run code as root, so trustedPath refuses it. Each refused case below was accepted
// before the check existed.
func TestTrustedPath(t *testing.T) {
	me := uint32(os.Getuid())
	d := privateTempDir(t)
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
}

// fakeProc makes a /proc under a temp dir (procRoot) for the jail check: the cgroup file
// lists pids, and each pid has an exe link and a status file.
type fakeProc struct {
	t      *testing.T
	cg     string
	fc     string // the Firecracker file inside the "chroot"
	jailer string
}

func newFakeProc(t *testing.T) *fakeProc {
	t.Helper()
	d := t.TempDir()
	old := procRoot
	procRoot = filepath.Join(d, "proc")
	t.Cleanup(func() { procRoot = old })
	f := &fakeProc{t: t, cg: filepath.Join(d, "cg"), fc: filepath.Join(d, "root-firecracker"), jailer: filepath.Join(d, "jailer")}
	for _, p := range []string{procRoot, f.cg} {
		mustMkdir(t, p, 0o755)
	}
	for _, p := range []string{f.fc, f.jailer} {
		if err := os.WriteFile(p, []byte(filepath.Base(p)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f *fakeProc) pids(pids ...int) {
	f.t.Helper()
	var b strings.Builder
	for _, p := range pids {
		b.WriteString(strconv.Itoa(p) + "\n")
	}
	if err := os.WriteFile(filepath.Join(f.cg, "cgroup.procs"), []byte(b.String()), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// set makes pid run exe with the given ids; groups is the Groups: line.
func (f *fakeProc) set(pid int, exe string, uid, gid int, groups string) {
	f.t.Helper()
	d := filepath.Join(procRoot, strconv.Itoa(pid))
	if err := os.MkdirAll(d, 0o755); err != nil {
		f.t.Fatal(err)
	}
	link := filepath.Join(d, "exe")
	_ = os.Remove(link)
	if err := os.Symlink(exe, link); err != nil {
		f.t.Fatal(err)
	}
	u, g := strconv.Itoa(uid), strconv.Itoa(gid)
	st := "Name:\tx\nUid:\t" + strings.Repeat(u+"\t", 3) + u + "\nGid:\t" + strings.Repeat(g+"\t", 3) + g + "\nGroups:\t" + groups + "\n"
	if err := os.WriteFile(filepath.Join(d, "status"), []byte(st), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func shortJailWait(t *testing.T) {
	t.Helper()
	old := jailWait
	jailWait = 300 * time.Millisecond
	t.Cleanup(func() { jailWait = old })
}

// The jailer forks the VMM and exits; for a moment the cgroup's one process is the jailer,
// root, still. The check keeps looking until it is the jail's Firecracker.
func TestJailPIDWaitsForTheVMM(t *testing.T) {
	f := newFakeProc(t)
	f.pids(77)
	f.set(77, f.jailer, 0, 0, "")
	go func() {
		time.Sleep(40 * time.Millisecond)
		f.set(77, f.jailer, 900000, 900000, "") // chrooted and setuid, not yet exec'd
		time.Sleep(40 * time.Millisecond)
		f.set(77, f.fc, 900000, 900000, "")
	}()
	pid, err := jailPID(context.Background(), f.cg, 900000, f.fc, f.jailer)
	if err != nil || pid != 77 {
		t.Fatalf("%d %v", pid, err)
	}
	// An empty group and a gid-only group list pass too.
	f.set(77, f.fc, 900000, 900000, "900000 ")
	if pid, err := jailPID(context.Background(), f.cg, 900000, f.fc, f.jailer); err != nil || pid != 77 {
		t.Fatalf("%d %v", pid, err)
	}
}

// A VMM that stays root is refused, and the message says what was seen.
func TestJailPIDRefusesARootVMM(t *testing.T) {
	f := newFakeProc(t)
	f.pids(77)
	f.set(77, f.fc, 0, 0, "")
	_, err := jailPID(context.Background(), f.cg, 900000, f.fc, f.jailer)
	if err == nil || !strings.Contains(err.Error(), "uids [0 0 0 0], not 900000") || !strings.Contains(err.Error(), f.fc) {
		t.Fatalf("a root VMM: %v", err)
	}
}

// Once the exe is Firecracker the refusal is at once, not at the deadline.
func TestJailPIDRefusesWrongGidOrGroupsAtOnce(t *testing.T) {
	for name, c := range map[string]struct {
		gid    int
		groups string
	}{"gid": {0, ""}, "other gid": {900001, ""}, "extra group": {900000, "900000 27"}, "root group": {900000, "0"}} {
		t.Run(name, func(t *testing.T) {
			f := newFakeProc(t)
			f.pids(77)
			f.set(77, f.fc, 900000, c.gid, c.groups)
			old := jailWait
			jailWait = time.Minute // a wait to the deadline would fail the test by its time
			defer func() { jailWait = old }()
			start := time.Now()
			_, err := jailPID(context.Background(), f.cg, 900000, f.fc, f.jailer)
			if err == nil || time.Since(start) > 2*time.Second {
				t.Fatalf("%v after %v", err, time.Since(start))
			}
		})
	}
}

func TestJailPIDRefusesTwoProcesses(t *testing.T) {
	f := newFakeProc(t)
	f.pids(77, 78)
	f.set(77, f.fc, 900000, 900000, "")
	f.set(78, f.fc, 900000, 900000, "")
	if _, err := jailPID(context.Background(), f.cg, 900000, f.fc, f.jailer); err == nil || !strings.Contains(err.Error(), "2 processes") {
		t.Fatalf("two processes: %v", err)
	}
}

// A process that stays the jailer, or an empty group, is refused at the deadline and the
// message names what was last seen; a ended context ends the wait too.
func TestJailPIDDeadline(t *testing.T) {
	shortJailWait(t)
	f := newFakeProc(t)
	f.pids(77)
	f.set(77, f.jailer, 900000, 900000, "")
	_, err := jailPID(context.Background(), f.cg, 900000, f.fc, f.jailer)
	if err == nil || !strings.Contains(err.Error(), "last seen: exe "+f.jailer) {
		t.Fatalf("a process that stays the jailer: %v", err)
	}
	f.pids()
	if _, err := jailPID(context.Background(), f.cg, 900000, f.fc, f.jailer); err == nil || !strings.Contains(err.Error(), "no process") {
		t.Fatalf("an empty group: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.pids(77)
	f.set(77, f.fc, 900000, 900000, "")
	if _, err := jailPID(ctx, f.cg, 900000, f.fc, f.jailer); err == nil {
		t.Fatal("an ended context passed the check")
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

// privateTempDir returns a test folder that only the test's user may use, whatever the
// umask made it, since the checks refuse a folder others may write.
func privateTempDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

// A process that is neither the jailer nor the jail's Firecracker is refused at once, not at
// the deadline; the jailer's own file still waits.
func TestJailPIDRefusesAnotherProgramAtOnce(t *testing.T) {
	f := newFakeProc(t)
	other := filepath.Join(t.TempDir(), "sh")
	mustWrite(t, other, 0o700)
	f.pids(77)
	f.set(77, other, 0, 0, "")
	old := jailWait
	jailWait = time.Minute
	defer func() { jailWait = old }()
	start := time.Now()
	_, err := jailPID(context.Background(), f.cg, 900000, f.fc, f.jailer)
	if err == nil || !strings.Contains(err.Error(), "neither the jailer") || time.Since(start) > 2*time.Second {
		t.Fatalf("%v after %v", err, time.Since(start))
	}
}
