package wire

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"time"

	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/sandbox"
)

// Client is the host's side of the protocol. Each call dials a fresh connection to the
// agent. Everything the agent sends is checked: lines are bounded, sequence numbers must
// count up from 1, output chunks must fit ChunkSize and files MaxCopy. The agent runs in
// the guest, so a broken answer is an error, never a crash or an unbounded read.
type Client struct {
	// Dial connects to the agent's port.
	Dial func(ctx context.Context) (net.Conn, error)
	// Grace is how long past an exec's Timeout the client waits for the exit before it
	// closes the connection itself. Zero means ExecGrace.
	Grace time.Duration
}

// ExecGrace is the default Grace: the agent kills a command at its Timeout, and the host
// gives it this long to say so before it stops waiting.
const ExecGrace = 5 * time.Second

// ExitKilled is the exit code the agent reports for a command it killed at its Timeout:
// the guest sends SIGKILL, and a signalled exit is 128 plus the signal.
const ExitKilled = 137

// Ping asks the agent for its hello and checks the protocol version.
func (c *Client) Ping(ctx context.Context) error {
	conn, r, err := c.open(ctx, Request{Op: OpPing})
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	ev, err := next(r, 1)
	if err != nil {
		return err
	}
	if ev.Type != EvHello || ev.Msg != Version {
		return fmt.Errorf("wire: agent answered ping with %s %q, not hello %q", ev.Type, ev.Msg, Version)
	}
	return nil
}

// PowerOff asks the guest to power off and returns once the agent agreed. The VM ends
// shortly after; the caller waits for that on the host.
func (c *Client) PowerOff(ctx context.Context) error {
	conn, r, err := c.open(ctx, Request{Op: OpPowerOff})
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	ev, err := next(r, 1)
	switch {
	case err != nil:
		return err
	case ev.Type == EvError:
		return fmt.Errorf("wire: poweroff: %s", ev.Msg)
	case ev.Type != EvDone:
		return fmt.Errorf("wire: agent answered poweroff with %s", ev.Type)
	}
	return nil
}

// Exec runs req in the guest and emits its events in order. It returns the exit code once
// the agent sent it. Ending ctx closes the connection, and the agent then kills the
// command and every process it started. A request with a Timeout also ends on the host
// at Timeout plus Grace, so a guest that never answers cannot hold the call open.
func (c *Client) Exec(ctx context.Context, req sandbox.ExecRequest, emit func(sandbox.Event)) (int, error) {
	if err := req.Validate(); err != nil {
		return 0, err
	}
	if req.Timeout > 0 {
		grace := c.Grace
		if grace <= 0 {
			grace = ExecGrace
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeoutCause(ctx, req.Timeout+grace,
			fmt.Errorf("wire: exec: no exit from the agent %s after the %s timeout", grace, req.Timeout))
		defer cancel()
	}
	conn, r, err := c.open(ctx, Request{
		Op: OpExec, Argv: req.Argv, Env: req.Env, Dir: req.Dir,
		UID: req.UID, GID: req.GID, TimeoutMS: req.Timeout.Milliseconds(),
	})
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	started := false
	for seq := uint64(1); ; seq++ {
		ev, err := next(r, seq)
		if err != nil {
			// The connection's deadline is the context's, and either timer may fire first.
			// A read that hit it waits for the context, so the error names the cause.
			if _, ok := ctx.Deadline(); ok && errors.Is(err, os.ErrDeadlineExceeded) {
				<-ctx.Done()
			}
			if ctx.Err() != nil {
				return 0, context.Cause(ctx)
			}
			return 0, err
		}
		out := sandbox.Event{Source: "guest", Time: time.Unix(0, ev.TimeNS)}
		switch {
		case ev.Type == EvError:
			return 0, fmt.Errorf("wire: exec: %s", words.Clip(ev.Msg, 200))
		case ev.Type == EvStart && !started:
			started = true
			out.Type, out.PID = sandbox.EventStart, ev.PID
		case (ev.Type == EvStdout || ev.Type == EvStderr) && started:
			if len(ev.Data) > ChunkSize {
				return 0, fmt.Errorf("wire: exec: output chunk of %d bytes, over %d", len(ev.Data), ChunkSize)
			}
			out.Type, out.Data = sandbox.EventStdout, ev.Data
			if ev.Type == EvStderr {
				out.Type = sandbox.EventStderr
			}
		case ev.Type == EvExit && started:
			out.Type, out.Code = sandbox.EventExit, ev.Code
			emit(out)
			return ev.Code, nil
		default:
			return 0, fmt.Errorf("wire: exec: unexpected %s event", words.Clip(ev.Type, 200))
		}
		emit(out)
	}
}

// Put writes data to path in the guest with mode.
func (c *Client) Put(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	if int64(len(data)) > MaxCopy {
		return fmt.Errorf("wire: put: %d bytes, over the %d limit", len(data), MaxCopy)
	}
	conn, r, err := c.open(ctx, Request{Op: OpPut, Path: path, Mode: uint32(mode.Perm()), Size: int64(len(data))})
	if err != nil {
		return err
	}
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	// The agent may refuse before it read the data, so the data goes out while the answer
	// is read; closing the connection ends a write the agent no longer reads.
	wrote := make(chan error, 1)
	go func() {
		_, err := conn.Write(data)
		wrote <- err
	}()
	ev, err := next(r, 1)
	_ = conn.Close()
	werr := <-wrote
	switch {
	case err != nil && werr != nil:
		return fmt.Errorf("wire: put: %w", werr)
	case err != nil:
		return err
	case ev.Type == EvError:
		return fmt.Errorf("wire: put %s: %s", path, words.Clip(ev.Msg, 200))
	case ev.Type != EvDone:
		return fmt.Errorf("wire: put: unexpected %s event", words.Clip(ev.Type, 200))
	}
	return nil
}

// Get reads the file at path in the guest.
func (c *Client) Get(ctx context.Context, path string) ([]byte, error) {
	conn, r, err := c.open(ctx, Request{Op: OpGet, Path: path})
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	ev, err := next(r, 1)
	switch {
	case err != nil:
		return nil, err
	case ev.Type == EvError:
		return nil, fmt.Errorf("wire: get %s: %s", path, words.Clip(ev.Msg, 200))
	case ev.Type != EvData:
		return nil, fmt.Errorf("wire: get: unexpected %s event", words.Clip(ev.Type, 200))
	case ev.Size < 0 || ev.Size > MaxCopy:
		return nil, fmt.Errorf("wire: get: size %d is outside 0 to %d", ev.Size, MaxCopy)
	}
	// The buffer grows with what arrives, capped at the size the agent announced, so a
	// claimed size costs nothing until the bytes are really sent.
	b, err := io.ReadAll(io.LimitReader(r, ev.Size))
	if err != nil {
		return nil, fmt.Errorf("wire: get %s: %w", path, err)
	}
	if int64(len(b)) != ev.Size {
		return nil, fmt.Errorf("wire: get %s: %d of %d bytes: %w", path, len(b), ev.Size, io.ErrUnexpectedEOF)
	}
	return b, nil
}

// open dials, sets ctx's deadline on the connection and sends req.
func (c *Client) open(ctx context.Context, req Request) (net.Conn, *bufio.Reader, error) {
	if c.Dial == nil {
		return nil, nil, fmt.Errorf("wire: %s: the client has no agent to dial", req.Op)
	}
	conn, err := c.Dial(ctx)
	if err != nil {
		return nil, nil, err
	}
	if d, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(d)
	}
	if err := Write(conn, req); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("wire: %s: %w", req.Op, err)
	}
	return conn, NewReader(conn), nil
}

// next reads one event and checks that it is number seq.
func next(r *bufio.Reader, seq uint64) (Event, error) {
	var ev Event
	if err := Read(r, &ev); err != nil {
		if errors.Is(err, io.EOF) {
			return ev, errors.New("wire: the agent closed the connection")
		}
		return ev, err
	}
	if ev.Seq != seq {
		return ev, fmt.Errorf("wire: event number %d, want %d", ev.Seq, seq)
	}
	return ev, nil
}
