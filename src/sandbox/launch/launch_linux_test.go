package launch

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// The tests run the test binary twice over: as the wrapper, which is the session leader
// on a test terminal and runs the launcher, and as the program the launcher starts.
const (
	roleEnv    = "LAUNCH_TEST_ROLE"
	programEnv = "LAUNCH_TEST_PROGRAM"
	folderEnv  = "LAUNCH_TEST_DIR"
	proxyEnv   = "LAUNCH_TEST_PROXY"
	limit      = 20 * time.Second
)

func TestMain(m *testing.M) {
	role := os.Getenv(roleEnv)
	if role != "" {
		// A test process never outlives its test for long, whatever went wrong.
		time.AfterFunc(2*limit, func() { os.Exit(3) })
	}
	switch role {
	case "wrapper":
		// A wrapper started by a wrapper would start another, without end.
		if os.Getenv("LAUNCH_TEST_TTY") != "" {
			os.Exit(3)
		}
		wrapper()
		os.Exit(0)
	case "program":
		program(os.Getenv(programEnv), os.Getenv(folderEnv))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

type report struct {
	Code     int
	Error    string
	Warnings string
	Modes    bool // the terminal's modes are as before
	Leftover string
}

func wrapper() {
	dir := os.Getenv(folderEnv)
	before, err := unix.IoctlGetTermios(0, getTermios)
	if err != nil {
		panic(err)
	}
	var warn strings.Builder
	var hold *Hold
	var r report
	if proxy := os.Getenv(proxyEnv); proxy != "" {
		if hold, err = DialHold(proxy, "tok", 5*time.Second); err != nil {
			r.Error = err.Error()
		}
	}
	if r.Error == "" {
		r.Code, err = Run(Options{
			In: os.Stdin, Out: os.Stdout, Dir: dir, Warn: &warn, Hold: hold, Grace: 300 * time.Millisecond,
			Start: func(terminal string) ([]string, []string, error) {
				self, err := os.Executable()
				env := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, roleEnv+"=") })
				return []string{self}, append(env, roleEnv+"=program", "LAUNCH_TEST_TTY="+terminal), err
			},
		})
		if err != nil {
			r.Error = err.Error()
		}
	}
	r.Warnings = warn.String()
	after, err := unix.IoctlGetTermios(0, getTermios)
	r.Modes = err == nil && *after == *before
	// The next reader of the terminal: whatever is waiting for it now.
	if _, err := term.MakeRaw(0); err == nil {
		fds, buf := []unix.PollFd{{Fd: 0, Events: unix.POLLIN}}, make([]byte, 1<<10)
		for {
			if ready, _ := wait(fds, 300); !ready {
				break
			}
			n, _ := unix.Read(0, buf)
			if n <= 0 || len(r.Leftover) > 4<<10 {
				break
			}
			r.Leftover += string(buf[:n])
		}
	}
	b, _ := json.Marshal(r)
	_ = os.WriteFile(filepath.Join(dir, "report.tmp"), b, 0o600)
	_ = os.Rename(filepath.Join(dir, "report.tmp"), filepath.Join(dir, "report"))
}

// detached starts this binary again as mode, in a session of its own.
func detached(mode string) {
	cmd := exec.Command("/proc/self/exe") //nolint:noctx // ended by the launcher
	cmd.Env = append(os.Environ(), programEnv+"="+mode)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		panic(err)
	}
}

func put(dir, name, content string) {
	_ = os.WriteFile(filepath.Join(dir, name+".tmp"), []byte(content), 0o600)
	_ = os.Rename(filepath.Join(dir, name+".tmp"), filepath.Join(dir, name))
}

// onModes turns on everything R21 names.
const onModes = "\x1b[?1049h\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1006h\x1b[?1004h\x1b[?2004h\x1b[?2026h" +
	"\x1b[?1h\x1b=\x1b[>31u\x1b[3;9r\x1b(0\x0e\x1b[?25l"

func program(mode, dir string) {
	out := os.Stdout
	switch mode {
	case "exit":
		put(dir, "args", strings.Join(os.Args[1:], "\x00"))
		_, _ = fmt.Fprint(out, "hello")
		os.Exit(7)
	case "look":
		var bad []string
		sid, _ := unix.Getsid(0)
		if sid != os.Getpid() {
			bad = append(bad, "not the leader of a session")
		}
		tty := os.Getenv("LAUNCH_TEST_TTY")
		for fd := range 256 {
			to, err := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
			switch {
			case err != nil:
			case fd <= 2 && to != tty:
				bad = append(bad, fmt.Sprintf("%d is %s, not %s", fd, to, tty))
			case fd > 2 && (to == os.Getenv("LAUNCH_TEST_OUTER") || strings.HasSuffix(to, "/marker") || to == "/dev/ptmx"):
				bad = append(bad, fmt.Sprintf("%d is %s", fd, to))
			}
		}
		if f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0); err != nil {
			bad = append(bad, "no controlling terminal: "+err.Error())
		} else {
			_ = f.Close()
		}
		put(dir, "look", strings.Join(bad, "; "))
	case "flood":
		_, _ = fmt.Fprint(out, strings.Repeat("\x1b[5n", 100)+strings.Repeat("\x1b[6n\x1b[?25$p", 20))
	case "modes":
		_, _ = fmt.Fprint(out, onModes+"\x1b[5n")
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
	case "half-osc":
		_, _ = fmt.Fprint(out, "\x1b]0;a title that never ends")
	case "half-dcs":
		_, _ = fmt.Fprint(out, "\x1bPq#0;2;0;0;0")
	case "half-csi":
		_, _ = fmt.Fprint(out, "\x1b[?104")
	case "noread":
		if _, err := term.MakeRaw(0); err != nil {
			panic(err)
		}
		_, _ = fmt.Fprint(out, "ready")
		for !there(dir, "typed") {
			time.Sleep(10 * time.Millisecond)
		}
	case "orphan":
		detached("stubborn")
		detached("parent")
		for !there(dir, "pid-stubborn") || !there(dir, "pid-grandchild") {
			time.Sleep(10 * time.Millisecond)
		}
	case "parent": // leaves a grandchild behind, which is then reparented
		detached("grandchild")
	case "stubborn", "grandchild":
		signal.Ignore(syscall.SIGHUP, syscall.SIGTERM)
		put(dir, "pid-"+mode, strconv.Itoa(os.Getpid()))
		time.Sleep(limit)
	case "sleep":
		winch := make(chan os.Signal, 1)
		signal.Notify(winch, syscall.SIGWINCH)
		put(dir, "pid-sleep", strconv.Itoa(os.Getpid()))
		_, _ = fmt.Fprint(out, "\x1b[?1049h\x1b[?25lready")
		for end := time.After(limit); ; {
			select {
			case <-winch:
				w, h, _ := term.GetSize(0)
				_, _ = fmt.Fprintf(out, "size %dx%d.", w, h)
			case <-end:
				return
			}
		}
	}
}

func there(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

// screen is the test's terminal: enough of a parser to know what a program left on, and
// to answer queries, late, as input.
type screen struct {
	ptm     *os.File
	mu      sync.Mutex
	text    strings.Builder
	state   byte // 0 ground, 'e' escape, 'c' CSI, 's' a string (OSC, DCS), 't' escape in a string
	seq     []byte
	on      map[string]bool
	kitty   [2]int // the keyboard protocol of the main and the alternate screen
	replies chan string
}

func newScreen(ptm *os.File) *screen {
	s := &screen{ptm: ptm, on: map[string]bool{}, replies: make(chan string, 4096)}
	go func() {
		for r := range s.replies {
			time.Sleep(2 * time.Millisecond) // a terminal that answers late
			if _, err := s.ptm.WriteString(r); err != nil {
				return
			}
		}
	}()
	go func() {
		defer close(s.replies)
		buf := make([]byte, 4<<10)
		for {
			n, err := ptm.Read(buf)
			s.mu.Lock()
			for _, b := range buf[:n] {
				s.feed(b)
			}
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return s
}

func (s *screen) feed(b byte) {
	if b == 0x18 || b == 0x1a { // CAN, SUB
		s.state = 0
		return
	}
	switch s.state {
	case 0:
		switch b {
		case 0x1b:
			s.state, s.seq = 'e', s.seq[:0]
		case 0x0e:
			s.on["shift-out"] = true
		case 0x0f:
			delete(s.on, "shift-out")
		default:
			s.text.WriteByte(b)
		}
	case 'e':
		if len(s.seq) == 1 && s.seq[0] == '(' {
			s.on["graphics"], s.state = b == '0', 0
			return
		}
		s.state = 0
		switch b {
		case '[':
			s.state, s.seq = 'c', s.seq[:0]
		case ']', 'P', '_', '^', 'X':
			s.state = 's'
		case '(', ')':
			s.state, s.seq = 'e', append(s.seq, b)
		case '=':
			s.on["keypad"] = true
		case '>':
			delete(s.on, "keypad")
		}
	case 's':
		switch b {
		case 0x07:
			s.state = 0
		case 0x1b:
			s.state = 't'
		}
	case 't':
		if b == '\\' {
			s.state = 0
		} else {
			s.state = 's'
		}
	case 'c':
		if b == 0x1b {
			s.state, s.seq = 'e', s.seq[:0]
		} else if b >= 0x40 && b <= 0x7e {
			s.state = 0
			s.csi(string(s.seq), b)
		} else {
			s.seq = append(s.seq, b)
		}
	}
}

func (s *screen) csi(p string, final byte) {
	at := 0
	if s.on["?1049"] {
		at = 1
	}
	switch {
	case final == 'p' && strings.HasPrefix(p, "?") && strings.HasSuffix(p, "$"):
		s.replies <- "\x1b[" + strings.TrimSuffix(p, "$") + ";0$y"
	case final == 'n' && p == "5":
		s.replies <- "\x1b[0n"
	case final == 'n' && p == "6":
		s.replies <- "\x1b[1;1R"
	case (final == 'h' || final == 'l') && strings.HasPrefix(p, "?"):
		if final == 'h' {
			s.on[p] = true
		} else {
			delete(s.on, p)
		}
	case final == 'u' && strings.HasPrefix(p, ">"):
		s.kitty[at]++
	case final == 'u' && strings.HasPrefix(p, "<"):
		s.kitty[at] = max(s.kitty[at]-99, 0)
	case final == 'r':
		if p == "" {
			delete(s.on, "region")
		} else {
			s.on["region"] = true
		}
	}
}

// left is what is still on: nothing on a terminal given back as it was.
func (s *screen) left() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for k, v := range s.on {
		if v && k != "?25" && k != "?7" {
			out = append(out, k)
		}
	}
	if !s.on["?25"] {
		out = append(out, "cursor hidden")
	}
	if s.kitty != [2]int{} {
		out = append(out, fmt.Sprintf("keyboard %v", s.kitty))
	}
	slices.Sort(out)
	return out
}

func (s *screen) saw(text string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Contains(s.text.String(), text)
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(limit); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited in vain for %s", what)
		}
	}
}

type run struct {
	dir    string
	screen *screen
	ptm    *os.File
	cmd    *exec.Cmd
}

// start runs the wrapper with the program mode on a fresh test terminal.
func start(t *testing.T, mode string, env ...string) *run {
	t.Helper()
	dir := t.TempDir()
	ptm, pts, name, err := OpenPTY()
	if err != nil {
		t.Fatal(err)
	}
	// Nonblocking, so that Close closes it while the screen is reading.
	fd, err := unix.Dup(int(ptm.Fd()))
	if err == nil {
		err = unix.SetNonblock(fd, true)
	}
	_ = ptm.Close()
	if err != nil {
		t.Fatal(err)
	}
	unix.CloseOnExec(fd)
	ptm = os.NewFile(uintptr(fd), "ptm")
	t.Cleanup(func() { _ = ptm.Close() })
	defer func() { _ = pts.Close() }()
	_ = unix.IoctlSetWinsize(int(ptm.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 80})
	marker, err := os.Create(filepath.Join(dir, "marker"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = marker.Close() })
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := newScreen(ptm)
	s.mu.Lock()
	s.on["?25"], s.on["?7"] = true, true
	s.mu.Unlock()
	cmd := exec.CommandContext(t.Context(), self, "a $(touch x) `touch y` \"'\n")
	cmd.Env = append(os.Environ(), append(env, roleEnv+"=wrapper", programEnv+"="+mode, folderEnv+"="+dir, "LAUNCH_TEST_OUTER="+name)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = pts, pts, pts
	cmd.ExtraFiles = []*os.File{marker} // left open by the parent: the program must not get it
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = cmd.Process.Kill(), cmd.Wait() })
	return &run{dir: dir, screen: s, ptm: ptm, cmd: cmd}
}

func (r *run) report(t *testing.T) report {
	t.Helper()
	until(t, "the report", func() bool { return there(r.dir, "report") })
	b, err := os.ReadFile(filepath.Join(r.dir, "report"))
	if err != nil {
		t.Fatal(err)
	}
	var out report
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func (r *run) read(t *testing.T, name string) string {
	t.Helper()
	until(t, name, func() bool { return there(r.dir, name) })
	b, err := os.ReadFile(filepath.Join(r.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// clean checks that the terminal came back as it was and holds nothing for its next reader.
func (r *run) clean(t *testing.T, got report) {
	t.Helper()
	if got.Error != "" || got.Warnings != "" || !got.Modes || got.Leftover != "" {
		t.Errorf("report: %+v", got)
	}
	_ = r.cmd.Wait()
	if left := r.screen.left(); len(left) != 0 {
		t.Errorf("left on: %q", left)
	}
}

func pid(t *testing.T, s string) int {
	t.Helper()
	n, err := strconv.Atoi(s)
	if err != nil || n <= 1 {
		t.Fatalf("pid %q", s)
	}
	return n
}

func gone(n int) bool { return errors.Is(syscall.Kill(n, 0), syscall.ESRCH) }

func TestExitCodeAndTerminal(t *testing.T) {
	r := start(t, "exit")
	got := r.report(t)
	if got.Code != 7 {
		t.Errorf("code %d", got.Code)
	}
	r.clean(t, got)
	if !r.screen.saw("hello") {
		t.Error("the output did not arrive")
	}
}

func TestProgramHasItsOwnTerminal(t *testing.T) {
	r := start(t, "look")
	if bad := r.read(t, "look"); bad != "" {
		t.Error(bad)
	}
	r.clean(t, r.report(t))
}

// Many status queries answered late, sequences cut off in the middle, modes left on by a
// killed program: the terminal comes back clean and holds no answer.
func TestHostileOutput(t *testing.T) {
	for _, mode := range []string{"flood", "modes", "half-osc", "half-dcs", "half-csi"} {
		t.Run(mode, func(t *testing.T) {
			r := start(t, mode)
			got := r.report(t)
			want := 0
			if mode == "modes" {
				want = 128 + int(syscall.SIGKILL)
			}
			if got.Code != want {
				t.Errorf("code %d", got.Code)
			}
			r.clean(t, got)
		})
	}
}

// What is typed to a program that does not read never reaches the next reader.
func TestUnreadInput(t *testing.T) {
	r := start(t, "noread")
	until(t, "the program", func() bool { return r.screen.saw("ready") })
	if _, err := r.ptm.WriteString(strings.Repeat("echo never\n", 1500)); err != nil {
		t.Fatal(err)
	}
	put(r.dir, "typed", "")
	r.clean(t, r.report(t))
}

// Children that left the session, one of them reparented, and ignore the polite signals
// are gone when the launcher returns.
func TestDetachedChildren(t *testing.T) {
	r := start(t, "orphan")
	var pids []int
	for _, name := range []string{"pid-stubborn", "pid-grandchild"} {
		n := pid(t, r.read(t, name))
		t.Cleanup(func() {
			if !gone(n) {
				_ = syscall.Kill(n, syscall.SIGKILL)
			}
		})
		pids = append(pids, n)
	}
	got := r.report(t)
	for _, n := range pids {
		if !gone(n) {
			t.Errorf("process %d is left", n)
		}
	}
	r.clean(t, got)
}

func TestEndedBySignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT} {
		t.Run(sig.String(), func(t *testing.T) {
			r := start(t, "sleep")
			n := pid(t, r.read(t, "pid-sleep"))
			until(t, "the program", func() bool { return r.screen.saw("ready") })
			if err := r.cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			got := r.report(t)
			if !gone(n) {
				t.Error("the program is left")
			}
			r.clean(t, got)
		})
	}
}

func TestWindowSize(t *testing.T) {
	r := start(t, "sleep")
	until(t, "the program", func() bool { return r.screen.saw("ready") })
	if err := unix.IoctlSetWinsize(int(r.ptm.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 132}); err != nil {
		t.Fatal(err)
	}
	until(t, "the new size", func() bool { return r.screen.saw("size 132x40.") })
}

// The tab closes: the terminal is gone, and the program with it.
func TestTerminalClosed(t *testing.T) {
	r := start(t, "sleep")
	n := pid(t, r.read(t, "pid-sleep"))
	_ = r.ptm.Close()
	r.report(t)
	if !gone(n) {
		t.Error("the program is left")
	}
}

// A launcher that is killed reports nothing: the gate sees its hold end without "clear",
// and the program loses its terminal.
func TestLauncherKilled(t *testing.T) {
	proxy, after := fakeGate(t, "tok", "200 OK")
	r := start(t, "sleep", proxyEnv+"="+proxy)
	n := pid(t, r.read(t, "pid-sleep"))
	t.Cleanup(func() {
		if !gone(n) {
			_ = syscall.Kill(n, syscall.SIGKILL)
		}
	})
	if err := r.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-after:
		if got != "" {
			t.Errorf("the gate read %q", got)
		}
	case <-time.After(limit):
		t.Fatal("the hold did not end")
	}
	// SIGHUP from the closing pty ends it; a program that ignores that is left (R4).
	until(t, "the program to end", func() bool { return gone(n) || zombie(n) })
}

func zombie(n int) bool {
	f, err := os.Open("/proc/" + strconv.Itoa(n) + "/stat")
	if err != nil {
		return true
	}
	defer func() { _ = f.Close() }()
	b, _ := io.ReadAll(f)
	return strings.Contains(string(b), ") Z ")
}

// The hold reports "clear" once every process is gone; a refused hold starts nothing.
func TestHoldOfARun(t *testing.T) {
	proxy, after := fakeGate(t, "tok", "200 OK")
	r := start(t, "orphan", proxyEnv+"="+proxy)
	r.clean(t, r.report(t))
	if got := <-after; got != "clear\n" {
		t.Errorf("the gate read %q", got)
	}
	proxy, _ = fakeGate(t, "tok", "403 Forbidden")
	r = start(t, "exit", proxyEnv+"="+proxy)
	got := r.report(t)
	if got.Error == "" || there(r.dir, "args") {
		t.Errorf("refused hold: %+v", got)
	}
}
