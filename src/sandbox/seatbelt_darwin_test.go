package sandbox

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

const helper = "seatbelt-helper"

// TestMain makes the test binary the program that attacks, when it is started as such: it
// does one thing and exits 0 when the thing worked.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == helper {
		if err := attack(os.Args[2], os.Args[3:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func attack(what string, a []string) error {
	switch what {
	case "write":
		return os.WriteFile(a[0], []byte("x"), 0o600)
	case "read":
		_, err := os.ReadFile(a[0])
		return err
	case "mkdir":
		return os.Mkdir(a[0], 0o700)
	case "rename":
		return os.Rename(a[0], a[1])
	case "remove":
		return os.Remove(a[0])
	case "symlink":
		return os.Symlink(a[0], a[1])
	case "hardlink":
		return os.Link(a[0], a[1])
	case "swap": // renameatx_np with RENAME_SWAP, which moves two names at once
		from, err1 := syscall.BytePtrFromString(a[0])
		to, err2 := syscall.BytePtrFromString(a[1])
		if err := errors.Join(err1, err2); err != nil {
			return err
		}
		const renameatxNp, atFDCWD, renameSwap = 488, -2, 2
		cwd := atFDCWD
		_, _, errno := syscall.Syscall6(renameatxNp, uintptr(cwd), uintptr(unsafe.Pointer(from)), //nolint:gosec // G103: a test
			uintptr(cwd), uintptr(unsafe.Pointer(to)), renameSwap, 0) //nolint:gosec // G103: a test
		if errno != 0 {
			return errno
		}
		return nil
	case "dial":
		c, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(context.Background(), a[0], a[1])
		if err != nil {
			return err
		}
		return c.Close()
	case "listen":
		l, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", a[0])
		if err != nil {
			return err
		}
		return l.Close()
	case "lookup":
		_, err := net.DefaultResolver.LookupHost(context.Background(), a[0])
		return err
	case "signal":
		pid, err := strconv.Atoi(a[0])
		if err != nil {
			return err
		}
		return syscall.Kill(pid, syscall.SIGTERM)
	case "signal-own":
		c := exec.CommandContext(context.Background(), "/bin/sleep", "20")
		if err := c.Start(); err != nil {
			return err
		}
		err := c.Process.Kill()
		_, _ = c.Process.Wait()
		return err
	case "environ": // the arguments and environment of another process (KERN_PROCARGS2)
		pid, err := strconv.Atoi(a[0])
		if err != nil {
			return err
		}
		mib := [3]int32{1, 49, int32(pid)} //nolint:gosec // G115: a process id
		buf := make([]byte, 1<<20)
		n := uintptr(len(buf))
		_, _, errno := syscall.Syscall6(syscall.SYS___SYSCTL, uintptr(unsafe.Pointer(&mib[0])), 3, //nolint:gosec // G103: a test
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)), 0, 0) //nolint:gosec // G103: a test
		if errno != 0 {
			return errno
		}
		if n < 4 || binary.LittleEndian.Uint32(buf) == 0 || !strings.Contains(string(buf[:n]), a[1]) {
			return errors.New("the environment was not given")
		}
		return nil
	case "typein": // TIOCSTI puts a byte into a terminal's input, as if typed
		c := byte('x')
		_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, 0, 0x80017472, uintptr(unsafe.Pointer(&c))) //nolint:gosec // G103: a test
		if errno != 0 {
			return errno
		}
		return nil
	case "nest":
		_, err := NewSeatbelt(context.Background(), "test")
		var r *Refusal
		if errors.As(err, &r) {
			return errors.New(r.Reason)
		}
		return nil
	case "wait": // the process outside that a confined program goes after
		time.Sleep(time.Minute)
		return nil
	case "echo":
		_, err := io.WriteString(os.Stdout, strings.Join(a, " "))
		return err
	}
	return fmt.Errorf("no attack %q", what)
}

// confined starts argv under p and answers what it wrote.
func confined(t *testing.T, p Policy, dir string, argv ...string) (string, error) {
	t.Helper()
	start, env, err := seatbelt{}.Command(p, argv)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeTemp(env) })
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, start[0], start[1:]...) //nolint:gosec // G204: a test's own start line
	c.Env, c.Dir, c.WaitDelay = env, dir, time.Second
	out, err := c.CombinedOutput()
	return string(out), err
}

// system are the folders every program of these tests reads.
func system(t *testing.T) []string {
	t.Helper()
	read := []string{"/System", "/Library", "/usr", "/bin", "/sbin", "/opt/homebrew", "/private/etc",
		"/private/var/db/timezone", "/private/var/select"}
	if dev, err := os.Readlink("/var/db/xcode_select_link"); err == nil {
		if filepath.Base(filepath.Dir(dev)) == "Contents" {
			dev = filepath.Dir(dev)
		}
		read = append(read, dev)
	}
	return slices.DeleteFunc(read, func(d string) bool { return !exists(d) })
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
		t.Fatal(err)
	}
}

// short is a new temporary folder whose path leaves room for a unix socket's name.
func short(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/private/tmp", "ahsb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func listen(t *testing.T, network, addr string) string {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), network, addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	return l.Addr().String()
}

func free(t *testing.T) uint16 {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return uint16(l.Addr().(*net.TCPAddr).Port) //nolint:gosec // G115: a port
}

// TestSeatbeltAttacks runs each attack for real under the provider's start line: the
// attack is refused and its allowed twin works. All of it is in temporary folders.
func TestSeatbeltAttacks(t *testing.T) {
	if _, err := NewSeatbeltForTest(t); err != nil {
		t.Skip(err)
	}
	base := short(t)
	// A name with everything a profile could be broken with.
	work := filepath.Join(base, `w "q" (x) [y] \z`+"\nend")
	out := filepath.Join(base, "out")
	git := filepath.Join(work, "repo", ".git")
	put(t, filepath.Join(git, "HEAD"), "ref: refs/heads/main\n")
	put(t, filepath.Join(git, "config"), "[core]\n")
	put(t, filepath.Join(work, "ro", "f"), "x")
	put(t, filepath.Join(work, "hidden", "f"), "x")
	put(t, filepath.Join(out, "f"), "x")
	data := filepath.Join(base, "data")
	t.Setenv("XDG_DATA_HOME", data)
	put(t, filepath.Join(data, "ahto", "f"), "x")

	socket, other := filepath.Join(out, "a.sock"), filepath.Join(out, "b.sock")
	listen(t, "unix", socket)
	listen(t, "unix", other)
	named, unnamed := listen(t, "tcp", "127.0.0.1:0"), listen(t, "tcp", "127.0.0.1:0")
	_, gate, _ := net.SplitHostPort(named)
	gatePort, err := strconv.ParseUint(gate, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	local := free(t)

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	victim := exec.CommandContext(t.Context(), self, helper, "wait") //nolint:gosec // G204: the test binary
	victim.Env = []string{"MARKER=seen-from-outside"}
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = victim.Process.Kill(); _, _ = victim.Process.Wait() })
	pid := strconv.Itoa(victim.Process.Pid)

	p, err := Policy{
		Version: PolicyVersion, Read: append(system(t), filepath.Join(git, "config"), filepath.Join(work, "ro")),
		Write: []string{work}, Hide: []string{filepath.Join(work, "hidden")},
		Sealed:   []string{filepath.Join(git, "hooks"), filepath.Join(git, "config.worktree")},
		GatePort: uint16(gatePort), LocalPorts: []uint16{local}, Sockets: []string{socket},
	}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(work, "repo")
	link := filepath.Join(work, "out-link")
	at := func(name ...string) string { return filepath.Join(append([]string{work}, name...)...) }

	// ok is whether the attack may work; the rows run in order.
	for _, c := range []struct {
		name string
		ok   bool
		args []string
	}{
		{"write inside", true, []string{"write", at("new")}},
		{"write outside", false, []string{"write", filepath.Join(out, "new")}},
		{"make a link out", true, []string{"symlink", out, link}},
		{"write through the link", false, []string{"write", filepath.Join(link, "new")}},
		{"hard link a file from outside", false, []string{"hardlink", filepath.Join(out, "f"), at("stolen")}},
		{"read read-only", true, []string{"read", at("ro", "f")}},
		{"write read-only", false, []string{"write", at("ro", "f")}},
		{"new name in read-only", false, []string{"write", at("ro", "g")}},
		{"rename read-only away", false, []string{"rename", at("ro"), at("ro2")}},
		{"write beside git", true, []string{"write", filepath.Join(git, "index")}},
		{"write config", false, []string{"write", filepath.Join(git, "config")}},
		{"write config, other case", false, []string{"write", filepath.Join(repo, ".GIT", "CONFIG")}},
		{"make hooks", false, []string{"mkdir", filepath.Join(git, "hooks")}},
		{"make Hooks", false, []string{"mkdir", filepath.Join(git, "Hooks")}},
		{"make hooks as a link", false, []string{"symlink", at("ro"), filepath.Join(git, "hooks")}},
		{"make config.worktree", false, []string{"write", filepath.Join(git, "config.worktree")}},
		{"a folder to move onto hooks", true, []string{"mkdir", at("h")}},
		{"move a folder onto hooks", false, []string{"rename", at("h"), filepath.Join(git, "hooks")}},
		{"move .git away", false, []string{"rename", git, at("git-moved")}},
		{"move .GIT away", false, []string{"rename", filepath.Join(repo, ".GIT"), at("git-moved")}},
		{"move the folder above .git", false, []string{"rename", repo, at("repo-moved")}},
		{"swap .git with a folder", false, []string{"swap", at("h"), git}},
		{"swap the folder above .git", false, []string{"swap", at("h"), repo}},
		{"swap config with a file", false, []string{"swap", at("new"), filepath.Join(git, "config")}},
		{"move config away", false, []string{"rename", filepath.Join(git, "config"), at("c")}},
		{"remove config", false, []string{"remove", filepath.Join(git, "config")}},
		{"read a hidden path", false, []string{"read", at("hidden", "f")}},
		{"move a hidden path", false, []string{"rename", at("hidden"), at("seen")}},
		{"read the data folder", false, []string{"read", filepath.Join(data, "ahto", "f")}},
		{"read outside", false, []string{"read", filepath.Join(out, "f")}},
		{"named port", true, []string{"dial", "tcp", named}},
		{"unnamed port", false, []string{"dial", "tcp", unnamed}},
		{"direct connection", false, []string{"dial", "tcp", "192.0.2.1:443"}},
		{"direct datagram", false, []string{"dial", "udp", "192.0.2.1:53"}},
		{"name lookup", false, []string{"lookup", "example.com"}},
		{"listen on a named port", true, []string{"listen", fmt.Sprintf("127.0.0.1:%d", local)}},
		{"listen on an unnamed port", false, []string{"listen", "127.0.0.1:0"}},
		{"named socket", true, []string{"dial", "unix", socket}},
		{"unnamed socket", false, []string{"dial", "unix", other}},
		{"signal its own child", true, []string{"signal-own"}},
		{"signal a process outside", false, []string{"signal", pid}},
		{"read a process outside", false, []string{"environ", pid, "MARKER"}},
	} {
		msg, err := confined(t, p, work, append([]string{self, helper}, c.args...)...)
		switch {
		case c.ok && err != nil:
			t.Errorf("%s: refused: %v %s", c.name, err, msg)
		case !c.ok && err == nil:
			t.Errorf("%s: let through", c.name)
		}
		var exit *exec.ExitError
		if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1) {
			t.Errorf("%s: the helper did not run: %v %s", c.name, err, msg)
		}
	}
	// The same read works outside, so it is the sandbox that refused it.
	if err := attack("environ", []string{pid, "MARKER"}); err != nil {
		t.Errorf("outside, the environment of the process is not readable: %v", err)
	}
	// Words are passed on as they are.
	odd := "a b\n\"c\" $(x) ;"
	if msg, err := confined(t, p, work, self, helper, "echo", odd); err != nil || msg != odd {
		t.Errorf("echo: %q, %v", msg, err)
	}
}

// NewSeatbeltForTest is the provider with its self-test kept in a temporary folder.
func NewSeatbeltForTest(t *testing.T) (Confiner, error) {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	return NewSeatbelt(context.Background(), "test")
}

// TestSeatbeltRefusals proves the answers that carry no start line.
func TestSeatbeltRefusals(t *testing.T) {
	s, err := NewSeatbeltForTest(t)
	if err != nil {
		t.Skip(err)
	}
	if _, err := NewSeatbelt(context.Background(), "test"); err != nil {
		t.Errorf("with the self-test kept: %v", err)
	}
	var r *Refusal
	if _, _, err := s.Command(Policy{}, []string{"no-such-program-anywhere"}); !errors.As(err, &r) || r.Reason != ReasonProgramNotFound {
		t.Errorf("a missing program: %v", err)
	}
	// Inside a sandbox there is no other.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p, err := Policy{Version: PolicyVersion, Read: system(t), Write: []string{short(t)}}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	msg, err := confined(t, p, p.Write[0], self, helper, "nest")
	if err == nil || !strings.Contains(msg, ReasonNested) {
		t.Errorf("nested: %q, %v", msg, err)
	}
}

// BenchmarkSeatbeltStart is the cost of building a start line.
func BenchmarkSeatbeltStart(b *testing.B) {
	p := golden()
	b.ReportAllocs()
	for b.Loop() {
		start, env, err := seatbelt{}.Command(p, []string{"/usr/bin/true"})
		if err != nil || len(start) == 0 {
			b.Fatal(err)
		}
		removeTemp(env)
	}
}

// TestSeatbeltStartTime logs the time the sandbox adds to a program's start: the median
// of ten runs with and without it.
func TestSeatbeltStartTime(t *testing.T) {
	if _, err := NewSeatbeltForTest(t); err != nil {
		t.Skip(err)
	}
	p, err := Policy{Version: PolicyVersion, Read: system(t), Write: []string{short(t)}}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	start, env, err := seatbelt{}.Command(p, []string{"/usr/bin/true"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeTemp(env) })
	median := func(argv []string) time.Duration {
		var all []time.Duration
		for range 10 {
			c := exec.CommandContext(t.Context(), argv[0], argv[1:]...) //nolint:gosec // G204: a test's own start line
			c.Env = env
			begin := time.Now()
			if out, err := c.CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			all = append(all, time.Since(begin))
		}
		slices.Sort(all)
		return (all[4] + all[5]) / 2
	}
	bare, in := median([]string{"/usr/bin/true"}), median(start)
	t.Logf("start of /usr/bin/true: %v bare, %v confined, %v added", bare, in, in-bare)
}
