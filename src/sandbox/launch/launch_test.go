//go:build linux || darwin

// Tests that start no process. Those that do are in launch_linux_test.go.
package launch

import (
	"bufio"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func TestQueryNumbers(t *testing.T) {
	for range 1000 {
		n, err := queryNumbers()
		if err != nil {
			t.Fatal(err)
		}
		if n[0] == n[1] || n[0] == n[2] || n[1] == n[2] || min(n[0], n[1], n[2]) < 20000 || max(n[0], n[1], n[2]) >= 65535 {
			t.Fatalf("numbers %v", n)
		}
	}
}

// Everything up to the three answers, back to back and in order, is read away.
func TestReadUntil(t *testing.T) {
	want := "\x1b[?21000;0$y\x1b[?22000;0$y"
	for name, c := range map[string]struct {
		in    []string
		found bool
	}{
		"split in two":     {[]string{strings.Repeat("\x1b[0n", 5000), want[:7], want[7:]}, true},
		"other order":      {[]string{"\x1b[?22000;0$y\x1b[?21000;0$y"}, false},
		"something within": {[]string{"\x1b[?21000;0$yx\x1b[?22000;0$y"}, false},
		"nothing":          {nil, false},
	} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for _, s := range c.in {
				_, _ = w.WriteString(s)
			}
		}()
		if got := readUntil(int(r.Fd()), []byte(want), time.Now().Add(200*time.Millisecond)); got != c.found {
			t.Errorf("%s: found %v", name, got)
		}
		_ = r.Close()
		<-done
		_ = w.Close()
	}
}

// The hold goes to an http address on the loopback, with a token, and nowhere else.
func TestDialHoldRefuses(t *testing.T) {
	for name, c := range map[string][2]string{
		"no proxy":        {"", "abc"},
		"another machine": {"http://u:p@192.0.2.1:9", "abc"},
		"a name":          {"http://u:p@localhost:9", "abc"},
		"no port":         {"http://u:p@127.0.0.1", "abc"},
		"https":           {"https://u:p@127.0.0.1:9", "abc"},
		"a line break":    {"http://u:p@127.0.0.1:9", "a\r\nHost: x"},
		"empty value":     {"http://u:p@127.0.0.1:9", ""},
		"not a URL":       {"http://u:p%zz@127.0.0.1:9", "abc"},
	} {
		h, err := DialHold(c[0], c[1], time.Second)
		if err == nil || h != nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), "u:p") || strings.Contains(err.Error(), "Host: x") {
			t.Errorf("%s: the error holds the input: %v", name, err)
		}
	}
}

// fakeGate answers one hold with status and then says what it read until the close.
func fakeGate(t *testing.T, value, status string) (proxy string, after <-chan string) {
	t.Helper()
	l, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	out := make(chan string, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		r := bufio.NewReader(conn)
		asked := ""
		for line := ""; line != "\r\n"; asked += line {
			if line, err = r.ReadString('\n'); err != nil {
				return
			}
		}
		if !strings.HasPrefix(asked, "GET /ahto/hold HTTP/1.1\r\n") || !strings.Contains(asked, "Authorization: Bearer "+value+"\r\n") {
			status = "400 Bad Request"
		}
		_, _ = conn.Write([]byte("HTTP/1.1 " + status + "\r\n\r\n"))
		rest := make([]byte, 0, 64)
		for b, err := r.ReadByte(); err == nil; b, err = r.ReadByte() {
			rest = append(rest, b)
		}
		out <- string(rest)
	}()
	return "http://u:p@" + l.Addr().String(), out
}

func TestHold(t *testing.T) {
	for name, c := range map[string]struct {
		end  func(*Hold)
		want string
	}{
		"clear":        {func(h *Hold) { h.End(true); h.End(true) }, "clear\n"},
		"cannot tell":  {func(h *Hold) { h.End(false) }, ""},
		"just closing": {(*Hold).Close, ""},
	} {
		proxy, after := fakeGate(t, "tok", "200 OK")
		h, err := DialHold(proxy, "tok", 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		c.end(h)
		if got := <-after; got != c.want {
			t.Errorf("%s: the gate read %q", name, got)
		}
	}
	proxy, _ := fakeGate(t, "tok", "403 Forbidden")
	if _, err := DialHold(proxy, "tok", 5*time.Second); err == nil {
		t.Error("a refused hold was taken as made")
	}
}

// BenchmarkPass is one chunk of the byte copy, the launcher's hot path: from the run's
// pty (as input, a file that always has a chunk) to the outer side.
func BenchmarkPass(b *testing.B) {
	null, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = null.Close() }()
	b.Run("copy", func(b *testing.B) {
		zero, err := os.Open("/dev/zero")
		if err != nil {
			b.Fatal(err)
		}
		defer func() { _ = zero.Close() }()
		src, dst, buf := int(zero.Fd()), int(null.Fd()), make([]byte, chunk)
		b.SetBytes(chunk)
		b.ReportAllocs()
		for b.Loop() {
			pass(dst, src, buf, nil)
		}
	})
	b.Run("pty", func(b *testing.B) {
		ptm, pts, _, err := OpenPTY()
		if err != nil {
			b.Skip(err)
		}
		defer func() { _, _ = ptm.Close(), pts.Close() }()
		if _, err := term.MakeRaw(int(pts.Fd())); err != nil {
			b.Fatal(err)
		}
		src, dst, in := int(ptm.Fd()), int(null.Fd()), int(pts.Fd())
		buf, line := make([]byte, chunk), []byte(strings.Repeat("x", 1023)+"\n")
		b.SetBytes(int64(len(line)))
		b.ReportAllocs()
		for b.Loop() {
			if _, err := unix.Write(in, line); err != nil {
				b.Fatal(err)
			}
			pass(dst, src, buf, nil)
		}
	})
}
