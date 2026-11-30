//go:build unix

package vsock

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// jailUID is the uid the cross-user tests run their jail as: nobody on Linux.
const jailUID = 65534

// otherGroup is a gid other than this process's own that it may give files to: any gid
// for root, otherwise a supplementary group. It skips the test when there is none.
func otherGroup(t *testing.T) int {
	t.Helper()
	if os.Geteuid() == 0 {
		return 4242
	}
	groups, _ := os.Getgroups()
	for _, g := range groups {
		if g != 0 && g != os.Getegid() {
			return g
		}
	}
	t.Skip("needs a supplementary group to give the sockets to")
	return 0
}

// layout makes dir with exactly mode (sticky bit included) and group gid (-1 keeps it).
func layout(t *testing.T, dir string, mode uint32, gid int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Lchown(dir, -1, gid); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chmod(dir, mode); err != nil {
		t.Fatal(err)
	}
}

// socketIs fails unless path is a socket with permission bits mode and group gid.
func socketIs(t *testing.T, path string, mode uint32, gid int) {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		t.Fatal(err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK || uint32(st.Mode)&0o7777 != mode || int(st.Gid) != gid { //nolint:unconvert // Stat_t.Mode is uint16 on macOS
		t.Fatalf("%s: mode %#o group %d, want a socket with mode %#o group %d", path, st.Mode, st.Gid, mode, gid)
	}
}

func TestDirectoryLayout(t *testing.T) {
	target := echo(t)
	own := os.Getegid()
	cases := []struct {
		name  string
		mode  uint32
		group bool // the directory has the other group and Config.Group names it
		want  string
	}{
		{"owner only", 0o700, false, ""},
		{"group may enter", 0o750, false, "gives its group access"},
		{"group may pass", 0o710, false, "gives its group access"},
		{"others may pass", 0o701, false, "gives others access"},
		{"others may read", 0o704, false, "gives others access"},
		{"group set, may enter", 0o750, true, ""},
		{"group set, jail layout", 0o1770, true, ""},
		{"group set, others may pass", 0o751, true, "gives others access"},
		{"group set, group writes", 0o770, true, "without the sticky bit"},
		{"group set, group shut out", 0o700, true, "does not let group"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{Ports: map[uint32]string{52: target}}
			gid, sockMode := own, uint32(0o600)
			if tc.group {
				gid, sockMode = otherGroup(t), 0o660
				cfg.Group = gid
			}
			dir := filepath.Join(shortDir(t), "s")
			layout(t, dir, tc.mode, gid)
			cfg.UDSPath = filepath.Join(dir, "v.sock")
			f, err := Start(t.Context(), cfg)
			if tc.want != "" {
				if err == nil {
					f.Close()
					t.Fatalf("Start succeeded, want an error with %q", tc.want)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("error %q, want %q", err, tc.want)
				}
				if entries, _ := os.ReadDir(dir); len(entries) != 0 {
					t.Fatalf("a refused start left files: %v", entries)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(f.Close)
			socketIs(t, f.Paths()[52], sockMode, gid)
			roundTrip(t, dialUnix(t, f.Paths()[52]), "hello")
		})
	}

	t.Run("group set, directory has another group", func(t *testing.T) {
		g := otherGroup(t)
		dir := filepath.Join(shortDir(t), "s")
		layout(t, dir, 0o750, own)
		_, err := Start(t.Context(), Config{UDSPath: filepath.Join(dir, "v.sock"), Ports: map[uint32]string{52: target}, Group: g})
		if err == nil || !strings.Contains(err.Error(), "has group") {
			t.Fatalf("Start: %v, want a refusal of the directory's group", err)
		}
	})
}

func TestChrootLayout(t *testing.T) {
	target := echo(t)
	g := otherGroup(t)
	ports := map[uint32]string{52: target}
	cases := []struct {
		name      string
		chrootGID int    // the chroot's group
		sub       string // the socket directory, relative to the chroot
		mode      uint32
		want      string
	}{
		{"jail layout", g, "vsock", 0o1770, ""},
		{"not directly in the chroot", g, "a/vsock", 0o1770, "not directly in the chroot"},
		{"chroot has another group", os.Getegid(), "vsock", 0o1770, "chroot"},
		{"group cannot write", g, "vsock", 0o750, "needs mode 01770"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := shortDir(t)
			layout(t, root, 0o750, tc.chrootGID)
			dir := filepath.Join(root, tc.sub)
			layout(t, dir, tc.mode, g)
			want := tc.want
			if want == "" && runtime.GOOS != "linux" {
				want = "only Linux has"
			}
			f, err := Start(t.Context(), Config{UDSPath: filepath.Join(dir, "v.sock"), Ports: ports, Group: g, Chroot: root})
			if want != "" {
				if err == nil {
					f.Close()
					t.Fatalf("Start succeeded, want an error with %q", want)
				}
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q, want %q", err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(f.Close)
			socketIs(t, f.Paths()[52], 0o660, g)
			roundTrip(t, dialUnix(t, f.Paths()[52]), "jailed")
		})
	}
}

// swapForDecoy renames dir away and puts a symlink to a decoy directory at its path, as a
// jail that owns the parent could. It returns where dir went and the decoy.
func swapForDecoy(t *testing.T, dir string) (moved, decoy string) {
	t.Helper()
	moved, decoy = dir+".moved", dir+".decoy"
	if err := os.Mkdir(decoy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(decoy, dir); err != nil {
		t.Fatal(err)
	}
	return moved, decoy
}

func TestCloseRemovesOnlyItsOwnSockets(t *testing.T) {
	dir := filepath.Join(shortDir(t), "s")
	layout(t, dir, 0o700, -1)
	f := start(t, t.Context(), Config{UDSPath: filepath.Join(dir, "v.sock"), Ports: map[uint32]string{52: echo(t)}})
	moved, decoy := swapForDecoy(t, dir)
	if err := os.WriteFile(filepath.Join(decoy, "v.sock_52"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	f.Close()
	if b, err := os.ReadFile(filepath.Join(decoy, "v.sock_52")); err != nil || string(b) != "keep" {
		t.Fatalf("Close reached through the symlink into the decoy: %q, %v", b, err)
	}
	if _, err := os.Lstat(filepath.Join(moved, "v.sock_52")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Close left its own socket: %v", err)
	}
}

func TestBindStaysInTheCheckedDirectory(t *testing.T) {
	dir := filepath.Join(shortDir(t), "s")
	layout(t, dir, 0o700, -1)
	var moved, decoy string
	testHookBeforeBind = func() {
		testHookBeforeBind = nil
		moved, decoy = swapForDecoy(t, dir)
	}
	t.Cleanup(func() { testHookBeforeBind = nil })

	f, err := Start(t.Context(), Config{UDSPath: filepath.Join(dir, "v.sock"), Ports: map[uint32]string{52: echo(t)}})
	if runtime.GOOS != "linux" {
		// Without /proc/self/fd the bind goes by name; the swap is seen and refused.
		if err == nil {
			f.Close()
			t.Fatal("Start succeeded after its directory was swapped")
		}
		if !strings.Contains(err.Error(), "replaced after the check") {
			t.Fatalf("error %q, want a refusal of the swapped directory", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	if entries, _ := os.ReadDir(decoy); len(entries) != 0 {
		t.Fatalf("the socket went into the decoy: %v", entries)
	}
	socketIs(t, filepath.Join(moved, "v.sock_52"), 0o600, os.Getegid())
	roundTrip(t, dialUnix(t, filepath.Join(moved, "v.sock_52")), "checked")
}

// TestJailUserConnects runs a child as another uid, as the jailer runs Firecracker: with
// the jail's gid it reaches the port, may create uds_path next to the forwarder's sockets
// and may not remove them; with any other gid it cannot connect. It needs root on Linux.
func TestJailUserConnects(t *testing.T) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		t.Skip("needs root on Linux to run a child as another user")
	}
	g := otherGroup(t)
	root := shortDir(t)
	layout(t, root, 0o750, g)
	if err := os.Lchown(root, jailUID, g); err != nil { // as the jailer leaves <chroot_dir>
		t.Fatal(err)
	}
	dir := filepath.Join(root, "vsock")
	layout(t, dir, 0o1770, g)
	f := start(t, t.Context(), Config{UDSPath: filepath.Join(dir, "v.sock"), Ports: map[uint32]string{52: echo(t)}, Group: g, Chroot: root})

	self := jailCopy(t)
	run := func(gid int) (string, error) {
		cmd := exec.CommandContext(t.Context(), self, "-test.run=^TestJailHelper$", "-test.v")
		cmd.Dir = "/"
		cmd.Env = append(os.Environ(), "VSOCK_JAIL_DIR="+dir)
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: jailUID, Gid: uint32(gid), Groups: []uint32{}}}
		out, err := cmd.CombinedOutput()
		t.Logf("child gid %d:\n%s", gid, out)
		return string(out), err
	}
	if _, err := run(g); err != nil {
		t.Fatalf("the jail's gid could not use the port: %v", err)
	}
	if out, err := run(jailUID); err == nil || !strings.Contains(out, "dial:") || !strings.Contains(out, "permission denied") {
		t.Fatalf("a child outside the jail's group: %v, want its dial refused", err)
	}
	roundTrip(t, dialUnix(t, f.Paths()[52]), "still mine")
}

// jailCopy copies this test binary to a directory the jail's uid may enter and run it from,
// because the build cache it runs from is often private to the user that built it.
func jailCopy(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self) //nolint:gosec // this test binary
	if err != nil {
		t.Fatal(err)
	}
	dir := shortDir(t)
	if err := os.Chmod(dir, 0o755); err != nil { //nolint:gosec // the jail's uid runs the copy
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "vsock.test")
	if err := os.WriteFile(bin, b, 0o755); err != nil { //nolint:gosec // as above
		t.Fatal(err)
	}
	return bin
}

// TestJailHelper is the child of TestJailUserConnects.
func TestJailHelper(t *testing.T) {
	dir := os.Getenv("VSOCK_JAIL_DIR")
	if dir == "" {
		t.Skip("runs only as the child of TestJailUserConnects")
	}
	port := filepath.Join(dir, "v.sock_52")
	c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(t.Context(), "unix", port)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	roundTrip(t, c, "from the jail")
	_ = c.Close()
	lis, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "v.sock"), Net: "unix"})
	if err != nil {
		t.Fatalf("Firecracker could not create uds_path: %v", err)
	}
	_ = lis.Close()
	if err := os.Remove(port); err == nil {
		t.Fatal("the jail removed the forwarder's socket")
	}
	if err := os.Rename(port, port+"x"); err == nil {
		t.Fatal("the jail renamed the forwarder's socket")
	}
}

// byPath makes the forwarder bind by the directory's path, as it does off Linux, and
// clears every hook when the test ends.
func byPath(t *testing.T) {
	t.Helper()
	testByPath = true
	t.Cleanup(func() {
		testByPath = false
		testHookBeforeBind, testHookAfterBind, testHookBeforeProbe = nil, nil, nil
	})
}

// TestChmodReachesOnlyTheBoundSocket swaps the directory away before the bind and back
// after it, with a symlink planted under the socket's name, as someone who can rename
// the directory and write in it could while the bind goes by path. The forwarder must
// refuse and leave the link's target alone.
func TestChmodReachesOnlyTheBoundSocket(t *testing.T) {
	g := otherGroup(t)
	byPath(t)
	base := shortDir(t)
	dir := filepath.Join(base, "s")
	layout(t, dir, 0o1770, g)
	victim := filepath.Join(base, "victim")
	if err := os.WriteFile(victim, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(victim, 0o644); err != nil {
		t.Fatal(err)
	}
	var moved string
	testHookBeforeBind = func() {
		testHookBeforeBind = nil
		moved, _ = swapForDecoy(t, dir)
	}
	testHookAfterBind = func() {
		testHookAfterBind = nil
		if err := os.Remove(dir); err != nil {
			t.Error(err)
		}
		if err := os.Rename(moved, dir); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(victim, filepath.Join(dir, "v.sock_52")); err != nil {
			t.Error(err)
		}
	}

	f, err := Start(t.Context(), Config{UDSPath: filepath.Join(dir, "v.sock"), Ports: map[uint32]string{52: echo(t)}, Group: g})
	if fi, serr := os.Stat(victim); serr != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("the link's target was changed: %v, %v", fi.Mode(), serr)
	}
	if err == nil {
		f.Close()
		t.Fatal("Start succeeded with a symlink under its socket's name")
	}
	if !strings.Contains(err.Error(), "not the socket just bound") {
		t.Fatalf("error %q, want a refusal of the planted link", err)
	}
}

// TestFailedCheckAfterBindRemovesTheSocket swaps the directory right after the bind. The
// check after it refuses, and the socket the bind made in the checked directory goes.
func TestFailedCheckAfterBindRemovesTheSocket(t *testing.T) {
	byPath(t)
	dir := filepath.Join(shortDir(t), "s")
	layout(t, dir, 0o700, -1)
	var moved, decoy string
	testHookAfterBind = func() {
		testHookAfterBind = nil
		moved, decoy = swapForDecoy(t, dir)
	}

	f, err := Start(t.Context(), Config{UDSPath: filepath.Join(dir, "v.sock"), Ports: map[uint32]string{52: echo(t)}})
	if err == nil {
		f.Close()
		t.Fatal("Start succeeded after its directory was swapped")
	}
	if !strings.Contains(err.Error(), "replaced after the check") {
		t.Fatalf("error %q, want a refusal of the swapped directory", err)
	}
	if _, err := os.Lstat(filepath.Join(moved, "v.sock_52")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the refused bind left its socket: %v", err)
	}
	if entries, _ := os.ReadDir(decoy); len(entries) != 0 {
		t.Fatalf("the decoy got files: %v", entries)
	}
}

// staleSocket leaves a socket file at path that nothing listens on.
func staleSocket(t *testing.T, path string) {
	t.Helper()
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	_ = l.Close()
}

// TestStaleProbeFollowsNoLink swaps a stale socket for a symlink to a live one after the
// check, before the probe connects. The probe must not reach the live socket, and the
// link must stay.
func TestStaleProbeFollowsNoLink(t *testing.T) {
	uds := filepath.Join(shortDir(t), "v.sock")
	staleSocket(t, uds+"_52")
	live := filepath.Join(shortDir(t), "live")
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", live)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lis.Close() })
	var reached atomic.Int32
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			reached.Add(1)
			_ = c.Close()
		}
	}()
	testHookBeforeProbe = func() {
		testHookBeforeProbe = nil
		_ = os.Remove(uds + "_52")
		if err := os.Symlink(live, uds+"_52"); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { testHookBeforeProbe = nil })

	f, err := Start(t.Context(), Config{UDSPath: uds, Ports: map[uint32]string{52: echo(t)}})
	time.Sleep(200 * time.Millisecond) // let an accept, if any, be counted
	if n := reached.Load(); n != 0 {
		t.Fatalf("the probe connected through the link to another socket (%d times)", n)
	}
	if err == nil {
		f.Close()
		t.Fatal("Start succeeded although its stale socket changed under it")
	}
	if fi, err := os.Lstat(uds + "_52"); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("the link was not left alone: %v", err)
	}
}

// TestStaleSocketOfAnotherUserIsKept: a socket of another user's under a port's name is
// refused, never probed or removed. It needs root to make one.
func TestStaleSocketOfAnotherUserIsKept(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to give a socket to another user")
	}
	uds := filepath.Join(shortDir(t), "v.sock")
	staleSocket(t, uds+"_52")
	if err := os.Lchown(uds+"_52", jailUID, -1); err != nil {
		t.Fatal(err)
	}
	f, err := Start(t.Context(), Config{UDSPath: uds, Ports: map[uint32]string{52: echo(t)}})
	if err == nil {
		f.Close()
		t.Fatal("Start replaced another user's socket")
	}
	if !strings.Contains(err.Error(), "belongs to another user") {
		t.Fatalf("error %q, want a refusal of another user's socket", err)
	}
	var st unix.Stat_t
	if err := unix.Lstat(uds+"_52", &st); err != nil || st.Uid != jailUID {
		t.Fatalf("another user's socket was not kept: %v", err)
	}
}

// TestChrootPathIsMeasuredWhereItIsUsed: a chroot whose host path is too long for a
// Unix socket still works, since the forwarder binds through /proc/self/fd and
// Firecracker connects inside the jail. A path too long inside the jail is refused.
func TestChrootPathIsMeasuredWhereItIsUsed(t *testing.T) {
	target := echo(t)
	g := otherGroup(t)
	root := filepath.Join(shortDir(t), strings.Repeat("r", 100))
	layout(t, root, 0o750, g)
	dir := filepath.Join(root, "vsock")
	layout(t, dir, 0o1770, g)
	ports := map[uint32]string{52: target}

	f, err := Start(t.Context(), Config{UDSPath: filepath.Join(dir, "v.sock"), Ports: ports, Group: g, Chroot: root})
	if runtime.GOOS != "linux" {
		if err == nil || !strings.Contains(err.Error(), "only Linux has") {
			t.Fatalf("Start: %v, want the refusal of Chroot off Linux", err)
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(f.Close)
		roundTrip(t, dialUnix(t, procFDPath(t, f, "v.sock_52")), "long chroot")
	}

	long := filepath.Join(dir, strings.Repeat("v", 110))
	if _, err := Start(t.Context(), Config{UDSPath: long, Ports: ports, Group: g, Chroot: root}); err == nil || !strings.Contains(err.Error(), "longer than") {
		t.Fatalf("Start: %v, want a refusal of the path inside the jail", err)
	}
}

// procFDPath reaches name in the forwarder's directory through the descriptor, for a
// directory whose own path is too long to connect by.
func procFDPath(t *testing.T, f *Forwarder, name string) string {
	t.Helper()
	if !f.byFD {
		t.Fatal("the forwarder does not hold its directory by descriptor")
	}
	return f.via + "/" + name
}
