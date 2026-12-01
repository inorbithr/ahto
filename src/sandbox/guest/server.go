//go:build unix

// Package guest is the agent that runs inside a sandbox: PID 1 of the guest (Init), and
// the server that answers the host over vsock (Server). The server runs commands with
// exactly the environment the host sends, streams their output, and moves files in and
// out. The protocol is src/sandbox/wire.
//
// The host does not trust what the agent says, and the agent does not trust the
// commands it runs: every command runs in a group of its own (a cgroup on Linux) that is
// killed when the command ends, times out or the host goes away.
package guest

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/internal/procgroup"
	"github.com/inorbithr/ahto/src/sandbox"
	"github.com/inorbithr/ahto/src/sandbox/wire"
)

// DefaultDir is the working directory of a command that names none.
const DefaultDir = "/work"

// Server answers the host's requests, one per connection.
type Server struct {
	// Dir replaces DefaultDir. Tests set it.
	Dir string
	// Cgroups is a cgroup v2 directory. When set, every command runs in a cgroup of its
	// own below it, and ending the command kills the whole cgroup, so not even a process
	// that left the command's process group survives. When empty, the command's process
	// group is killed instead.
	Cgroups string
	// PowerOff powers the guest off. It runs after the answer went out. Without it a
	// poweroff request fails.
	PowerOff func()
}

// Conn is one connection from the host.
type Conn interface {
	io.ReadWriteCloser
}

// Handle serves the one request conn carries and closes conn.
func (s *Server) Handle(conn Conn) {
	defer func() { _ = conn.Close() }()
	r := wire.NewReader(conn)
	w := &events{w: conn}
	var req wire.Request
	if err := wire.Read(r, &req); err != nil {
		w.fail(err)
		return
	}
	switch req.Op {
	case wire.OpPing:
		_ = w.send(wire.Event{Type: wire.EvHello, Msg: wire.Version})
	case wire.OpPut:
		if err := put(r, req); err != nil {
			w.fail(err)
			return
		}
		_ = w.send(wire.Event{Type: wire.EvDone})
	case wire.OpGet:
		if err := get(w, req); err != nil {
			w.fail(err)
		}
	case wire.OpExec:
		s.exec(r, w, req)
	case wire.OpPowerOff:
		if s.PowerOff == nil {
			w.fail(errors.New("this agent cannot power off"))
			return
		}
		_ = w.send(wire.Event{Type: wire.EvDone})
		_ = conn.Close()
		s.PowerOff()
	default:
		w.fail(fmt.Errorf("unknown op %q", req.Op))
	}
}

// events writes numbered events; exec writes from several goroutines.
type events struct {
	mu  sync.Mutex
	w   io.Writer
	seq uint64
	err error
}

func (e *events) send(ev wire.Event) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.err != nil {
		return e.err
	}
	e.seq++
	ev.Seq = e.seq
	ev.TimeNS = time.Now().UnixNano()
	e.err = wire.Write(e.w, ev)
	return e.err
}

func (e *events) fail(err error) { _ = e.send(wire.Event{Type: wire.EvError, Msg: err.Error()}) }

// put writes the bytes after the request to req.Path through a temporary file, so a
// reader never sees half a file. The file gets the owner of its directory, so a file
// copied into a user's directory belongs to that user.
func put(r *bufio.Reader, req wire.Request) error {
	p, err := sandbox.CleanPath(req.Path)
	if err != nil {
		return err
	}
	if req.Size < 0 || req.Size > wire.MaxCopy {
		return fmt.Errorf("size %d is outside 0 to %d", req.Size, wire.MaxCopy)
	}
	dir, name := path.Split(p)
	root, err := openDir(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	st, err := root.Stat(".")
	if err != nil {
		return err
	}
	f, err := atomicfile.Create(root, name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Abort() }()
	if n, err := io.CopyN(f, r, req.Size); err != nil {
		return fmt.Errorf("read %d of %d bytes: %w", n, req.Size, err)
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok && os.Geteuid() == 0 {
		if err := f.Chown(int(sys.Uid), int(sys.Gid)); err != nil {
			return err
		}
	}
	if err := f.Chmod(fs.FileMode(req.Mode).Perm()); err != nil {
		return err
	}
	return f.Commit()
}

// get sends the regular file at req.Path: a data event with its size, then its bytes.
func get(w *events, req wire.Request) error {
	p, err := sandbox.CleanPath(req.Path)
	if err != nil {
		return err
	}
	dir, name := path.Split(p)
	root, err := openDir(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	lst, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !lst.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", p)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(lst, st) {
		return fmt.Errorf("%s changed while it was opened", p)
	}
	if st.Size() > wire.MaxCopy {
		return fmt.Errorf("%s is %d bytes, over the %d limit", p, st.Size(), wire.MaxCopy)
	}
	if err := w.send(wire.Event{Type: wire.EvData, Size: st.Size()}); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	// A file that shrank since the stat ends the copy short; the host sees the
	// connection close before the size it was promised and fails the get.
	_, err = io.CopyN(w.w, f, st.Size())
	return err
}

// openDir opens the directory dir without following a symbolic link anywhere on the
// way. The agent runs as root and the commands it runs do not, so a link a command
// planted in its own directory must not turn a copy into a write to, or a read of, a
// place the command cannot reach itself. Each step opens a root confined to the
// directory before it and checks that it opened the directory it looked at, so a link
// swapped in between fails.
func openDir(dir string) (*os.Root, error) {
	root, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(strings.Trim(dir, "/"), "/") {
		if name == "" {
			continue
		}
		next, err := step(root, name)
		_ = root.Close()
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", dir, err)
		}
		root = next
	}
	return root, nil
}

func step(root *os.Root, name string) (*os.Root, error) {
	lst, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !lst.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", name)
	}
	next, err := root.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	st, err := next.Stat(".")
	if err != nil || !os.SameFile(lst, st) {
		_ = next.Close()
		return nil, fmt.Errorf("%s changed while it was opened", name)
	}
	return next, nil
}

// exec runs req and streams its events. The command ends, together with every process it
// started, when it exits, when its timeout passes, or when the host closes the
// connection.
func (s *Server) exec(r *bufio.Reader, w *events, req wire.Request) {
	er := sandbox.ExecRequest{Argv: req.Argv, Env: req.Env, Dir: req.Dir, UID: req.UID, GID: req.GID,
		Timeout: time.Duration(req.TimeoutMS) * time.Millisecond}
	if er.Env == nil {
		er.Env = []string{} // JSON drops an empty list; the host validated it
	}
	if err := er.Validate(); err != nil {
		w.fail(err)
		return
	}
	prog, err := lookPath(er.Argv[0], er.Env)
	if err != nil {
		w.fail(err)
		return
	}
	cmd := &exec.Cmd{Path: prog, Args: er.Argv, Env: er.Env, Dir: er.Dir}
	if cmd.Dir == "" {
		cmd.Dir = s.Dir
		if cmd.Dir == "" {
			cmd.Dir = DefaultDir
		}
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		w.fail(err)
		return
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		_, _ = outR.Close(), outW.Close()
		w.fail(err)
		return
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	procgroup.Own(cmd)
	if er.UID != 0 || er.GID != 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: er.UID, Gid: er.GID, Groups: []uint32{}}
	}
	g, err := s.start(cmd)
	_, _ = outW.Close(), errW.Close()
	if err != nil {
		_, _ = outR.Close(), errR.Close()
		w.fail(err)
		return
	}
	defer g.release()
	var once sync.Once
	kill := func() { once.Do(g.kill) }
	if err := w.send(wire.Event{Type: wire.EvStart, PID: cmd.Process.Pid}); err != nil {
		kill()
	}
	if er.Timeout > 0 {
		t := time.AfterFunc(er.Timeout, kill)
		defer t.Stop()
	}
	// The host sends nothing after the request; a read that ends means it went away.
	go func() {
		_, _ = io.Copy(io.Discard, r)
		kill()
	}()
	var readers sync.WaitGroup
	for _, o := range []struct {
		r  *os.File
		ty string
	}{{outR, wire.EvStdout}, {errR, wire.EvStderr}} {
		readers.Go(func() {
			defer func() { _ = o.r.Close() }()
			buf := make([]byte, wire.ChunkSize)
			for {
				n, err := o.r.Read(buf)
				if n > 0 && w.send(wire.Event{Type: o.ty, Data: buf[:n]}) != nil {
					kill()
				}
				if err != nil {
					return
				}
			}
		})
	}
	_ = cmd.Wait()
	kill() // whatever the command left running, and the writers of its pipes
	readers.Wait()
	_ = w.send(wire.Event{Type: wire.EvExit, Code: exitCode(cmd.ProcessState)})
}

func exitCode(ps *os.ProcessState) int {
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

// lookPath finds prog in the PATH of env, not of the agent: the command's environment
// is all it has.
func lookPath(prog string, env []string) (string, error) {
	if strings.Contains(prog, "/") {
		return prog, nil
	}
	pathVar := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			pathVar = v
		}
	}
	for _, dir := range filepath.SplitList(pathVar) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, prog)
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Mode().Perm()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("%s: %w in the command's PATH", prog, exec.ErrNotFound)
}

// group is the set of processes one command runs in.
type group interface {
	kill()    // kills every process in the group
	release() // waits for the group to empty and frees it
}

// pgroup is the command's process group.
type pgroup struct{ pid int }

func (g pgroup) kill()    { _ = procgroup.Signal(g.pid, syscall.SIGKILL) }
func (g pgroup) release() {}

// start starts cmd in a group of its own.
func (s *Server) start(cmd *exec.Cmd) (group, error) {
	if s.Cgroups != "" {
		return startCgroup(cmd, s.Cgroups)
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return pgroup{cmd.Process.Pid}, nil
}
