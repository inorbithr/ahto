package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Runner starts git processes with ahto's environment and config. It is safe for
// concurrent use; each call starts its own process.
type Runner struct {
	binary  string
	env     []string
	config  []string
	timeout time.Duration
}

// killDelay is how long a cancelled git process group has between SIGTERM and SIGKILL.
const killDelay = 10 * time.Second

// stderrLimit bounds the stderr kept for an error message.
const stderrLimit = 64 << 10

// NewRunner returns a runner for the target. It refuses an http target unless
// allow_http is set and a file target unless allow_local is set.
func NewRunner(s Settings, t Target) (*Runner, error) {
	switch t.Scheme {
	case "", "https", "ssh", "git":
	case "http":
		if !s.AllowHTTP {
			return nil, errors.New("git: http:// remotes are off; set lake.git.allow_http to allow them")
		}
	case "file":
		if !s.AllowLocal {
			return nil, errors.New("git: local paths are off; set lake.git.allow_local to allow them")
		}
	default:
		return nil, fmt.Errorf("git: scheme %q is not one of %v", t.Scheme, Schemes)
	}
	if s.Binary == "" {
		s.Binary = "git"
	}
	if s.Timeout <= 0 {
		s.Timeout = DefaultTimeout
	}
	return &Runner{
		binary:  s.Binary,
		env:     buildEnv(os.Environ(), s, t),
		config:  configArgs(s, t),
		timeout: s.Timeout,
	}, nil
}

// Binary is the git program the runner starts.
func (r *Runner) Binary() string { return r.binary }

// Timeout bounds one command; a caller that keeps a process open (a cat-file stream)
// applies it itself.
func (r *Runner) Timeout() time.Duration { return r.timeout }

// Command returns a git command with the runner's environment and config, in its own
// process group, run with gitDir as --git-dir when it is not empty. Cancelling ctx sends
// SIGTERM to the group and, 10 s later, kills the process.
func (r *Runner) Command(ctx context.Context, gitDir string, args ...string) *exec.Cmd {
	full := slices.Clone(r.config)
	if gitDir != "" {
		full = append(full, "--git-dir="+gitDir)
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, r.binary, full...) //nolint:gosec // the binary is from the settings; arguments are a list, never a shell line
	cmd.Env = slices.Clone(r.env)
	// A neutral working directory: git must not discover a repository from ahto's own.
	cmd.Dir = neutralDir()
	cmd.WaitDelay = killDelay
	setProcessGroup(cmd)
	return cmd
}

// Error is a git command that failed. Its text holds the redacted arguments and stderr.
type Error struct {
	// Args are the git arguments after the -c settings, redacted.
	Args []string
	// ExitCode is the exit status, or -1 when git did not exit by itself.
	ExitCode int
	// Stderr is what git printed, redacted and cut to 64 KiB.
	Stderr string
	// Err is the underlying error.
	Err error
}

func (e *Error) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("git %s: %s", strings.Join(e.Args, " "), msg)
}

func (e *Error) Unwrap() error { return e.Err }

// ExitCode returns the exit status of a git error, or -1 when err is not one.
func ExitCode(err error) int {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.ExitCode
	}
	return -1
}

// Run runs git to the end under the runner's timeout and returns its stdout. stdin may
// be nil.
func (r *Runner) Run(ctx context.Context, gitDir string, stdin io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	cmd := r.Command(ctx, gitDir, args...)
	var stdout bytes.Buffer
	stderr := &limitedBuffer{max: stderrLimit}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, &stdout, stderr
	var pw *progressWriter
	if fn := progressFrom(ctx); fn != nil {
		pw = &progressWriter{fn: fn, rest: stderr}
		cmd.Stderr = pw
	}
	err := cmd.Run()
	if pw != nil {
		pw.flush(0)
	}
	if ctx.Err() != nil {
		killGroup(cmd)
	}
	if err != nil {
		return stdout.Bytes(), r.wrap(ctx, err, stderr.String(), args)
	}
	return stdout.Bytes(), nil
}

// wrap turns an exec error into an *Error.
func (r *Runner) wrap(ctx context.Context, err error, stderr string, args []string) error {
	code := -1
	if ee, ok := errors.AsType[*exec.ExitError](err); ok && ee.Exited() {
		code = ee.ExitCode()
	}
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("timed out after %s: %w", r.timeout, ctx.Err())
		} else {
			err = ctx.Err()
		}
	}
	red := make([]string, len(args))
	for i, a := range args {
		red[i] = Redact(a)
	}
	return &Error{Args: red, ExitCode: code, Stderr: Redact(stderr), Err: err}
}

// limitedBuffer keeps the first max bytes written to it and drops the rest.
type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }
