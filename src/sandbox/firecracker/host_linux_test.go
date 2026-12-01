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
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
)

// These tests run the sandbox host on a fake backend, as an ordinary user: the socket,
// peer, request and stop checks need no root. live_host_linux_test.go runs the real one.

// fakeBackend makes fakeBoxes.
type fakeBackend struct {
	mu     sync.Mutex
	boxes  []*fakeBox
	closed bool
}

func (b *fakeBackend) create(_ context.Context, spec sandbox.Spec, relay relayFunc) (hosted, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, errors.New("fake: closed")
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
	ctx := zerolog.New(th.log).WithContext(context.Background())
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

// unanswered tells whether err is what reading a connection the host closed without an
// answer gives: EOF, or a reset when the host closed it with the request unread.
func unanswered(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET)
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

// eventually waits until ok holds.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("still not: %s", what)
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
	eventually(t, "the sandbox destroyed after its lease ended", func() bool { _, live, _ := th.be.state(); return live == 0 })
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
	if err := os.WriteFile(filepath.Join(left, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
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
