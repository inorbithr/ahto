//go:build linux || darwin

package launch

import (
	"bytes"
	"errors"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// reset undoes what a program may have left on in the outer terminal. First CAN and ST,
// which end a half-sent control sequence, so nothing after them is swallowed.
const reset = "\x18\x1b\\" +
	"\x0f\x1b(B\x1b)B\x1b[0m" + // character set and attributes
	"\x1b[<99u\x1b[=0u" + // keyboard protocol of the screen it is on
	"\x1b7\x1b[?1049l\x1b[?1047l\x1b[?47l" + // alternate screen; the save keeps the cursor where it is otherwise
	"\x1b[<99u\x1b[=0u\x1b[>4;0m" + // keyboard protocol of the main screen
	"\x1b[?9l\x1b[?1000l\x1b[?1001l\x1b[?1002l\x1b[?1003l" + // mouse reports
	"\x1b[?1005l\x1b[?1006l\x1b[?1015l\x1b[?1016l" +
	"\x1b[?1004l\x1b[?2004l\x1b[?2026l" + // focus, bracketed paste, synchronized output
	"\x1b[?1l\x1b>" + // application cursor and keypad keys
	"\x1b7\x1b[r\x1b8" + // scroll region, which moves the cursor
	"\x1b[?7h\x1b[?25h" // wrap, cursor shown

// giveBack cleans the outer terminal and then reads away what the program made it answer:
// three mode queries with numbers the program cannot know go out, and everything is read
// and discarded until their three answers arrive back to back, or time is over.
func giveBack(in, out int, limit time.Duration) {
	n, err := queryNumbers()
	if err != nil {
		_, _ = unix.Write(out, []byte(reset))
		return
	}
	send, want := reset, ""
	for _, v := range n {
		send += fmt.Sprintf("\x1b[?%d$p", v)
		want += fmt.Sprintf("\x1b[?%d;0$y", v)
	}
	deadline := time.Now().Add(limit)
	to := []unix.PollFd{{Fd: int32(out), Events: unix.POLLOUT}}
	for b := []byte(send); len(b) > 0; {
		if ready, _ := wait(to, left(deadline)); !ready {
			return
		}
		w, err := unix.Write(out, b)
		if w <= 0 && err != nil {
			return
		}
		b = b[max(w, 0):]
	}
	readUntil(in, []byte(want), deadline)
}

// readUntil reads and discards until want was read, keeping no more than it needs.
func readUntil(fd int, want []byte, deadline time.Time) bool {
	buf := make([]byte, 4<<10)
	var tail []byte
	from := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for time.Now().Before(deadline) {
		if ready, _ := wait(from, left(deadline)); !ready {
			return false
		}
		n, err := unix.Read(fd, buf)
		if errors.Is(err, unix.EINTR) || errors.Is(err, unix.EAGAIN) {
			continue
		}
		if n <= 0 {
			return false // the terminal is gone
		}
		tail = append(tail, buf[:n]...)
		if bytes.Contains(tail, want) {
			return true
		}
		if drop := len(tail) - len(want); drop > 0 {
			tail = tail[:copy(tail, tail[drop:])]
		}
	}
	return false
}

// left is the milliseconds to deadline, for poll.
func left(deadline time.Time) int {
	return int(max(time.Until(deadline).Milliseconds(), 0))
}
