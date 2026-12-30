package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/inorbithr/ahto/src/internal/capbuf"
)

// flushEvery is how many cat-file commands are sent before a flush (atlas/rfc/0004,
// Listing new objects). It bounds what waits in the pipes on both sides.
const flushEvery = 1000

// ObjectInfo is what cat-file says about an object.
type ObjectInfo struct {
	OID  OID
	Type string
	Size int64
}

// Stream is one `git cat-file --batch-command --buffer` process that reads objects of a
// repository. It is not safe for concurrent use.
type Stream struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	out    *bufio.Reader
	stderr *capbuf.Buffer
	cancel context.CancelFunc
	runner *Runner
	buf    []byte
	closed bool
	// idle stops git when no round starts within the runner's timeout; timedOut says it did.
	idle     *time.Timer
	timedOut atomic.Bool
}

// OpenStream starts a cat-file stream on gitDir. The runner's timeout bounds each round of
// up to 1,000 objects and the wait between rounds, not the stream's whole life: a stream
// read at the pace of its consumer can run for hours (the parse of a large repository did,
// 2026-11-26), and a stream that sits unused that long is stopped.
func (r *Runner) OpenStream(ctx context.Context, gitDir string) (*Stream, error) {
	ctx, cancel := context.WithCancel(ctx)
	args := []string{"cat-file", "--batch-command", "--buffer"}
	// The stream lives as long as its reader and visits objects at random: bound the packs
	// it keeps mapped, so a repository the size of the Linux kernel does not grow it to the
	// size of its pack (a stuck stream was 5.4 GB, #1174). Measured: no slower.
	cmd := r.Command(ctx, gitDir, append([]string{"-c", "core.packedGitLimit=256m", "-c", "core.packedGitWindowSize=32m"}, args...)...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	s := &Stream{cmd: cmd, stdin: stdin, out: bufio.NewReaderSize(stdout, 1<<16), stderr: &capbuf.Buffer{Max: stderrLimit}, cancel: cancel, runner: r}
	cmd.Stderr = s.stderr
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, r.wrap(ctx, err, "", args)
	}
	s.idle = time.AfterFunc(r.timeout, func() {
		s.timedOut.Store(true)
		cancel()
	})
	return s, nil
}

// ErrNotBlob is what Blob answers for an object that is no file.
var ErrNotBlob = errors.New("not a blob")

// TooLargeError is a blob over the size that its reader takes. Its contents were not read.
type TooLargeError struct{ Size, Most int64 }

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("%d bytes is over the limit of %d", e.Size, e.Most)
}

// keptBuffer is the largest buffer that a stream keeps between two calls of Blob.
const keptBuffer = 1 << 20

// Blob is the contents of one blob of at most most bytes, or of any size when most is 0. A larger one is a
// *TooLargeError: git is asked for the size first.
func (s *Stream) Blob(ctx context.Context, id OID, most int64) ([]byte, error) {
	var data []byte
	err := s.Each(ctx, slices.Values([]OID{id}), func(info ObjectInfo) bool { return info.Type == "blob" && (most == 0 || info.Size <= most) },
		func(info ObjectInfo, b []byte) error {
			switch {
			case info.Type != "blob":
				return ErrNotBlob
			case most != 0 && info.Size > most:
				return &TooLargeError{Size: info.Size, Most: most}
			}
			if len(b) > keptBuffer { // the buffer itself: a copy beside it would hold a large file twice
				data, s.buf = b, nil
				return nil
			}
			data = append([]byte{}, b...)
			return nil
		})
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Head is the first bytes of a blob of any size, at most most. The rest is read past and never held.
func (s *Stream) Head(ctx context.Context, id OID, most int64) ([]byte, error) {
	var head []byte
	err := s.round(ctx, "contents", []OID{id}, func(int) error {
		info, err := s.header(id)
		if err != nil {
			return err
		}
		head = make([]byte, min(info.Size, most))
		_, err = io.ReadFull(s.out, head)
		if err == nil {
			_, err = io.CopyN(io.Discard, s.out, info.Size-int64(len(head))+1) // and the newline after it
		}
		if err != nil {
			return s.fail(fmt.Errorf("git: cat-file: reading %s: %w", id, err))
		}
		return nil
	})
	return head, err
}

// Each reads the objects ids names, in order, flushing every 1,000 commands. For each it
// asks for the info first; when want says so it reads the contents too. fn gets the info
// and the contents, or nil contents when want said no. The contents are only valid during
// the call. A missing object is an error that names it.
func (s *Stream) Each(ctx context.Context, ids iter.Seq[OID], want func(ObjectInfo) bool, fn func(ObjectInfo, []byte) error) error {
	batch := make([]OID, 0, flushEvery)
	for id := range ids {
		batch = append(batch, id)
		if len(batch) == flushEvery {
			if err := s.batch(ctx, batch, want, fn); err != nil {
				return err
			}
			batch = batch[:0]
		}
	}
	if len(batch) == 0 {
		return nil
	}
	return s.batch(ctx, batch, want, fn)
}

// batch reads one batch: info for all, then contents for the wanted ones.
func (s *Stream) batch(ctx context.Context, ids []OID, want func(ObjectInfo) bool, fn func(ObjectInfo, []byte) error) error {
	infos := make([]ObjectInfo, len(ids))
	if err := s.round(ctx, "info", ids, func(i int) error {
		var err error
		infos[i], err = s.header(ids[i])
		return err
	}); err != nil {
		return err
	}
	var wanted []OID
	var wantedInfo []ObjectInfo
	for _, info := range infos {
		if want != nil && want(info) {
			wanted = append(wanted, info.OID)
			wantedInfo = append(wantedInfo, info)
			continue
		}
		if err := fn(info, nil); err != nil {
			return err
		}
	}
	return s.round(ctx, "contents", wanted, func(i int) error {
		info, err := s.header(wanted[i])
		if err != nil {
			return err
		}
		if info.Size != wantedInfo[i].Size {
			return fmt.Errorf("git: cat-file: %s changed size from %d to %d bytes", info.OID, wantedInfo[i].Size, info.Size)
		}
		if int64(cap(s.buf)) < info.Size+1 {
			s.buf = make([]byte, info.Size+1)
		}
		b := s.buf[:info.Size+1]
		if _, err := io.ReadFull(s.out, b); err != nil {
			return s.fail(fmt.Errorf("git: cat-file: reading %s: %w", info.OID, err))
		}
		if b[info.Size] != '\n' {
			return s.fail(fmt.Errorf("git: cat-file: %s is not followed by a newline", info.OID))
		}
		return fn(info, b[:info.Size])
	})
}

// round sends one command per id and a flush from a goroutine, so git never blocks on a
// full stdout while ahto writes, and calls read once per id in order.
func (s *Stream) round(ctx context.Context, verb string, ids []OID, read func(i int) error) error {
	if len(ids) == 0 {
		return nil
	}
	if s.closed {
		return errors.New("git: cat-file stream is closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A round gets the whole timeout. Reset after the timer fired does not bring git back:
	// the round then fails on its first read, with the timeout as the reason.
	s.idle.Reset(s.runner.timeout)
	// The writer sets werr, then closes done.
	var werr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		w := bufio.NewWriterSize(s.stdin, 1<<16)
		for _, id := range ids {
			if _, werr = w.WriteString(verb + " " + string(id) + "\n"); werr != nil {
				return
			}
		}
		if _, werr = w.WriteString("flush\n"); werr == nil {
			werr = w.Flush()
		}
	}()
	for i := range ids {
		if err := read(i); err != nil {
			// Unblock the writer: git may have stopped reading. The read error is the one to
			// report; the writer's follows from it. git is stopped, not waited for: with
			// --buffer it sits blocked on a full stdout nobody reads now, and Close alone
			// waited for it until the runner's timeout (a build that ended at its limit held
			// the heavy slot and git's whole working set for minutes, #1174).
			s.cancel()
			_ = s.Close()
			<-done
			return err
		}
	}
	<-done
	if werr != nil {
		return s.fail(fmt.Errorf("git: cat-file: writing commands: %w", werr))
	}
	return nil
}

// header reads one "<oid> <type> <size>" line for want.
func (s *Stream) header(want OID) (ObjectInfo, error) {
	line, err := s.out.ReadString('\n')
	if err != nil {
		return ObjectInfo{}, s.fail(fmt.Errorf("git: cat-file: reading the answer for %s: %w", want, err))
	}
	line = strings.TrimSuffix(line, "\n")
	f := strings.Split(line, " ")
	if len(f) == 2 && (f[1] == "missing" || f[1] == "ambiguous") {
		return ObjectInfo{}, fmt.Errorf("git: cat-file: object %s is %s", want, f[1])
	}
	if len(f) != 3 || f[0] != string(want) {
		return ObjectInfo{}, s.fail(fmt.Errorf("git: cat-file: unexpected answer %q for %s", Redact(line), want))
	}
	size, err := strconv.ParseInt(f[2], 10, 64)
	if err != nil || size < 0 {
		return ObjectInfo{}, s.fail(fmt.Errorf("git: cat-file: bad size in %q", line))
	}
	return ObjectInfo{OID: want, Type: f[1], Size: size}, nil
}

// fail closes the stream and adds git's stderr to err.
func (s *Stream) fail(err error) error {
	cerr := s.Close()
	if msg := strings.TrimSpace(s.stderr.String()); msg != "" {
		err = fmt.Errorf("%w: %s", err, Redact(msg))
		if !s.timedOut.Load() {
			return err
		}
	}
	if cerr != nil && !errors.Is(err, cerr) {
		return fmt.Errorf("%w (%w)", err, cerr)
	}
	return err
}

// Close ends the stream and waits for git.
func (s *Stream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	_ = s.stdin.Close()
	err := s.cmd.Wait()
	s.idle.Stop()
	s.cancel()
	if s.timedOut.Load() {
		err = fmt.Errorf("a round did not start or finish within %s: %w", s.runner.timeout, context.DeadlineExceeded)
	}
	if err != nil {
		code := -1
		if s.cmd.ProcessState != nil {
			code = s.cmd.ProcessState.ExitCode()
		}
		return &Error{Args: []string{"cat-file", "--batch-command", "--buffer"}, ExitCode: code, Stderr: Redact(s.stderr.String()), Err: err}
	}
	return nil
}

// AllObjects lists every object of the repository in pack order, with
// `cat-file --batch-all-objects --unordered`.
func (r *Runner) AllObjects(ctx context.Context, gitDir string, fn func(ObjectInfo) error) error {
	return r.lines(ctx, gitDir, nil, func(line []byte) error {
		f := bytes.Split(line, []byte{' '})
		if len(f) != 3 {
			return fmt.Errorf("git: cat-file --batch-all-objects: unexpected line %q", line)
		}
		size, err := strconv.ParseInt(string(f[2]), 10, 64)
		if err != nil {
			return fmt.Errorf("git: cat-file --batch-all-objects: bad size in %q", line)
		}
		return fn(ObjectInfo{OID: OID(f[0]), Type: string(f[1]), Size: size})
	}, "cat-file", "--batch-all-objects", "--batch-check=%(objectname) %(objecttype) %(objectsize)", "--unordered")
}

// RevListObjects lists the objects reachable from include and not from exclude, with
// `rev-list --objects --no-object-names --stdin`. The ids go on stdin, so no argument
// list grows with the number of tips.
func (r *Runner) RevListObjects(ctx context.Context, gitDir string, include, exclude []OID, fn func(OID) error) error {
	if len(include) == 0 {
		return nil
	}
	var in strings.Builder
	for _, id := range include {
		in.WriteString(string(id) + "\n")
	}
	for _, id := range exclude {
		in.WriteString("^" + string(id) + "\n")
	}
	return r.lines(ctx, gitDir, strings.NewReader(in.String()), func(line []byte) error {
		return fn(OID(line))
	}, "rev-list", "--objects", "--no-object-names", "--stdin")
}

// lines runs git under the runner's timeout and calls fn for each line of stdout, without
// the newline. An error from fn stops git.
func (r *Runner) lines(ctx context.Context, gitDir string, stdin io.Reader, fn func([]byte) error, args ...string) error {
	return r.records(ctx, gitDir, stdin, '\n', fn, args...)
}

// records is lines with sep as the record terminator, for the NUL-terminated output of -z.
func (r *Runner) records(ctx context.Context, gitDir string, stdin io.Reader, sep byte, fn func([]byte) error, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	cmd := r.Command(ctx, gitDir, args...)
	stderr := &capbuf.Buffer{Max: stderrLimit}
	cmd.Stdin, cmd.Stderr = stdin, stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return r.wrap(ctx, err, "", args)
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	if sep != '\n' {
		sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
			if i := bytes.IndexByte(data, sep); i >= 0 {
				return i + 1, data[:i], nil
			}
			if atEOF && len(data) > 0 {
				return len(data), data, nil
			}
			return 0, nil, nil
		})
	}
	var ferr error
	for sc.Scan() {
		if ferr = fn(sc.Bytes()); ferr != nil {
			break
		}
	}
	if ferr == nil {
		ferr = sc.Err()
	}
	if ferr != nil {
		cancel()
		_ = cmd.Wait()
		return ferr
	}
	if err := cmd.Wait(); err != nil {
		return r.wrap(ctx, err, stderr.String(), args)
	}
	return nil
}
