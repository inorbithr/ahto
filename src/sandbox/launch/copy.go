//go:build linux || darwin

package launch

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/unix"
)

// chunk is the most one read of the byte copy takes.
const chunk = 32 << 10

// drainWait bounds what is read after the run's processes are stopped, and how long the
// outer terminal may take to accept it.
const drainWait = time.Second

// copier copies the bytes between the outer terminal (in, out) and the run's pty (ptm),
// one loop each way. The loops wait in poll, so each can be told to stop while the other
// side says nothing: nothing of them reads the outer terminal once finish has returned.
type copier struct {
	in, out, ptm    int
	stopR, stopW    *os.File
	gone            chan struct{} // the outer terminal is gone
	inDone, outDone chan struct{}
}

func newCopier(in, out, ptm int) (*copier, error) {
	if err := unix.SetNonblock(ptm, true); err != nil {
		return nil, err
	}
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	return &copier{
		in: in, out: out, ptm: ptm, stopR: r, stopW: w,
		gone: make(chan struct{}, 2), inDone: make(chan struct{}), outDone: make(chan struct{}),
	}, nil
}

func (c *copier) start() {
	go c.input()
	go c.output()
}

func (c *copier) close() { _, _ = c.stopR.Close(), c.stopW.Close() }

func (c *copier) lost() {
	select {
	case c.gone <- struct{}{}:
	default:
	}
}

// finish stops both loops, the output one after what the pty still holds is written, and
// says whether the outer terminal took it.
func (c *copier) finish() bool {
	_ = c.stopW.Close() // readable end of file for every poll below
	deadline := time.After(2 * drainWait)
	for _, done := range []chan struct{}{c.inDone, c.outDone} {
		select {
		case <-done:
		case <-deadline:
			return false
		}
	}
	return true
}

// say writes a line of the launcher's own to the outer terminal while the run goes on.
func (c *copier) say(s string) { _, _ = unix.Write(c.out, []byte(s)) }

// wait polls fd for events, or the stop pipe. It answers whether fd is ready and whether
// stop was asked; both can be.
func wait(fds []unix.PollFd, timeout int) (ready, stopped bool) {
	for {
		_, err := unix.Poll(fds, timeout)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return false, true
		}
		return fds[0].Revents != 0, len(fds) > 1 && fds[1].Revents != 0
	}
}

// input copies what is typed to the program.
func (c *copier) input() {
	defer close(c.inDone)
	buf := make([]byte, chunk)
	stop := int32(c.stopR.Fd())
	from := []unix.PollFd{{Fd: int32(c.in), Events: unix.POLLIN}, {Fd: stop, Events: unix.POLLIN}}
	to := []unix.PollFd{{Fd: int32(c.ptm), Events: unix.POLLOUT}, {Fd: stop, Events: unix.POLLIN}}
	for {
		if _, stopped := wait(from, -1); stopped {
			return
		}
		n, err := unix.Read(c.in, buf)
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
			continue
		}
		if n <= 0 {
			c.lost()
			return
		}
		if !writeAll(c.ptm, buf[:n], to) {
			return
		}
	}
}

// writeAll writes b to fds[0], waiting for room. It returns false when stop was asked;
// bytes a closed pty does not take are dropped.
func writeAll(fd int, b []byte, fds []unix.PollFd) bool {
	for len(b) > 0 {
		n, err := unix.Write(fd, b)
		switch {
		case n > 0:
			b = b[n:]
		case errors.Is(err, unix.EINTR):
		case errors.Is(err, unix.EAGAIN):
			if _, stopped := wait(fds, -1); stopped {
				return false
			}
		default:
			return true
		}
	}
	return true
}

// output copies what the program writes to the outer terminal. Once that terminal takes
// nothing, the program's output is still read, so it does not block the program.
func (c *copier) output() {
	defer close(c.outDone)
	buf := make([]byte, chunk)
	stop := int32(c.stopR.Fd())
	from := []unix.PollFd{{Fd: int32(c.ptm), Events: unix.POLLIN}, {Fd: stop, Events: unix.POLLIN}}
	to := []unix.PollFd{{Fd: int32(c.out), Events: unix.POLLOUT}}
	lost := false
	var until time.Time
	timeout := -1
	for {
		_, stopped := wait(from, timeout)
		if stopped && until.IsZero() {
			// Drain what the pty still holds, and do not wait for more.
			until, from, timeout = time.Now().Add(drainWait), from[:1], 10
		}
		more, idle := pass(c.out, c.ptm, buf, to)
		if !more && !lost {
			lost = true
			c.lost()
		}
		switch {
		case !until.IsZero() && (idle || time.Now().After(until)):
			return
		case idle:
			// No process holds the pty open just now: poll answers at once, so rest.
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// pass copies one chunk from src to dst: the hot path of the launcher. ok is false when
// dst takes no more, idle when src has nothing to read.
func pass(dst, src int, buf []byte, to []unix.PollFd) (ok, idle bool) {
	n, err := unix.Read(src, buf)
	if n <= 0 {
		return true, !errors.Is(err, unix.EINTR)
	}
	for b := buf[:n]; len(b) > 0; {
		w, err := unix.Write(dst, b)
		switch {
		case w > 0:
			b = b[w:]
		case errors.Is(err, unix.EINTR):
		case errors.Is(err, unix.EAGAIN):
			wait(to, -1)
		default:
			return false, false
		}
	}
	return true, false
}
