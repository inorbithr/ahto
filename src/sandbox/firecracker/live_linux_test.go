//go:build linux

package firecracker

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/internal/cgroup2"
	"github.com/inorbithr/ahto/src/sandbox"
)

// TestLive boots real microVMs. It runs only with AHTO_FIRECRACKER_LIVE=1, as root, on a
// Linux host with KVM, and AHTO_FIRECRACKER_IMAGE naming the directory that
// `mise run sandbox:image` wrote. Files there that are not root's are copied into a
// root-owned directory under /var/tmp first, and everything the test makes is removed again.
// It needs the network for its egress checks.
func TestLive(t *testing.T) {
	if os.Getenv("AHTO_FIRECRACKER_LIVE") != "1" {
		t.Skip("set AHTO_FIRECRACKER_LIVE=1 to boot real microVMs")
	}
	if os.Geteuid() != 0 {
		t.Fatal("the live test runs as root")
	}
	img := os.Getenv("AHTO_FIRECRACKER_IMAGE")
	if img == "" {
		t.Fatal("AHTO_FIRECRACKER_IMAGE names the directory with vmlinux, rootfs.ext4, firecracker and jailer")
	}
	// Short, since socket paths live under it, and not under /tmp, which is often a nodev
	// tmpfs.
	stage, err := os.MkdirTemp("/var/tmp", "fc-live-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stage) })
	files := map[string]string{}
	for name, mode := range map[string]os.FileMode{"vmlinux": 0o644, "rootfs.ext4": 0o644, "firecracker": 0o755, "jailer": 0o755} {
		files[name] = trustedCopy(t, filepath.Join(img, name), filepath.Join(stage, name), mode)
	}
	const parent = "ahto-sandbox-live"
	cfg := Config{
		Jailer: files["jailer"], Firecracker: files["firecracker"], Kernel: files["vmlinux"], Rootfs: files["rootfs.ext4"],
		BaseDir: filepath.Join(stage, "jails"), ParentCgroup: parent,
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
		_ = os.Remove(filepath.Join(cgroupRoot, parent))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// Boot time: several sandboxes one after another, each destroyed before the next.
	var boots []time.Duration
	for i := 0; i < 5; i++ {
		sb, err := p.Create(ctx, sandbox.Spec{})
		if err != nil {
			t.Fatalf("boot %d: %v", i, err)
		}
		boots = append(boots, sb.(*vm).bootTime)
		if err := sb.Destroy(ctx); err != nil {
			t.Fatalf("destroy %d: %v", i, err)
		}
	}
	slices.Sort(boots)
	t.Logf("boot (jailer start to agent hello) p50 %v, min %v, max %v over %d boots",
		boots[len(boots)/2], boots[0], boots[len(boots)-1], len(boots))

	sb, err := p.Create(ctx, sandbox.Spec{ID: "live-1", Egress: &sandbox.Egress{Hosts: []string{"github.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	v := sb.(*vm)
	env := sandbox.Env(nil, nil, "PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/ahto", "LANG=C.UTF-8")
	run := func(argv ...string) (int, string, string) {
		t.Helper()
		var out, errb bytes.Buffer
		code, err := sb.Exec(ctx, sandbox.ExecRequest{Argv: argv, Env: env, Dir: "/work", UID: GuestUser, GID: GuestUser,
			Timeout: time.Minute}, func(e sandbox.Event) {
			switch e.Type {
			case sandbox.EventStdout:
				out.Write(e.Data)
			case sandbox.EventStderr:
				errb.Write(e.Data)
			}
		})
		if err != nil {
			t.Fatalf("%v: %v", argv, err)
		}
		return code, strings.TrimSpace(out.String()), strings.TrimSpace(errb.String())
	}
	want0 := func(argv ...string) string {
		t.Helper()
		code, out, errs := run(argv...)
		if code != 0 {
			t.Fatalf("%v: exit %d: %s %s", argv, code, out, errs)
		}
		return out
	}

	t.Run("tools", func(t *testing.T) {
		if out := want0("git", "--version"); !strings.HasPrefix(out, "git version 2.") {
			t.Errorf("git: %q", out)
		}
		if out := want0("node", "--version"); !strings.HasPrefix(out, "v24.") {
			t.Errorf("node: %q", out)
		}
		if out := want0("id", "-u"); out != strconv.Itoa(GuestUser) {
			t.Errorf("uid %q", out)
		}
	})

	t.Run("the command user cannot become root", func(t *testing.T) {
		if code, out, errs := run("su", "-c", "id"); code == 0 || strings.Contains(out, "uid=0") {
			t.Errorf("su -c id: exit %d: %s %s", code, out, errs)
		}
		if _, out, _ := run("find", "/", "-xdev", "-type", "f", "-perm", "/6000"); out != "" {
			t.Errorf("set-id files in the image: %s", out)
		}
		for _, line := range strings.Split(want0("cat", "/proc/self/mounts"), "\n") {
			f := strings.Fields(line)
			if len(f) < 4 || !slices.Contains([]string{"/", "/work", "/tmp", "/home", "/run", "/dev/shm"}, f[1]) {
				continue
			}
			if !slices.Contains(strings.Split(f[3], ","), "nosuid") {
				t.Errorf("%s is mounted without nosuid: %s", f[1], f[3])
			}
		}
	})

	t.Run("locked npm set, when the image has one", func(t *testing.T) {
		if code, _, _ := run("test", "-e", "/usr/local/lib/ahto-npm/package-lock.json"); code != 0 {
			t.Skip("the image has no npm set")
		}
		if out := want0("claude", "--version"); !strings.Contains(out, "Claude Code") {
			t.Errorf("claude --version: %q", out)
		}
	})

	t.Run("env is exactly the request", func(t *testing.T) {
		got := strings.Split(want0("env", "-0"), "\x00")
		got = slices.DeleteFunc(got, func(s string) bool { return s == "" })
		want := sandbox.WithEnv(env, "HTTPS_PROXY="+v.proxy, "HTTP_PROXY="+v.proxy, "https_proxy="+v.proxy,
			"http_proxy="+v.proxy, "NO_PROXY=", "no_proxy=")
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("guest env %q, want %q", got, want)
		}
	})

	t.Run("a second sandbox sees nothing of the first", func(t *testing.T) {
		if err := sb.CopyIn(ctx, "/work/secret", []byte("one"), 0o600); err != nil {
			t.Fatal(err)
		}
		other, err := p.Create(ctx, sandbox.Spec{ID: "live-2"})
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := other.Destroy(ctx); err != nil {
				t.Errorf("destroy live-2: %v", err)
			}
		}()
		if _, err := other.CopyOut(ctx, "/work/secret"); err == nil {
			t.Error("the second sandbox read the first one's work")
		}
		o := other.(*vm)
		if o.j.uid == v.j.uid || o.j.cgroup == v.j.cgroup || o.j.dir == v.j.dir {
			t.Errorf("the sandboxes share a uid, cgroup or jail: %d %s %s", o.j.uid, o.j.cgroup, o.j.dir)
		}
		if mine, _ := os.Readlink("/proc/" + strconv.Itoa(v.pid) + "/ns/mnt"); mine != "" {
			if its, _ := os.Readlink("/proc/" + strconv.Itoa(o.pid) + "/ns/mnt"); its == mine {
				t.Error("the sandboxes share a mount namespace")
			}
		}
	})

	t.Run("copy", func(t *testing.T) {
		if err := sb.CopyIn(ctx, "/work/in.txt", []byte("hello sandbox\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		want0("sh", "-c", "tr a-z A-Z </work/in.txt >/work/out.txt")
		got, err := sb.CopyOut(ctx, "/work/out.txt")
		if err != nil || string(got) != "HELLO SANDBOX\n" {
			t.Fatalf("%q %v", got, err)
		}
		if _, err := sb.CopyOut(ctx, "/work/missing"); err == nil {
			t.Error("a missing file was copied out")
		}
	})

	t.Run("network", func(t *testing.T) {
		if out := want0("ls", "/sys/class/net"); out != "lo" {
			t.Errorf("the guest has network devices: %q", out)
		}
		// Without the proxy there is no route out.
		code, out, errs := run("node", "-e",
			`require("net").connect(443,"github.com").on("connect",()=>process.exit(0)).on("error",e=>{console.log(e.code);process.exit(3)})`)
		if code == 0 {
			t.Errorf("a direct connection got out: %s %s", out, errs)
		}
		// Through the gate: the allowed host passes, any other is refused.
		if code, out, errs := run("git", "ls-remote", "https://github.com/git/git.git", "HEAD"); code != 0 || !strings.HasSuffix(out, "HEAD") {
			t.Errorf("the allowed host: exit %d: %s %s", code, out, errs)
		}
		if code, out, errs := run("git", "ls-remote", "https://gitlab.com/gitlab-org/gitlab.git", "HEAD"); code == 0 {
			t.Errorf("a denied host passed: %s %s", out, errs)
		}
	})

	t.Run("detached child dies with its command", func(t *testing.T) {
		pid := want0("sh", "-c", "setsid sleep 300 </dev/null >/dev/null 2>&1 & echo $!")
		for i := 0; ; i++ {
			if code, _, _ := run("kill", "-0", pid); code != 0 {
				break
			}
			if i == 50 {
				t.Fatalf("pid %s outlived its command", pid)
			}
			time.Sleep(20 * time.Millisecond)
		}
	})

	t.Run("host side", func(t *testing.T) {
		status, err := os.ReadFile("/proc/" + strconv.Itoa(v.pid) + "/status")
		if err != nil {
			t.Fatal(err)
		}
		uid := strconv.Itoa(v.j.uid)
		for _, w := range []string{"Uid:\t" + uid + "\t" + uid + "\t" + uid + "\t" + uid, "Gid:\t" + uid, "Seccomp:\t2", "NoNewPrivs:\t1"} {
			if !strings.Contains(string(status), w) {
				t.Errorf("firecracker's status lacks %q", w)
			}
		}
		for _, ns := range []string{"net", "pid", "mnt", "ipc", "uts"} {
			mine, _ := os.Readlink("/proc/self/ns/" + ns)
			its, err := os.Readlink("/proc/" + strconv.Itoa(v.pid) + "/ns/" + ns)
			if err != nil || its == mine {
				t.Errorf("firecracker shares the host's %s namespace (%s, %v)", ns, its, err)
			}
		}
		if pids, err := cgroupPIDs(v.j.cgroup); err != nil || !slices.Equal(pids, []int{v.pid}) {
			t.Errorf("the jail's cgroup holds %v (%v), want only %d", pids, err, v.pid)
		}
	})

	t.Run("stop and destroy leave nothing", func(t *testing.T) {
		stopCtx, stopCancel := context.WithTimeout(ctx, 10*time.Second)
		defer stopCancel()
		start := time.Now()
		if err := sb.Stop(stopCtx); err != nil {
			t.Fatal(err)
		}
		t.Logf("stop took %v", time.Since(start))
		if busy, err := cgroup2.Populated(v.j.cgroup); err != nil || busy {
			t.Fatalf("after Stop the cgroup still runs: %v %v", busy, err)
		}
		if err := sb.Destroy(ctx); err != nil {
			t.Fatal(err)
		}
		for _, d := range []string{v.j.cgroup, v.j.dir} {
			if _, err := os.Lstat(d); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s is left: %v", d, err)
			}
		}
		if err := sb.Destroy(ctx); err != nil {
			t.Errorf("a second destroy: %v", err)
		}
		left, _ := os.ReadDir(p.h.jails)
		if len(left) != 0 {
			t.Errorf("jails left: %v", left)
		}
		cg, _ := os.ReadDir(filepath.Join(cgroupRoot, parent))
		for _, e := range cg {
			if e.IsDir() {
				t.Errorf("cgroup left: %s", e.Name())
			}
		}
	})
}

// trustedCopy returns src when the provider would accept it, else a root-owned copy at
// dst with mode.
func trustedCopy(t *testing.T, src, dst string, mode os.FileMode) string {
	t.Helper()
	if real, err := trustedPath(src, false); err == nil {
		return real
	}
	in, err := os.Open(src)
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
