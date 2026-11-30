//go:build unix

package guest

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
)

// agent serves s over in-memory connections and returns the host's client.
func agent(t *testing.T, s *Server) *wire.Client {
	t.Helper()
	return &wire.Client{Dial: func(context.Context) (net.Conn, error) {
		host, guest := net.Pipe()
		go s.Handle(guest)
		return host, nil
	}}
}

func tempDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir()) // macOS puts it below the /var link
	if err != nil {
		t.Fatal(err)
	}
	return d
}

type run struct {
	code           int
	stdout, stderr string
	events         []sandbox.Event
}

func execute(t *testing.T, c *wire.Client, ctx context.Context, req sandbox.ExecRequest) (run, error) {
	t.Helper()
	var r run
	var out, errb bytes.Buffer
	code, err := c.Exec(ctx, req, func(ev sandbox.Event) {
		r.events = append(r.events, ev)
		switch ev.Type {
		case sandbox.EventStdout:
			out.Write(ev.Data)
		case sandbox.EventStderr:
			errb.Write(ev.Data)
		}
	})
	r.code, r.stdout, r.stderr = code, out.String(), errb.String()
	return r, err
}

func TestPingAnswersTheVersion(t *testing.T) {
	if err := agent(t, &Server{}).Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestPutAndGetRoundTrip(t *testing.T) {
	dir := tempDir(t)
	c := agent(t, &Server{})
	ctx := context.Background()
	p := filepath.Join(dir, "a.txt")
	if err := c.Put(ctx, p, []byte("hello\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("stat = %v, %v; want mode 0640", st, err)
	}
	b, err := c.Get(ctx, p)
	if err != nil || string(b) != "hello\n" {
		t.Fatalf("get = %q, %v", b, err)
	}
	if err := c.Put(ctx, p, nil, 0o600); err != nil { // replaces, and empty is a file too
		t.Fatal(err)
	}
	if b, err := c.Get(ctx, p); err != nil || len(b) != 0 {
		t.Fatalf("get empty = %q, %v", b, err)
	}
	if _, err := c.Get(ctx, dir); err == nil {
		t.Fatal("get of a directory worked")
	}
	if err := c.Put(ctx, "relative", []byte("x"), 0o600); err == nil {
		t.Fatal("put of a relative path worked")
	}
}

// A command can plant a link in its own directory. The agent runs as root, so a copy
// must not follow the link to a place the command cannot reach itself. Before the
// step-by-step open, put wrote through the link and get read through it.
func TestCopyRefusesLinks(t *testing.T) {
	work, secret := tempDir(t), tempDir(t)
	if err := os.WriteFile(filepath.Join(secret, "key"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(work, "dir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(secret, "key"), filepath.Join(work, "file")); err != nil {
		t.Fatal(err)
	}
	c := agent(t, &Server{})
	ctx := context.Background()
	if err := c.Put(ctx, filepath.Join(work, "dir", "planted"), []byte("x"), 0o644); err == nil {
		t.Error("put through a linked directory worked")
	}
	if _, err := os.Stat(filepath.Join(secret, "planted")); err == nil {
		t.Error("put wrote through the link")
	}
	if b, err := c.Get(ctx, filepath.Join(work, "dir", "key")); err == nil {
		t.Errorf("get through a linked directory read %q", b)
	}
	if b, err := c.Get(ctx, filepath.Join(work, "file")); err == nil {
		t.Errorf("get of a link read %q", b)
	}
	// Put replaces a link with a file; it never writes to the link's target.
	if err := c.Put(ctx, filepath.Join(work, "file"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(secret, "key")); string(b) != "secret" {
		t.Errorf("the link's target became %q", b)
	}
}

func TestExecEnvIsExactlyTheRequest(t *testing.T) {
	c := agent(t, &Server{Dir: tempDir(t)})
	t.Setenv("AHTO_GUEST_LEAK", "1")
	env := []string{"PATH=/usr/bin:/bin", "ONLY=this"}
	r, err := execute(t, c, context.Background(), sandbox.ExecRequest{Argv: []string{"env"}, Env: env})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(r.stdout); strings.Join(got, " ") != strings.Join(env, " ") {
		t.Fatalf("env = %q, want %q", got, env)
	}
	if r.events[0].Type != sandbox.EventStart || r.events[0].PID == 0 || r.events[len(r.events)-1].Type != sandbox.EventExit {
		t.Fatalf("events = %+v", r.events)
	}
	// The agent's PATH is not the command's: with no PATH, a bare name is not found.
	if _, err := execute(t, c, context.Background(), sandbox.ExecRequest{Argv: []string{"env"}, Env: []string{}}); err == nil {
		t.Fatal("a bare name ran without a PATH")
	}
}

func TestExecStreamsAndExits(t *testing.T) {
	c := agent(t, &Server{Dir: tempDir(t)})
	r, err := execute(t, c, context.Background(), sandbox.ExecRequest{
		Argv: []string{"/bin/sh", "-c", "echo out; echo err >&2; pwd; exit 3"}, Env: []string{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.code != 3 || !strings.HasPrefix(r.stdout, "out\n") || r.stderr != "err\n" {
		t.Fatalf("run = %+v", r)
	}
	big, err := execute(t, c, context.Background(), sandbox.ExecRequest{
		Argv: []string{"/bin/sh", "-c", "head -c 200000 /dev/zero"}, Env: []string{},
	})
	if err != nil || big.code != 0 || len(big.stdout) != 200000 {
		t.Fatalf("big output: %d bytes, code %d, %v", len(big.stdout), big.code, err)
	}
}

func TestExecTimeoutKillsTheGroup(t *testing.T) {
	c := agent(t, &Server{Dir: tempDir(t)})
	start := time.Now()
	r, err := execute(t, c, context.Background(), sandbox.ExecRequest{
		Argv: []string{"/bin/sh", "-c", "sleep 30 & sleep 30"}, Env: []string{}, Timeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.code != 128+int(syscall.SIGKILL) || time.Since(start) > 10*time.Second {
		t.Fatalf("code %d after %v", r.code, time.Since(start))
	}
}

// A process the command leaves behind dies when the command ends.
func TestExecKillsStragglers(t *testing.T) {
	c := agent(t, &Server{Dir: tempDir(t)})
	r, err := execute(t, c, context.Background(), sandbox.ExecRequest{
		Argv: []string{"/bin/sh", "-c", "sleep 30 >/dev/null 2>&1 & echo $!"}, Env: []string{},
	})
	if err != nil || r.code != 0 {
		t.Fatalf("code %d, %v", r.code, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(r.stdout))
	if err != nil {
		t.Fatal(err)
	}
	waitGone(t, pid)
}

// The host going away ends the command.
func TestExecEndsWhenTheHostLeaves(t *testing.T) {
	c := agent(t, &Server{Dir: tempDir(t)})
	ctx, cancel := context.WithCancel(context.Background())
	pid := make(chan int, 1)
	go func() {
		_, _ = c.Exec(ctx, sandbox.ExecRequest{Argv: []string{"/bin/sh", "-c", "sleep 30"}, Env: []string{}},
			func(ev sandbox.Event) {
				if ev.Type == sandbox.EventStart {
					pid <- ev.PID
				}
			})
	}()
	p := <-pid
	cancel()
	waitGone(t, p)
}

// waitGone waits until pid is gone or a zombie. A killed straggler is reparented to the
// test's PID 1, and in a container that PID 1 may never reap it.
func waitGone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) || procState(pid) == "Z" {
			return
		}
	}
	t.Fatalf("process %d still runs (state %q)", pid, procState(pid))
}

// procState is the state letter in /proc/<pid>/stat, or "" where there is no /proc.
func procState(pid int) string {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return ""
	}
	s := string(b)
	if i := strings.LastIndexByte(s, ')'); i >= 0 && i+2 < len(s) {
		return s[i+2 : i+3]
	}
	return ""
}

// Power off answers first and then runs the hook, so the host learns the guest took it.
// An agent without a hook refuses the op.
func TestPowerOff(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := agent(t, &Server{}).PowerOff(ctx); err == nil {
		t.Fatal("an agent without a power off hook accepted")
	}
	called := make(chan struct{})
	if err := agent(t, &Server{PowerOff: func() { close(called) }}).PowerOff(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-called:
	case <-ctx.Done():
		t.Fatal("the hook never ran")
	}
}
