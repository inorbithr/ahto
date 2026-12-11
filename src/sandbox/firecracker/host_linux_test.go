package firecracker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
	"github.com/inorbithr/ahto/src/testwait"
)

// These tests run the sandbox host on a fake backend, as an ordinary user: the socket,
// peer, request and stop checks need no root. live_host_linux_test.go runs the real one.

// fakeBackend makes fakeBoxes.
type fakeBackend struct {
	mu     sync.Mutex
	boxes  []*fakeBox
	closed bool
	// hang, when set, makes close wait for it to be closed: a host that cannot stop.
	hang  chan struct{}
	kills atomic.Int32 // calls of killAll
	kerr  error        // what killAll returns
}

// killAll is what the host asks of a backend when its stop ran out of time.
func (b *fakeBackend) killAll() error { b.kills.Add(1); return b.kerr }

func (b *fakeBackend) create(_ context.Context, spec sandbox.Spec, relay relayFunc) (hosted, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, errors.New("fake: closed")
	}
	if spec.ID == "full" { // what provider.create returns when reserve refuses over the cap
		return nil, shownError{&sandbox.FullError{Msg: "firecracker: the host is full: 3 sandboxes use 1920 of 2048 MiB (--parent-memory-mib of `ahto sandbox host`)"}}
	}
	if spec.ID == "diskfull" { // what provider.create returns over the disk bound
		return nil, shownError{&sandbox.FullError{Disk: true, Msg: "firecracker: the host's disk is full: its folder holds 8190 of 8192 MiB, and this sandbox's work disk may add 1024 MiB (--max-disk-mib of `ahto sandbox host`)"}}
	}
	if spec.ID == "broken" {
		return nil, errors.New("jailer: exit status 1: " + brokenDetail)
	}
	x := &fakeBox{id: spec.ID, relay: relay}
	if x.id == "" {
		x.id = fmt.Sprintf("fake-%d", len(b.boxes))
	}
	b.boxes = append(b.boxes, x)
	return x, nil
}

func (b *fakeBackend) close() error {
	b.mu.Lock()
	hang := b.hang
	b.mu.Unlock()
	if hang != nil {
		<-hang
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

// state returns how many boxes were made, how many are not destroyed, and whether the
// backend was closed.
func (b *fakeBackend) state() (made, live int, closed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, x := range b.boxes {
		if x.destroys.Load() == 0 {
			live++
		}
	}
	return len(b.boxes), live, b.closed
}

// brokenDetail is what the fake backend's error for sandbox "broken" tells: a host path
// and a log line, as a jailer's or Firecracker's would.
const brokenDetail = "/srv/host-only/jail/broken/root/firecracker.log: Error parsing JSON"

// fakeBox is a sandbox whose agent answers exec with the command line it was given.
type fakeBox struct {
	id              string
	relay           relayFunc
	stops, destroys atomic.Int32
}

func (x *fakeBox) ID() string { return x.id }

func (x *fakeBox) dialAgent(context.Context) (net.Conn, error) {
	host, guest := net.Pipe()
	go func() {
		defer func() { _ = guest.Close() }()
		var req wire.Request
		if wire.Read(wire.NewReader(guest), &req) != nil {
			return
		}
		if req.Op != wire.OpExec {
			_ = wire.Write(guest, wire.Event{Seq: 1, Type: wire.EvError, Msg: "fake: only exec"})
			return
		}
		out := strings.Join(req.Argv, " ")
		for _, e := range req.Env {
			if strings.HasPrefix(e, "HTTPS_PROXY=") {
				out += " +proxy"
			}
		}
		for _, ev := range []wire.Event{{Seq: 1, Type: wire.EvStart, PID: 1}, {Seq: 2, Type: wire.EvStdout, Data: []byte(out)}, {Seq: 3, Type: wire.EvExit, Code: 3}} {
			if wire.Write(guest, ev) != nil {
				return
			}
		}
	}()
	return host, nil
}

func (x *fakeBox) Stop(context.Context) error    { x.stops.Add(1); return nil }
func (x *fakeBox) Destroy(context.Context) error { x.destroys.Add(1); return nil }

// syncBuf is a log buffer the host's goroutines may write to at once.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// testHost is a host on a fake backend, listening in a held folder as StartHost does.
type testHost struct {
	h    *Host
	be   *fakeBackend
	dir  string
	sock string
	log  *syncBuf
	done chan error
	// signal ends the context Serve runs under, as SIGTERM does in `ahto sandbox host`.
	signal context.CancelFunc
}

// startTestHost serves uid on a fake backend; the test process is the host, so a gateway
// in the test checks for its own uid (hostUID).
func startTestHost(t *testing.T, uid int, idle time.Duration) *testHost {
	t.Helper()
	old := hostUID
	hostUID = os.Getuid()
	t.Cleanup(func() { hostUID = old })
	d, err := holdDir(filepath.Join(privateTempDir(t), "s"), uint32(os.Getuid()), "test host")
	if err != nil {
		t.Fatal(err)
	}
	lis, err := d.listen("h.sock", os.Getuid(), os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	th := &testHost{be: &fakeBackend{}, dir: d.path, sock: filepath.Join(d.path, "h.sock"), log: &syncBuf{}, done: make(chan error, 1)}
	th.h = newHost(uid, th.be, lis, idle)
	th.h.undo = func() error { return errors.Join(th.be.close(), d.remove()) }
	ctx, signal := context.WithCancel(context.Background())
	th.signal = signal
	ctx = zerolog.New(th.log).WithContext(ctx)
	go func() { th.done <- th.h.Serve(ctx) }()
	t.Cleanup(func() {
		th.h.requestStop()
		select {
		case err := <-th.done:
			if err != nil {
				t.Errorf("the host stopped with: %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("the host did not stop")
		}
	})
	return th
}

// ask sends line on a new connection and reads the reply.
func (th *testHost) ask(t *testing.T, line string) (net.Conn, hostReply, error) {
	t.Helper()
	var d net.Dialer
	c, err := d.DialContext(t.Context(), "unix", th.sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, line+"\n"); err != nil {
		return c, hostReply{}, err
	}
	var rep hostReply
	err = readLine(c, &rep)
	_ = c.SetDeadline(time.Time{})
	return c, rep, err
}

// unanswered tells whether err is what using a connection the host closed without an
// answer gives: EOF, a reset when the host closed it with the request unread, or a
// broken pipe when it closed it before the request was written.
func unanswered(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

// stopped waits for Serve to return.
func (th *testHost) stopped(t *testing.T, within time.Duration) error {
	t.Helper()
	select {
	case err := <-th.done:
		th.done <- err // for the cleanup
		return err
	case <-time.After(within):
		t.Fatalf("the host did not stop within %s", within)
		return nil
	}
}

// A connection from any uid but the host's one user gets no answer, whatever it asks,
// and is logged; a stop request from it does not stop the host.
func TestHostRefusesAnotherUser(t *testing.T) {
	th := startTestHost(t, os.Getuid()+1, 0)
	for _, op := range []string{hostInfo, hostCreate, hostShutdown} {
		_, _, err := th.ask(t, `{"op":"`+op+`"}`)
		if !unanswered(err) {
			t.Fatalf("%s from another user: %v, want the connection closed unanswered", op, err)
		}
	}
	if made, _, _ := th.be.state(); made != 0 {
		t.Fatalf("made %d sandboxes for another user", made)
	}
	select {
	case err := <-th.done:
		t.Fatalf("another user stopped the host: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if !strings.Contains(th.log.String(), "refused a connection from another user") {
		t.Fatalf("the refusal was not logged: %s", th.log.String())
	}
	// The gateway refuses a host that does not run as the uid it expects (root).
	hostUID = os.Getuid() + 1
	if _, err := NewRemote(context.Background(), th.sock); err == nil || !strings.Contains(err.Error(), "runs as uid") {
		t.Fatalf("a gateway used a host of another uid: %v", err)
	}
}

// The user reaches nothing but its own sandboxes: no request names a path, an unknown
// field, op or id is refused, and a line is bounded.
func TestHostRefusesWhatIsNotItsUsersSandbox(t *testing.T) {
	th := startTestHost(t, os.Getuid(), 0)
	lease, rep, err := th.ask(t, `{"op":"create","id":"mine"}`)
	if err != nil || rep.Error != "" || rep.ID != "mine" {
		t.Fatalf("create: %v %+v", err, rep)
	}
	for _, tc := range []struct{ line, want string }{
		{`{"op":"agent","id":"mine","path":"/etc/shadow"}`, "bad request"},
		{`{"op":"create","id":"../../etc"}`, "is not 1 to 60"},
		{`{"op":"create","id":"mine"}`, "exists already"},
		{`{"op":"agent","id":"theirs"}`, `no sandbox "theirs"`},
		{`{"op":"egress","id":"theirs"}`, `no sandbox "theirs"`},
		{`{"op":"destroy"}`, "unknown op"},
		{`{"op":"exec"}`, "unknown op"},
		{`{"op":"info","id":"` + strings.Repeat("x", hostMaxLine) + `"}`, "bad request"},
		{`not json`, "bad request"},
	} {
		_, rep, err := th.ask(t, tc.line)
		if err != nil || !strings.Contains(rep.Error, tc.want) {
			t.Errorf("%.60s: %v %+v, want an error with %q", tc.line, err, rep, tc.want)
		}
	}
	if made, live, _ := th.be.state(); made != 2 || live != 1 {
		t.Fatalf("made %d, live %d: the refused duplicate should be made and destroyed", made, live)
	}
	// Ending the lease connection destroys the sandbox: a gateway that dies leaves none.
	_ = lease.Close()
	testwait.Eventually(t, "the sandbox destroyed after its lease ended", func() bool { _, live, _ := th.be.state(); return live == 0 })
}

// A gateway runs a sandbox through the host: exec goes to the guest agent as a stream,
// stop and destroy go on the lease, and egress is relayed to the gate in the gateway.
func TestRemoteRunsASandboxThroughTheHost(t *testing.T) {
	th := startTestHost(t, os.Getuid(), 0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := NewRemote(ctx, th.sock)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := r.Create(ctx, sandbox.Spec{ID: "run-1", Egress: &sandbox.Egress{Hosts: []string{"allowed.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	code, err := sb.Exec(ctx, sandbox.ExecRequest{Argv: []string{"echo", "hi"}, Env: []string{}}, func(ev sandbox.Event) {
		if ev.Type == sandbox.EventStdout {
			out = append(out, string(ev.Data))
		}
	})
	if err != nil || code != 3 || strings.Join(out, "") != "echo hi +proxy" {
		t.Fatalf("exec: code %d, %v, out %q", code, err, out)
	}
	if err := sb.Stop(ctx); err != nil {
		t.Fatal(err)
	}

	// The guest opens an egress connection: the host hands it a waiting gateway
	// connection, which the gateway splices to its gate.
	th.be.mu.Lock()
	box := th.be.boxes[0]
	th.be.mu.Unlock()
	if box.relay == nil {
		t.Fatal("the host made the sandbox without an egress relay")
	}
	g, err := box.relay(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_ = g.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(g, "CONNECT denied.example:443 HTTP/1.1\r\nHost: denied.example:443\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	status, err := bufio.NewReader(g).ReadString('\n')
	if err != nil || !strings.HasPrefix(status, "HTTP/1.1 4") {
		t.Fatalf("the gate's answer through the relay: %q, %v", status, err)
	}
	_ = g.Close()

	if err := sb.Destroy(ctx); err != nil {
		t.Fatal(err)
	}
	if box.stops.Load() != 1 || box.destroys.Load() != 1 {
		t.Fatalf("stops %d, destroys %d", box.stops.Load(), box.destroys.Load())
	}
	if _, err := sb.Exec(ctx, sandbox.ExecRequest{Argv: []string{"x"}, Env: []string{}}, func(sandbox.Event) {}); err == nil {
		t.Fatal("exec ran in a destroyed sandbox")
	}
}

// A stop request from the user is answered only once the host has destroyed every
// sandbox, closed its backend and removed its socket folder; then Serve returns nil.
func TestStopHostWaitsUntilAllIsRemoved(t *testing.T) {
	th := startTestHost(t, os.Getuid(), 0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := NewRemote(ctx, th.sock)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b"} {
		if _, err := r.Create(ctx, sandbox.Spec{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	if err := StopHost(ctx, th.sock); err != nil {
		t.Fatal(err)
	}
	made, live, closed := th.be.state()
	if made != 2 || live != 0 || !closed {
		t.Fatalf("after stop: made %d, live %d, closed %v", made, live, closed)
	}
	if _, err := os.Lstat(th.dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the socket folder is still there: %v", err)
	}
	if err := th.stopped(t, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(th.log.String(), `"reason":"request"`) {
		t.Fatalf("the stop was not logged as the user's request: %s", th.log.String())
	}
}

// With ExitWhenIdle, the host stops once it has held no sandbox and no connection that
// long, and not while a sandbox is alive.
func TestHostExitsWhenIdle(t *testing.T) {
	th := startTestHost(t, os.Getuid(), 150*time.Millisecond)
	lease, rep, err := th.ask(t, `{"op":"create"}`)
	if err != nil || rep.Error != "" {
		t.Fatalf("create: %v %+v", err, rep)
	}
	select {
	case err := <-th.done:
		t.Fatalf("the host stopped with a sandbox alive: %v", err)
	case <-time.After(500 * time.Millisecond):
	}
	_ = lease.Close()
	if err := th.stopped(t, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, live, closed := th.be.state(); live != 0 || !closed {
		t.Fatalf("after the idle stop: live %d, closed %v", live, closed)
	}
}

// The socket's folder is the host's alone: a symlink, a folder others may write, one
// someone else owns or one in a folder anyone may write is refused, and a folder a host
// that died left is taken over, with its stale socket replaced and nothing else.
func TestHoldDirRefusesWhatIsNotItsOwn(t *testing.T) {
	me := uint32(os.Getuid())
	root := privateTempDir(t)

	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if _, err := holdDir(link, me, "test host"); err == nil {
		t.Error("held a symlink")
	}
	open := filepath.Join(root, "open")
	if err := os.Mkdir(open, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := holdDir(open, me, "test host"); err == nil {
		t.Error("held a folder others may write")
	}
	sticky := filepath.Join(root, "sticky")
	if err := os.Mkdir(sticky, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sticky, 0o1777); err != nil {
		t.Fatal(err)
	}
	if _, err := holdDir(filepath.Join(sticky, "s"), me, "test host"); err == nil {
		t.Error("held a folder in a folder anyone may write")
	}
	if me != 0 {
		if _, err := holdDir("/usr", me, "test host"); err == nil || !strings.Contains(err.Error(), "belongs to uid 0") {
			t.Errorf("held a folder root owns: %v", err)
		}
	}

	// A host that died left its folder, 0755, with a socket in it.
	left := filepath.Join(root, "left")
	if err := os.Mkdir(left, 0o755); err != nil {
		t.Fatal(err)
	}
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(left, "h.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()
	for _, name := range []string{"file", hostMark} {
		if err := os.WriteFile(filepath.Join(left, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := holdDir(left, me, "test host")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holdDir(left, me, "test host"); err == nil {
		t.Error("two hosts held one folder")
	}
	if _, err := d.listen("file", os.Getuid(), os.Getgid()); err == nil {
		t.Error("replaced a file that is not a socket")
	}
	lis, err := d.listen("h.sock", os.Getuid(), os.Getgid())
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path string
		want fs.FileMode
	}{{left, 0o755}, {filepath.Join(left, "h.sock"), 0o600}} {
		st, err := os.Lstat(c.path)
		if err != nil || st.Mode().Perm() != c.want {
			t.Errorf("%s: %v, mode %v, want %v", c.path, err, st.Mode().Perm(), c.want)
		}
	}
	_ = lis.Close()
	if err := d.remove(); err == nil {
		t.Error("removed a folder that is not empty")
	}
	if _, err := os.Lstat(filepath.Join(left, hostMark)); err != nil {
		t.Errorf("a folder left in place lost its mark: %v", err)
	}
}

// A folder that was there before and no host marked (say /run, for a socket at
// /run/x.sock) is refused and left as it was: its mode and what is in it. A folder the
// host makes carries the mark and goes entirely when the host lets go of it.
func TestHoldDirTakesOverOnlyWhatAHostMade(t *testing.T) {
	me := uint32(os.Getuid())
	root := privateTempDir(t)
	for _, c := range []struct {
		name  string
		files []string
		mark  func(dir string) error
	}{
		{name: "empty"},
		{name: "used", files: []string{"data"}},
		{name: "marklink", mark: func(dir string) error { return os.Symlink("/etc/passwd", filepath.Join(dir, hostMark)) }},
		{name: "markdir", mark: func(dir string) error { return os.Mkdir(filepath.Join(dir, hostMark), 0o700) }},
	} {
		dir := filepath.Join(root, c.name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range c.files {
			if err := os.WriteFile(filepath.Join(dir, f), []byte("theirs"), 0o644); err != nil { //nolint:gosec // a test file
				t.Fatal(err)
			}
		}
		if c.mark != nil {
			if err := c.mark(dir); err != nil {
				t.Fatal(err)
			}
		}
		if d, err := holdDir(dir, me, "test host"); err == nil || !strings.Contains(err.Error(), "no sandbox host made it") {
			if d != nil {
				_ = d.f.Close()
			}
			t.Errorf("%s: held a folder no host made: %v", c.name, err)
		}
		if got := perm(dir); got != "0755" {
			t.Errorf("%s: the refused folder changed: %s, want 0755", c.name, got)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "data")); len(c.files) > 0 && (err != nil || string(b) != "theirs") {
			t.Errorf("%s: what was in the refused folder changed: %q, %v", c.name, b, err)
		}
	}

	made := filepath.Join(root, "made")
	d, err := holdDir(made, me, "test host")
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(filepath.Join(made, hostMark)); err != nil || !st.Mode().IsRegular() {
		t.Fatalf("the host did not mark the folder it made: %v", err)
	}
	if err := d.remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(made); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the folder the host made was left: %v", err)
	}
}

// perm tells path's mode, or why it has none.
func perm(path string) string {
	st, err := os.Lstat(path)
	if err != nil {
		return err.Error()
	}
	return fmt.Sprintf("%#o", st.Mode().Perm())
}

// listen opens the folder to 0755 only once the socket is the user's with mode 0600: when
// giving the socket to the user fails, the folder stays 0700.
func TestListenOpensTheFolderLast(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root may give a socket to any uid")
	}
	d, err := holdDir(filepath.Join(privateTempDir(t), "s"), uint32(os.Getuid()), "test host")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.remove() }()
	if lis, err := d.listen("h.sock", 0, 0); err == nil {
		_ = lis.Close()
		t.Fatal("gave a socket to root without root")
	}
	if got := perm(d.path); got != "0700" {
		t.Fatalf("the folder was opened before the socket was the user's: %s, want 0700", got)
	}
}

// The host runs only checked copies: a copy whose sha256 differs is removed, a FIFO or an
// existing file at the copy's name is refused, and a good copy gets its mode.
func TestStageFileChecksTheCopy(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	bin := filepath.Join(src, "bin")
	if err := os.WriteFile(bin, []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("binary"))
	good := hex.EncodeToString(sum[:])
	bad := strings.Repeat("0", len(good))
	if p, err := stageFile(dst, "bad", Binary{Path: bin, SHA256: bad}, 0o555); err == nil {
		t.Fatalf("staged %s with the wrong sha256", p)
	}
	if _, err := os.Lstat(filepath.Join(dst, "bad")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the bad copy was left: %v", err)
	}
	p, err := stageFile(dst, "good", Binary{Path: bin, SHA256: good}, 0o555)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Lstat(p); err != nil || st.Mode().Perm() != 0o555 {
		t.Fatalf("the copy: %v %v", err, st.Mode())
	}
	if _, err := stageFile(dst, "good", Binary{Path: bin, SHA256: good}, 0o555); err == nil {
		t.Error("staged over an existing file")
	}
	fifo := filepath.Join(src, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := stageFile(dst, "fifo", Binary{Path: fifo, SHA256: good}, 0o555); err == nil {
		t.Error("staged a FIFO")
	}
	if _, err := stageFile(dst, "nosum", Binary{Path: bin}, 0o555); err == nil && os.Getuid() != 0 {
		t.Error("used a file its user may change, unchecked")
	}
}

// The host needs root, and serves a user who is not root.
func TestStartHostNeedsRootForAnotherUser(t *testing.T) {
	_, err := StartHost(HostOptions{UID: 0})
	if err == nil {
		t.Fatal("started a host for root")
	}
	if os.Geteuid() != 0 {
		if _, err := StartHost(HostOptions{UID: 1000}); err == nil || !strings.Contains(err.Error(), "needs root") {
			t.Fatalf("started a host without root: %v", err)
		}
	}
}

// A copy larger than stageMaxBytes is refused and leaves nothing.
func TestStageFileRefusesTooLarge(t *testing.T) {
	old := stageMaxBytes
	stageMaxBytes = 3
	t.Cleanup(func() { stageMaxBytes = old })
	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.WriteFile(bin, []byte("binary"), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("binary"))
	dst := t.TempDir()
	if p, err := stageFile(dst, "big", Binary{Path: bin, SHA256: hex.EncodeToString(sum[:])}, 0o555); err == nil {
		t.Fatalf("staged %s past the cap", p)
	}
	if _, err := os.Lstat(filepath.Join(dst, "big")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a copy past the cap was left: %v", err)
	}
}

// A create that fails tells the gateway a short error with an id, and the host's log the
// detail under that id: no host path or log line reaches the user.
func TestHostKeepsCreateDetailInItsLog(t *testing.T) {
	th := startTestHost(t, os.Getuid(), 0)
	_, rep, err := th.ask(t, `{"op":"create","id":"broken"}`)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(rep.Error, "/srv/") || strings.Contains(rep.Error, "JSON") {
		t.Fatalf("the gateway was told the host's detail: %q", rep.Error)
	}
	m := regexp.MustCompile(`could not create the sandbox \(error ([A-Z2-7]{8}) in its log\)`).FindStringSubmatch(rep.Error)
	if m == nil {
		t.Fatalf("the error has no id: %q", rep.Error)
	}
	if !strings.Contains(th.log.String(), `"error_id":"`+m[1]+`"`) || !strings.Contains(th.log.String(), brokenDetail) {
		t.Fatalf("the log lacks error %s and its detail: %s", m[1], th.log.String())
	}
	// What the user can mend is still told as it is.
	if _, rep, _ := th.ask(t, `{"op":"create","id":"../x"}`); !strings.Contains(rep.Error, "is not 1 to 60") {
		t.Fatalf("a bad id: %q", rep.Error)
	}
}

// A gateway refuses a socket a user who is not root listens on: it never sends that
// listener a request, so a squatter on the path learns nothing and runs nothing.
func TestGatewayRefusesASquatter(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the squatter must not be root")
	}
	if hostUID != 0 {
		t.Fatalf("the gateway expects uid %d, not root", hostUID)
	}
	sock := filepath.Join(privateTempDir(t), "h.sock")
	var lc net.ListenConfig
	lis, err := lc.Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lis.Close() }()
	got := make(chan []byte, 1)
	go func() {
		c, err := lis.Accept()
		if err != nil {
			got <- nil
			return
		}
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		b, _ := io.ReadAll(c)
		_ = c.Close()
		got <- b
	}()
	if _, err := NewRemote(t.Context(), sock); err == nil || !strings.Contains(err.Error(), "runs as uid") {
		t.Fatalf("a gateway used a squatter's socket: %v", err)
	}
	if err := StopHost(t.Context(), sock); err == nil || !strings.Contains(err.Error(), "runs as uid") {
		t.Fatalf("a gateway asked a squatter to stop: %v", err)
	}
	if b := <-got; len(b) != 0 {
		t.Fatalf("the squatter was sent %q", b)
	}
}

// withConns sets the connection bounds for one test; set them before startTestHost.
func withConns(t *testing.T, conns, spare int) {
	t.Helper()
	oldMax, oldSpare := hostMaxConns, hostSpareConns
	hostMaxConns, hostSpareConns = conns, spare
	t.Cleanup(func() { hostMaxConns, hostSpareConns = oldMax, oldSpare })
}

// hold opens a connection that sends nothing, so it keeps its slot.
func (th *testHost) hold(t *testing.T) net.Conn {
	t.Helper()
	var d net.Dialer
	c, err := d.DialContext(t.Context(), "unix", th.sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

// With every slot taken, the user can still stop the host, and nothing else.
func TestHostKeepsRoomToStop(t *testing.T) {
	withConns(t, 2, 1)
	th := startTestHost(t, os.Getuid(), 0)
	th.hold(t)
	th.hold(t)
	testwait.Eventually(t, "the slots are taken", func() bool { return len(th.h.slots) == 2 })
	if _, rep, err := th.ask(t, `{"op":"agent","id":"a"}`); err != nil || !strings.Contains(rep.Error, "takes only a stop request") {
		t.Fatalf("an agent call on the spare slot: %v %+v", err, rep)
	}
	testwait.Eventually(t, "the spare slot is free", func() bool { return len(th.h.spare) == 0 })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := StopHost(ctx, th.sock); err != nil {
		t.Fatalf("the user could not stop a full host: %v", err)
	}
	if err := th.stopped(t, 5*time.Second); err != nil {
		t.Fatal(err)
	}
}

// wait asks for an egress connection of id and tells whether the host kept it waiting
// (no reply yet), or the error it replied with.
func (th *testHost) wait(t *testing.T, id string) (net.Conn, error) {
	t.Helper()
	c := th.hold(t)
	if _, err := io.WriteString(c, `{"op":"egress","id":"`+id+`"}`+"\n"); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	var rep hostReply
	err := readLine(c, &rep)
	_ = c.SetReadDeadline(time.Time{})
	switch {
	case errors.Is(err, os.ErrDeadlineExceeded):
		return c, nil
	case err != nil:
		return nil, err
	default:
		return nil, errors.New(rep.Error)
	}
}

// Waiting egress connections are bounded per sandbox and in all, so they never fill the
// host's slots, and one whose gateway closed it frees its place at once.
func TestHostBoundsWaitingEgress(t *testing.T) {
	withConns(t, 4*(hostWaiters+2), 1) // room for hostWaiters+2 waiting in all
	th := startTestHost(t, os.Getuid(), 0)
	for _, id := range []string{"a", "b"} {
		if _, rep, err := th.ask(t, `{"op":"create","id":"`+id+`","egress":true}`); err != nil || rep.Error != "" {
			t.Fatalf("create %s: %v %+v", id, err, rep)
		}
	}
	var first net.Conn
	for i := range hostWaiters {
		c, err := th.wait(t, "a")
		if err != nil {
			t.Fatalf("waiter %d of a: %v", i, err)
		}
		if first == nil {
			first = c
		}
	}
	if _, err := th.wait(t, "a"); err == nil || !strings.Contains(err.Error(), "waiting already") {
		t.Fatalf("a kept more than %d waiting: %v", hostWaiters, err)
	}
	for i := range 2 {
		if _, err := th.wait(t, "b"); err != nil {
			t.Fatalf("waiter %d of b: %v", i, err)
		}
	}
	if _, err := th.wait(t, "b"); err == nil || !strings.Contains(err.Error(), "the sandbox host keeps") {
		t.Fatalf("the host kept more than %d waiting: %v", hostWaiters+2, err)
	}
	// Two leases and hostWaiters+2 waiters hold slots; the refused ones were let go.
	held := 2 + hostWaiters + 2
	testwait.Eventually(t, "only leases and waiters hold slots", func() bool { return len(th.h.slots) == held })
	// The gateway closes one of a's waiters: the host drops it and frees its slot.
	_ = first.Close()
	testwait.Eventually(t, "the closed waiter's slot is free", func() bool { return len(th.h.slots) == held-1 })
	if _, err := th.wait(t, "b"); err != nil {
		t.Fatalf("a closed waiter kept its place: %v", err)
	}
}

// The host's refusal over its cap reaches the gateway with the reason sandbox_host_full on
// the socket, and Remote turns it back into an error that matches sandbox.ErrHostFull (the
// agent maps that to the ErrorInfo reason, see TestHostFullStatus in src/agent).
func TestHostFullReasonRoundTrip(t *testing.T) {
	th := startTestHost(t, os.Getuid(), 0)
	_, rep, err := th.ask(t, `{"op":"create","id":"full"}`)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Reason != "sandbox_host_full" || !strings.Contains(rep.Error, "--parent-memory-mib") {
		t.Fatalf("reply %+v", rep)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := NewRemote(ctx, th.sock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Create(ctx, sandbox.Spec{ID: "full"}); !errors.Is(err, sandbox.ErrHostFull) {
		t.Fatalf("Remote.Create: %v", err)
	}
}

// SIGTERM (or SIGINT) with guests alive destroys every guest and stops the host inside
// HostStopTimeout, with the stop logged as the signal's.
func TestHostSignalDestroysEveryGuestWithinTheBound(t *testing.T) {
	th := startTestHost(t, os.Getuid(), 0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := NewRemote(ctx, th.sock)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c"} {
		if _, err := r.Create(ctx, sandbox.Spec{ID: id}); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	th.signal()
	if err := th.stopped(t, HostStopTimeout); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took >= HostStopTimeout {
		t.Fatalf("the stop took %s, the bound is %s", took, HostStopTimeout)
	}
	made, live, closed := th.be.state()
	if made != 3 || live != 0 || !closed {
		t.Fatalf("after the signal: made %d, live %d, closed %v", made, live, closed)
	}
	if th.be.kills.Load() != 0 {
		t.Fatal("a stop in time killed the whole group")
	}
	if _, err := os.Lstat(th.dir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the socket folder is still there: %v", err)
	}
	if !strings.Contains(th.log.String(), `"reason":"signal"`) {
		t.Fatalf("the stop was not logged as the signal's: %s", th.log.String())
	}
}

// A host that cannot finish its stop (here its backend never closes) gives up at the
// bound: it kills every sandbox's processes, answers the user's stop request with an
// error and returns one, instead of hanging for ever.
func TestHostStopGivesUpAtTheBound(t *testing.T) {
	old := hostStopTimeout
	hostStopTimeout = 300 * time.Millisecond
	t.Cleanup(func() { hostStopTimeout = old })
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	th := startTestHost(t, os.Getuid(), 0)
	th.be.mu.Lock()
	th.be.hang = hang
	th.be.kerr = errors.New("cgroup stays populated")
	th.be.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := NewRemote(ctx, th.sock)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Create(ctx, sandbox.Spec{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	stopErr := make(chan error, 1)
	go func() { stopErr <- StopHost(ctx, th.sock) }()
	start := time.Now()
	err = th.stopped(t, 10*time.Second)
	if prev := <-th.done; prev != nil { // stopped put the error back for the cleanup
		t.Logf("stopped left %v", prev)
	}
	th.done <- nil // which expects a clean stop; this one is the test's subject
	if err == nil || !strings.Contains(err.Error(), "did not stop within") {
		t.Fatalf("the host returned %v, want an error naming the bound", err)
	}
	// A kill that failed is not reported as done.
	if !strings.Contains(err.Error(), "killing its sandboxes' processes failed") || strings.Contains(err.Error(), "processes were killed") {
		t.Fatalf("the host reported a failed kill as clean: %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("the host gave up after %s, the bound here is %s", took, hostStopTimeout)
	}
	if th.be.kills.Load() != 1 {
		t.Fatalf("killAll ran %d times, want 1", th.be.kills.Load())
	}
	select {
	case err := <-stopErr:
		if err == nil {
			t.Fatal("the stop request was answered as done")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the stop request was never answered")
	}
}

// The host's refusal over its disk bound reaches the gateway with the reason
// sandbox_disk_full, and Remote turns it into an error that matches ErrDiskFull and, like
// every refusal over a cap, ErrHostFull.
func TestHostDiskFullReasonRoundTrip(t *testing.T) {
	th := startTestHost(t, os.Getuid(), 0)
	_, rep, err := th.ask(t, `{"op":"create","id":"diskfull"}`)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Reason != "sandbox_disk_full" || !strings.Contains(rep.Error, "--max-disk-mib") {
		t.Fatalf("reply %+v", rep)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r, err := NewRemote(ctx, th.sock)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.Create(ctx, sandbox.Spec{ID: "diskfull"})
	if !errors.Is(err, sandbox.ErrDiskFull) || !errors.Is(err, sandbox.ErrHostFull) || sandbox.RefusalReason(err) != "sandbox_disk_full" {
		t.Fatalf("Create: %v", err)
	}
}
