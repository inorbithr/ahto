package wire

import (
	"context"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/sandbox"
)

// fake is an agent that reads one request and sends the given lines as they are.
func fake(t *testing.T, answer func(net.Conn, Request)) *Client {
	t.Helper()
	return &Client{Dial: func(context.Context) (net.Conn, error) {
		host, guest := net.Pipe()
		go func() {
			defer func() { _ = guest.Close() }()
			var req Request
			if err := Read(NewReader(guest), &req); err != nil {
				return
			}
			answer(guest, req)
		}()
		return host, nil
	}}
}

func send(c net.Conn, evs ...Event) {
	for _, ev := range evs {
		if Write(c, ev) != nil {
			return
		}
	}
}

func execErr(t *testing.T, c *Client) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := c.Exec(ctx, sandbox.ExecRequest{Argv: []string{"true"}, Env: []string{}}, func(sandbox.Event) {})
	return err
}

func TestClientExec(t *testing.T) {
	c := fake(t, func(g net.Conn, req Request) {
		if req.Op != OpExec || req.TimeoutMS != 1500 || req.Argv[0] != "x" {
			send(g, Event{Seq: 1, Type: EvError, Msg: "bad request"})
			return
		}
		send(g, Event{Seq: 1, Type: EvStart, PID: 7}, Event{Seq: 2, Type: EvStdout, Data: []byte("a")},
			Event{Seq: 3, Type: EvStderr, Data: []byte("b")}, Event{Seq: 4, Type: EvExit, Code: 5})
	})
	var got []string
	code, err := c.Exec(context.Background(), sandbox.ExecRequest{Argv: []string{"x"}, Env: []string{}, Timeout: 1500 * time.Millisecond},
		func(ev sandbox.Event) { got = append(got, string(ev.Type)+":"+string(ev.Data)) })
	if err != nil || code != 5 || strings.Join(got, ",") != "start:,stdout:a,stderr:b,exit:" {
		t.Fatalf("code %d, %v, events %v", code, err, got)
	}
}

// A broken agent is an error, never a crash, a hang or an unbounded read.
func TestClientRefusesABrokenAgent(t *testing.T) {
	for name, evs := range map[string][]Event{
		"sequence skips":      {{Seq: 1, Type: EvStart}, {Seq: 3, Type: EvExit}},
		"output before start": {{Seq: 1, Type: EvStdout, Data: []byte("x")}},
		"two starts":          {{Seq: 1, Type: EvStart}, {Seq: 2, Type: EvStart}},
		"chunk too big":       {{Seq: 1, Type: EvStart}, {Seq: 2, Type: EvStdout, Data: make([]byte, ChunkSize+1)}},
		"unknown event":       {{Seq: 1, Type: EvStart}, {Seq: 2, Type: "bogus"}},
		"error":               {{Seq: 1, Type: EvError, Msg: strings.Repeat("e", 1000)}},
		"closes early":        {{Seq: 1, Type: EvStart}},
	} {
		t.Run(name, func(t *testing.T) {
			err := execErr(t, fake(t, func(g net.Conn, _ Request) { send(g, evs...) }))
			if err == nil {
				t.Fatal("no error")
			}
			if len(err.Error()) > 400 {
				t.Fatalf("error not clipped: %d bytes", len(err.Error()))
			}
		})
	}
}

func TestClientGetBoundsTheSize(t *testing.T) {
	for _, size := range []int64{-1, MaxCopy + 1} {
		c := fake(t, func(g net.Conn, _ Request) { send(g, Event{Seq: 1, Type: EvData, Size: size}) })
		if b, err := c.Get(context.Background(), "/work/x"); err == nil {
			t.Fatalf("size %d: got %d bytes", size, len(b))
		}
	}
	short := fake(t, func(g net.Conn, _ Request) {
		send(g, Event{Seq: 1, Type: EvData, Size: 10})
		_, _ = g.Write([]byte("abc"))
	})
	if _, err := short.Get(context.Background(), "/work/x"); err == nil {
		t.Fatal("a short file was accepted")
	}
}

// An agent that refuses a put before reading the data must not leave the client
// blocked on writing it.
func TestClientPutRefusedEarly(t *testing.T) {
	c := fake(t, func(g net.Conn, _ Request) { send(g, Event{Seq: 1, Type: EvError, Msg: "no"}) })
	done := make(chan error, 1)
	go func() { done <- c.Put(context.Background(), "/work/x", make([]byte, 1<<20), 0o644) }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "no") {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("put hung")
	}
}

func TestClientPingChecksTheVersion(t *testing.T) {
	c := fake(t, func(g net.Conn, _ Request) { send(g, Event{Seq: 1, Type: EvHello, Msg: "0"}) })
	if err := c.Ping(context.Background()); err == nil {
		t.Fatal("a wrong version passed")
	}
}

func TestClientPowerOff(t *testing.T) {
	c := fake(t, func(g net.Conn, req Request) {
		if req.Op != OpPowerOff {
			send(g, Event{Seq: 1, Type: EvError, Msg: "bad op"})
			return
		}
		send(g, Event{Seq: 1, Type: EvDone})
	})
	if err := c.PowerOff(context.Background()); err != nil {
		t.Fatal(err)
	}
	c = fake(t, func(g net.Conn, _ Request) { send(g, Event{Seq: 1, Type: EvError, Msg: "cannot"}) })
	if err := c.PowerOff(context.Background()); err == nil || !strings.Contains(err.Error(), "cannot") {
		t.Fatalf("err = %v", err)
	}
}

// A client that was never given an agent errs instead of crashing, so Stop on a sandbox
// whose boot failed early stays safe.
func TestClientWithoutDial(t *testing.T) {
	var c Client
	if err := c.PowerOff(context.Background()); err == nil {
		t.Fatal("no error")
	}
}

// An agent that starts a command and then never answers cannot hold Exec past the
// request's Timeout plus Grace: the host ends the call itself.
func TestClientExecEndsAtTimeoutPlusGrace(t *testing.T) {
	c := fake(t, func(g net.Conn, _ Request) {
		send(g, Event{Seq: 1, Type: EvStart, PID: 7})
		_, _ = io.Copy(io.Discard, g) // silent until the host closes
	})
	c.Grace = 50 * time.Millisecond
	done := make(chan error, 1)
	go func() {
		_, err := c.Exec(context.Background(), sandbox.ExecRequest{Argv: []string{"x"}, Env: []string{}, Timeout: 50 * time.Millisecond},
			func(sandbox.Event) {})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "no exit") {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("exec waited on a silent agent past its timeout")
	}
}

// timedOut is a connection whose deadline has fired: every read fails as a read past the
// deadline does.
type timedOut struct{ net.Conn }

func (timedOut) Read([]byte) (int, error) { return 0, os.ErrDeadlineExceeded }

// The connection's deadline and the context's timer end at the same time, and on some
// systems the connection wins. The exec error still names the timeout, not the read.
func TestClientExecNamesTheTimeoutWhenTheConnectionEndsFirst(t *testing.T) {
	c := fake(t, func(g net.Conn, _ Request) { _, _ = io.Copy(io.Discard, g) })
	dial := c.Dial
	c.Dial = func(ctx context.Context) (net.Conn, error) {
		conn, err := dial(ctx)
		return timedOut{conn}, err
	}
	c.Grace = 50 * time.Millisecond
	_, err := c.Exec(context.Background(), sandbox.ExecRequest{Argv: []string{"x"}, Env: []string{}, Timeout: 50 * time.Millisecond},
		func(sandbox.Event) {})
	if err == nil || !strings.Contains(err.Error(), "no exit") {
		t.Fatalf("err = %v", err)
	}
}

// A get buffers only what arrives: an agent that announces MaxCopy and sends a few bytes
// costs a few bytes, not MaxCopy.
func TestClientGetGrowsWithTheData(t *testing.T) {
	c := fake(t, func(g net.Conn, _ Request) {
		send(g, Event{Seq: 1, Type: EvData, Size: MaxCopy})
		_, _ = g.Write([]byte("abc"))
	})
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := c.Get(context.Background(), "/work/x")
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("a short file was accepted")
	}
	if grew := after.TotalAlloc - before.TotalAlloc; grew > MaxCopy/4 {
		t.Fatalf("get allocated %d bytes for 3 bytes of data", grew)
	}
	ok := fake(t, func(g net.Conn, _ Request) {
		send(g, Event{Seq: 1, Type: EvData, Size: 3})
		_, _ = g.Write([]byte("abc"))
	})
	if b, err := ok.Get(context.Background(), "/work/x"); err != nil || string(b) != "abc" {
		t.Fatalf("get = %q, %v", b, err)
	}
}
