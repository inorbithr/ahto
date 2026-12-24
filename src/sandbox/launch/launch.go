//go:build linux || darwin

package launch

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Run runs one program and returns its exit code, 128 plus the signal for a program a
// signal ended. An error means the program was not started.
func Run(o Options) (int, error) {
	if o.Grace == 0 {
		o.Grace = defaultWait
	}
	if o.AnswerWait == 0 {
		o.AnswerWait = defaultWait
	}
	if o.Warn == nil {
		o.Warn = io.Discard
	}
	// Until a program is started, "no process of the run is left" is simply true.
	started := false
	defer func() { o.Hold.End(!started) }()
	in, out := int(o.In.Fd()), int(o.Out.Fd())
	if !term.IsTerminal(in) || !term.IsTerminal(out) {
		return 0, errors.New("the launcher needs a terminal for its input and output")
	}
	old, err := unix.IoctlGetTermios(in, getTermios)
	if err != nil {
		return 0, fmt.Errorf("terminal: %w", err)
	}
	ptm, pts, name, err := OpenPTY()
	if err != nil {
		return 0, fmt.Errorf("pty: %w", err)
	}
	defer func() { _ = ptm.Close(); _ = pts.Close() }()
	// The program's terminal starts with the settings and size of the outer one.
	if err := unix.IoctlSetTermios(int(pts.Fd()), setTermios, old); err != nil {
		return 0, fmt.Errorf("pty: %w", err)
	}
	resize(in, int(ptm.Fd()))
	argv, env, err := o.Start(name)
	if err != nil {
		return 0, err
	}
	if len(argv) == 0 {
		return 0, errors.New("the provider answered no program")
	}
	path, err := exec.LookPath(argv[0])
	if err != nil {
		return 0, err
	}
	// The program gets 0, 1 and 2 and nothing the launcher's own parent left open.
	if err := closeOnExec(); err != nil {
		return 0, fmt.Errorf("descriptors: %w", err)
	}
	proven := adopt()

	ends := make(chan os.Signal, 4)
	chld := make(chan os.Signal, 1)
	winch := make(chan os.Signal, 1)
	// Without SIGPIPE here a closed outer terminal would end the launcher at its next
	// write, with the run still going. SIGTSTP is only taken so that it does nothing.
	quiet := make(chan os.Signal, 1)
	signal.Notify(ends, unix.SIGHUP, unix.SIGINT, unix.SIGTERM, unix.SIGQUIT)
	signal.Notify(chld, unix.SIGCHLD)
	signal.Notify(winch, unix.SIGWINCH)
	signal.Notify(quiet, unix.SIGPIPE, unix.SIGTSTP)
	defer func() {
		signal.Stop(ends)
		signal.Stop(chld)
		signal.Stop(winch)
		signal.Stop(quiet)
	}()

	c, err := newCopier(in, out, int(ptm.Fd()))
	if err != nil {
		return 0, err
	}
	defer c.close()
	if _, err := term.MakeRaw(in); err != nil {
		return 0, fmt.Errorf("terminal: %w", err)
	}
	restore := func(how uint) error { return unix.IoctlSetTermios(in, how, old) }
	fd := pts.Fd()
	pid, err := syscall.ForkExec(path, argv, &syscall.ProcAttr{ //nolint:gosec // G204: the provider's own start line
		Dir:   o.Dir,
		Env:   env,
		Files: []uintptr{fd, fd, fd},
		Sys:   &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0},
	})
	if err != nil {
		_ = restore(setTermiosFlush)
		return 0, fmt.Errorf("start %s: %w", strconv.Quote(path), err)
	}
	started = true
	_ = pts.Close()
	run := &processes{pid: pid}
	c.start()

running:
	for !run.exited {
		select {
		case <-chld:
			run.reap()
		case <-winch:
			resize(in, int(ptm.Fd()))
		case <-ends:
			break running
		case <-c.gone:
			break running
		}
	}

	// Every process of the run first, then the pty, then the terminal.
	clear := run.stop(o.Grace, proven, func() {
		c.say("\r\nahto: a process of this run does not end; the terminal stays with the launcher\r\n")
	})
	o.Hold.End(clear)
	drained := c.finish()
	_ = ptm.Close()
	if drained {
		giveBack(in, out, o.AnswerWait)
		err = restore(setTermiosFlush)
	} else {
		// The outer terminal takes no output: waiting for it would never end.
		err = errors.Join(restore(setTermios), flushInput(in))
	}
	if err != nil {
		_, _ = fmt.Fprintf(o.Warn, "ahto: the terminal's modes are not restored: %v\n", err)
	}
	if !clear {
		_, _ = fmt.Fprintln(o.Warn, "ahto: cannot tell whether a process of this run is still alive")
	}
	return run.code(), nil
}

// resize gives the program's terminal the size of the outer one; the kernel then tells
// the program.
func resize(outer, ptm int) {
	if ws, err := unix.IoctlGetWinsize(outer, unix.TIOCGWINSZ); err == nil {
		_ = unix.IoctlSetWinsize(ptm, unix.TIOCSWINSZ, ws)
	}
}

// closeOnExec marks every descriptor from 3 on close-on-exec.
func closeOnExec() error {
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if fd, err := strconv.Atoi(e.Name()); err == nil && fd > 2 {
			unix.CloseOnExec(fd)
		}
	}
	return nil
}

// processes are the run's: the program and whatever it started.
type processes struct {
	pid    int
	exited bool
	status syscall.WaitStatus
}

// reap collects every child that has ended and says whether no child is left.
func (p *processes) reap() (none bool) {
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
		switch {
		case errors.Is(err, syscall.EINTR):
		case errors.Is(err, syscall.ECHILD):
			return true
		case err != nil || pid <= 0:
			return false
		case pid == p.pid:
			p.exited, p.status = true, ws
		}
	}
}

// code is the exit code a shell would give the program's end.
func (p *processes) code() int {
	switch {
	case !p.exited:
		return 1
	case p.status.Signaled():
		return 128 + int(p.status.Signal())
	}
	return p.status.ExitStatus()
}

// queryNumbers are three different mode numbers no terminal knows: high in the 16 bits a
// terminal keeps, and below 65535, which larger numbers are cut to.
func queryNumbers() (n [3]int, err error) {
	for i := 0; i < len(n); {
		v, err := rand.Int(rand.Reader, big.NewInt(65535-20000))
		if err != nil {
			return n, err
		}
		n[i] = 20000 + int(v.Int64())
		if i == 0 || n[i] != n[0] && (i == 1 || n[i] != n[1]) {
			i++
		}
	}
	return n, nil
}
