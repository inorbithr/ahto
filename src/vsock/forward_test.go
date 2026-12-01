//go:build unix

package vsock

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
)

// shortDir is a fresh 0700 directory with a short path: a Unix socket path must fit in
// about 104 bytes on macOS, and t.TempDir there is already longer than half of that.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "vs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// logCtx is a context whose zerolog logger writes into the returned buffer.
func logCtx(t *testing.T) (context.Context, *syncBuffer) {
	t.Helper()
	buf := &syncBuffer{}
	log := zerolog.New(buf)
	return log.WithContext(t.Context()), buf
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// echo is a TCP server on 127.0.0.1 that writes back what it reads and half-closes when
// its client does.
func echo(t *testing.T) string {
	t.Helper()
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = lis.Close()
		wg.Wait()
	})
	wg.Go(func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(c, c)
				_ = c.(*net.TCPConn).CloseWrite()
			})
		}
	})
	return lis.Addr().String()
}

func start(t *testing.T, ctx context.Context, cfg Config) *Forwarder {
	t.Helper()
	f, err := Start(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.Close)
	return f
}

func dialUnix(t *testing.T, path string) *net.UnixConn {
	t.Helper()
	c, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c.(*net.UnixConn)
}

// roundTrip writes msg and reads the same number of bytes back.
func roundTrip(t *testing.T, c net.Conn, msg string) {
	t.Helper()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(c, msg); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil {
		t.Fatal(err)
	}
	if string(got) != msg {
		t.Fatalf("got %q, want %q", got, msg)
	}
	_ = c.SetDeadline(time.Time{})
}

// closedSoon fails unless the peer of c ends the connection within d.
func closedSoon(t *testing.T, c net.Conn, d time.Duration) {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(d))
	_, err := c.Read(make([]byte, 1))
	var ne net.Error
	if err == nil || errors.As(err, &ne) && ne.Timeout() {
		t.Fatalf("connection still open after %v (err %v)", d, err)
	}
}

func TestForwardReachesAnHTTPServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_, _ = w.Write([]byte("got " + string(body)))
	}))
	defer srv.Close()
	ctx, logs := logCtx(t)
	uds := filepath.Join(shortDir(t), "v.sock")
	f := start(t, ctx, Config{UDSPath: uds, Ports: map[uint32]string{52: srv.Listener.Addr().String()}})

	path := f.Paths()[52]
	if path != uds+"_52" {
		t.Fatalf("path %q, want %q", path, uds+"_52")
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Type() != fs.ModeSocket || info.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %v, want a socket with 0600", info.Mode())
	}

	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		},
	}}
	payload := strings.Repeat("secret-payload ", 20000) // 300 KB, more than one buffer
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://vsock/", strings.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "got "+payload {
		t.Fatalf("reply of %d bytes, want %d", len(body), len("got ")+len(payload))
	}
	client.CloseIdleConnections()

	// The log names the port, the target, the decision and the byte counts, never a byte
	// of the payload.
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(logs.String(), `"decision":"forwarded"`) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	out := logs.String()
	for _, want := range []string{`"port":52`, `"target":"` + srv.Listener.Addr().String(), `"bytes_up":`, `"bytes_down":`} {
		if !strings.Contains(out, want) {
			t.Errorf("log has no %s: %s", want, out)
		}
	}
	if strings.Contains(out, "secret-payload") {
		t.Errorf("log holds payload: %s", out)
	}
}

func TestHalfCloseLetsTheReplyFinish(t *testing.T) {
	uds := filepath.Join(shortDir(t), "v.sock")
	f := start(t, t.Context(), Config{UDSPath: uds, Ports: map[uint32]string{52: echo(t)}})
	c := dialUnix(t, f.Paths()[52])
	msg := strings.Repeat("x", 100000)
	if _, err := io.WriteString(c, msg); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseWrite(); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, err := io.ReadAll(c)
	if err != nil || len(got) != len(msg) {
		t.Fatalf("read %d bytes (%v), want %d", len(got), err, len(msg))
	}
}

func TestUnmappedPortHasNoSocket(t *testing.T) {
	uds := filepath.Join(shortDir(t), "v.sock")
	start(t, t.Context(), Config{UDSPath: uds, Ports: map[uint32]string{52: echo(t)}})
	if _, err := os.Lstat(uds + "_53"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("socket for port 53: %v", err)
	}
	if _, err := os.Lstat(uds); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("socket at uds_path itself: %v", err)
	}
}

func TestStartRefuses(t *testing.T) {
	dir := shortDir(t)
	uds := filepath.Join(dir, "v.sock")
	open := filepath.Join(shortDir(t), "v.sock")
	if err := os.Chmod(filepath.Dir(open), 0o777); err != nil {
		t.Fatal(err)
	}
	long := filepath.Join(dir, strings.Repeat("d", 120))
	cases := []struct {
		name string
		cfg  Config
		want string
	}{
		{"no path", Config{Ports: map[uint32]string{52: "127.0.0.1:80"}}, "no uds path"},
		{"no ports", Config{UDSPath: uds}, "no ports"},
		{"public address", Config{UDSPath: uds, Ports: map[uint32]string{52: "192.0.2.1:80"}}, "not a loopback"},
		{"name", Config{UDSPath: uds, Ports: map[uint32]string{52: "example.com:443"}}, "not a loopback"},
		{"every address", Config{UDSPath: uds, Ports: map[uint32]string{52: ":80"}}, "not a loopback"},
		{"no port", Config{UDSPath: uds, Ports: map[uint32]string{52: "127.0.0.1"}}, "not a loopback"},
		{"port zero", Config{UDSPath: uds, Ports: map[uint32]string{52: "127.0.0.1:0"}}, "no valid port"},
		{"reserved port", Config{UDSPath: uds, Ports: map[uint32]string{1 << 30: "127.0.0.1:80"}}, "reserved"},
		{"any port", Config{UDSPath: uds, Ports: map[uint32]string{0xFFFFFFFF: "127.0.0.1:80"}}, "reserved"},
		{"too long", Config{UDSPath: long, Ports: map[uint32]string{52: "127.0.0.1:80"}}, "longer than"},
		{"no directory", Config{UDSPath: filepath.Join(dir, "missing", "v.sock"), Ports: map[uint32]string{52: "127.0.0.1:80"}}, "socket directory"},
		{"open directory", Config{UDSPath: open, Ports: map[uint32]string{52: "127.0.0.1:80"}}, "gives others access"},
		{"negative group", Config{UDSPath: uds, Ports: map[uint32]string{52: "127.0.0.1:80"}, Group: -1}, "not a gid"},
		{"chroot without group", Config{UDSPath: uds, Ports: map[uint32]string{52: "127.0.0.1:80"}, Chroot: dir}, "needs Group"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, err := Start(t.Context(), tc.cfg)
			if err == nil {
				f.Close()
				t.Fatalf("Start succeeded, want an error with %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %q, want %q", err, tc.want)
			}
		})
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("refused starts left files: %v", entries)
	}
}

func TestStaleSocketIsReplaced(t *testing.T) {
	uds := filepath.Join(shortDir(t), "v.sock")
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: uds + "_52", Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	_ = old.Close() // the file stays, nothing listens: a stale socket

	f := start(t, t.Context(), Config{UDSPath: uds, Ports: map[uint32]string{52: echo(t)}})
	roundTrip(t, dialUnix(t, f.Paths()[52]), "hello")
}

func TestOtherFilesAreRefused(t *testing.T) {
	uds := filepath.Join(shortDir(t), "v.sock")
	target := echo(t)

	// A regular file is refused and kept, and the port bound before it is undone.
	if err := os.WriteFile(uds+"_53", []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Start(t.Context(), Config{UDSPath: uds, Ports: map[uint32]string{52: target, 53: target}})
	if err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Fatalf("Start: %v, want a refusal of the regular file", err)
	}
	if b, _ := os.ReadFile(uds + "_53"); string(b) != "keep" {
		t.Fatal("the regular file was changed")
	}
	if _, err := os.Lstat(uds + "_52"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("port 52 left its socket after the failed start: %v", err)
	}

	// A socket something still listens on is refused too.
	live := start(t, t.Context(), Config{UDSPath: uds, Ports: map[uint32]string{52: target}})
	if _, err := Start(t.Context(), Config{UDSPath: uds, Ports: map[uint32]string{52: target}}); err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("second Start: %v, want in use", err)
	}
	roundTrip(t, dialUnix(t, live.Paths()[52]), "still mine")
}

func TestConnectionCap(t *testing.T) {
	uds := filepath.Join(shortDir(t), "v.sock")
	f := start(t, t.Context(), Config{UDSPath: uds, Ports: map[uint32]string{52: echo(t)}, MaxConns: 2})
	path := f.Paths()[52]
	a, b := dialUnix(t, path), dialUnix(t, path)
	roundTrip(t, a, "a")
	roundTrip(t, b, "b")

	closedSoon(t, dialUnix(t, path), 2*time.Second) // a third is closed at once

	_ = a.Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c := dialUnix(t, path)
		_ = c.SetDeadline(time.Now().Add(500 * time.Millisecond))
		if _, err := io.WriteString(c, "c"); err == nil {
			if _, err := io.ReadFull(c, make([]byte, 1)); err == nil {
				break // a freed slot takes a new connection
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("no slot came free after a connection closed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	roundTrip(t, b, "b again")
}

func TestIdleTimeout(t *testing.T) {
	uds := filepath.Join(shortDir(t), "v.sock")
	idle := 300 * time.Millisecond
	f := start(t, t.Context(), Config{UDSPath: uds, Ports: map[uint32]string{52: echo(t)}, IdleTimeout: idle})
	busy, quiet := dialUnix(t, f.Paths()[52]), dialUnix(t, f.Paths()[52])
	roundTrip(t, quiet, "q")

	// A connection that keeps moving bytes outlives the timeout several times over.
	for range 8 {
		roundTrip(t, busy, "tick")
		time.Sleep(idle / 3)
	}
	// One that moved nothing for the timeout was closed meanwhile.
	closedSoon(t, quiet, 100*time.Millisecond)
	roundTrip(t, busy, "still open")
}

func TestCloseCleansUp(t *testing.T) {
	for _, how := range []string{"Close", "context"} {
		t.Run(how, func(t *testing.T) {
			target := echo(t)
			base := runtime.NumGoroutine()
			uds := filepath.Join(shortDir(t), "v.sock")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f, err := Start(ctx, Config{UDSPath: uds, Ports: map[uint32]string{52: target, 53: target}})
			if err != nil {
				t.Fatal(err)
			}
			c := dialUnix(t, f.Paths()[52])
			roundTrip(t, c, "open")

			if how == "Close" {
				f.Close()
				f.Close()
			} else {
				cancel()
			}
			closedSoon(t, c, 2*time.Second)
			_ = c.Close()
			deadline := time.Now().Add(5 * time.Second)
			for {
				_, e52 := os.Lstat(uds + "_52")
				_, e53 := os.Lstat(uds + "_53")
				gone := errors.Is(e52, fs.ErrNotExist) && errors.Is(e53, fs.ErrNotExist)
				n := runtime.NumGoroutine()
				if gone && n <= base {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("after %s: sockets gone %v, goroutines %d, want <= %d", how, gone, n, base)
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}

func TestDialHandshake(t *testing.T) {
	uds := filepath.Join(shortDir(t), "v.sock")
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", uds)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lis.Close() }()
	replies := make(chan string, 3)
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			line := make([]byte, len("CONNECT 52\n"))
			_, _ = io.ReadFull(c, line)
			if string(line) != "CONNECT 52\n" {
				_, _ = io.WriteString(c, "bad request\n")
			} else {
				_, _ = io.WriteString(c, <-replies)
			}
			_ = c.Close()
		}
	}()

	// Firecracker's reply and the guest's first bytes may come in one read; the conn
	// still starts at the guest's bytes.
	replies <- "OK 1073741824\nhello from the guest"
	c, err := Dial(t.Context(), uds, 52)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(c)
	_ = c.Close()
	if string(got) != "hello from the guest" {
		t.Fatalf("got %q", got)
	}

	replies <- "" // nothing listens in the guest: Firecracker closes the connection
	if _, err := Dial(t.Context(), uds, 52); err == nil || !strings.Contains(err.Error(), "no reply") {
		t.Fatalf("Dial with no reply: %v", err)
	}
	replies <- "NOPE\n"
	if _, err := Dial(t.Context(), uds, 52); err == nil || !strings.Contains(err.Error(), "not \"OK <port>\"") {
		t.Fatalf("Dial with a bad reply: %v", err)
	}
	if _, err := Dial(t.Context(), uds+"_missing", 52); err == nil {
		t.Fatal("Dial to a missing socket succeeded")
	}
}

// TestDialFollowsNoLink: a uds_path that is a symlink, a hard link, or sits in a
// directory that is a symlink is refused before anything connects, so a jail that owns
// the directory cannot point the host's CONNECT at another socket.
func TestDialFollowsNoLink(t *testing.T) {
	dir := shortDir(t)
	other := filepath.Join(shortDir(t), "other")
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", other)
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
			_, _ = io.WriteString(c, "OK 1073741824\n")
			_ = c.Close()
		}
	}()
	symlink := filepath.Join(dir, "v.sock")
	if err := os.Symlink(other, symlink); err != nil {
		t.Fatal(err)
	}
	hardlink := filepath.Join(dir, "hard.sock")
	if err := os.Link(other, hardlink); err != nil {
		t.Fatal(err)
	}
	linkedDir := filepath.Join(dir, "d")
	if err := os.Symlink(filepath.Dir(other), linkedDir); err != nil {
		t.Fatal(err)
	}

	for name, path := range map[string]string{
		"symlink":           symlink,
		"hard link":         hardlink,
		"directory symlink": filepath.Join(linkedDir, "other"),
	} {
		if c, err := Dial(t.Context(), path, 52); err == nil {
			_ = c.Close()
			t.Errorf("Dial through a %s succeeded", name)
		}
	}
	time.Sleep(100 * time.Millisecond) // let an accept, if any, be counted
	if n := reached.Load(); n != 0 {
		t.Fatalf("Dial reached the other socket %d times", n)
	}
}

// TestDialUnixChecksTheSocket proves DialUnix reaches a real socket without a handshake and
// refuses a symlink to one, as Dial does.
func TestDialUnixChecksTheSocket(t *testing.T) {
	dir := shortDir(t)
	real := filepath.Join(dir, "api.sock")
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", real)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lis.Close() })
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "hi\n")
			_ = c.Close()
		}
	}()
	c, err := DialUnix(t.Context(), real)
	if err != nil {
		t.Fatalf("DialUnix(real socket): %v", err)
	}
	got, _ := io.ReadAll(c)
	_ = c.Close()
	if string(got) != "hi\n" {
		t.Fatalf("read %q, want the server's line with no handshake", got)
	}
	link := filepath.Join(dir, "link.sock")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if c, err := DialUnix(t.Context(), link); err == nil {
		_ = c.Close()
		t.Fatal("DialUnix followed a symlink")
	}
}

// warnings counts the log lines with msg and adds up their suppressed counts.
func warnings(t *testing.T, logs *syncBuffer, msg string) (lines, suppressed int) {
	t.Helper()
	for line := range strings.Lines(logs.String()) {
		var rec struct {
			Message    string `json:"message"`
			Suppressed int    `json:"suppressed"`
		}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if rec.Message == msg {
			lines++
			suppressed += rec.Suppressed
		}
	}
	return lines, suppressed
}

// burstThenOneMore opens burst connections to path that the forwarder closes at once,
// waits past the throttle's second, and opens one more, whose line carries the count of
// the lines held back. Each warning is written before its connection is closed.
func burstThenOneMore(t *testing.T, path string, burst int) {
	t.Helper()
	for range burst {
		closedSoon(t, dialUnix(t, path), 2*time.Second)
	}
	time.Sleep(1100 * time.Millisecond)
	closedSoon(t, dialUnix(t, path), 2*time.Second)
}

// TestWarningsAreRateLimited: a guest that opens connections as fast as it can, past the
// cap or to a target that is down, gets at most one warning of each kind a second, and
// the next warning says how many were held back.
func TestWarningsAreRateLimited(t *testing.T) {
	const burst = 50
	t.Run("too many connections", func(t *testing.T) {
		ctx, logs := logCtx(t)
		f := start(t, ctx, Config{UDSPath: filepath.Join(shortDir(t), "v.sock"), Ports: map[uint32]string{52: echo(t)}, MaxConns: 1})
		path := f.Paths()[52]
		roundTrip(t, dialUnix(t, path), "holds the only slot")
		burstThenOneMore(t, path, burst)
		lines, suppressed := warnings(t, logs, "vsock: too many connections")
		if lines > 3 || lines+suppressed != burst+1 {
			t.Fatalf("%d lines with %d suppressed for %d refusals, want at most 3 lines that count them all", lines, suppressed, burst+1)
		}
	})
	t.Run("target unreachable", func(t *testing.T) {
		l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		down := l.Addr().String()
		_ = l.Close()
		ctx, logs := logCtx(t)
		f := start(t, ctx, Config{UDSPath: filepath.Join(shortDir(t), "v.sock"), Ports: map[uint32]string{52: down}})
		burstThenOneMore(t, f.Paths()[52], burst)
		lines, suppressed := warnings(t, logs, "vsock: target unreachable")
		if lines > 3 || lines+suppressed != burst+1 {
			t.Fatalf("%d lines with %d suppressed for %d failed dials, want at most 3 lines that count them all", lines, suppressed, burst+1)
		}
	})
}

// TestDialReplacesTheTCPDial: with Config.Dial the guest's connection goes to what Dial
// returns, the target is passed through as a name, and an empty target is refused.
func TestDialReplacesTheTCPDial(t *testing.T) {
	ctx, _ := logCtx(t)
	uds := filepath.Join(shortDir(t), "v.sock")
	if _, err := Start(ctx, Config{UDSPath: uds, Ports: map[uint32]string{1027: ""}, Dial: func(context.Context, string) (net.Conn, error) {
		return nil, errors.New("unused")
	}}); err == nil {
		t.Fatal("an empty target was taken")
	}
	got, addr := make(chan string, 1), echo(t)
	f := start(t, ctx, Config{UDSPath: uds, Ports: map[uint32]string{1027: "gateway"}, Dial: func(ctx context.Context, target string) (net.Conn, error) {
		got <- target
		var d net.Dialer
		return d.DialContext(ctx, "tcp", addr)
	}})
	c := dialUnix(t, f.Paths()[1027])
	defer func() { _ = c.Close() }()
	roundTrip(t, c, "through the hook")
	if target := <-got; target != "gateway" {
		t.Errorf("Dial got target %q", target)
	}
}
