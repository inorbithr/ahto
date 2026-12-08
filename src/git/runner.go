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
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/internal/capbuf"
)

// Runner starts git processes with ahto's environment and config. It is safe for
// concurrent use; each call starts its own process.
type Runner struct {
	binary   string
	env      []string
	config   []string
	timeout  time.Duration
	settings Settings
	target   Target

	// login is the login git gets, found the first time the remote asked for one and
	// kept for every later call. search lets one caller look for it at a time.
	mu     sync.Mutex
	login  *Login
	search sync.Mutex

	// graphs holds a graphTry per mirror, so two blames of a mirror with no commit-graph
	// write it once (EnsureCommitGraph).
	graphs sync.Map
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
	raiseOpenFiles()
	if s.Binary == "" {
		s.Binary = "git"
	}
	if s.Timeout <= 0 {
		s.Timeout = DefaultTimeout
	}
	fetchGate.setLimit(s.MaxFetches)
	return &Runner{
		binary:   s.Binary,
		env:      buildEnv(os.Environ(), s, t),
		config:   configArgs(s, t),
		timeout:  s.Timeout,
		settings: s,
		target:   t,
	}, nil
}

// LoginSource names where the login in use came from ("GH_TOKEN", "gh", ...), or is
// empty when the remote has not asked for one.
func (r *Runner) LoginSource() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.login == nil {
		return ""
	}
	return r.login.Source
}

// canLogin reports whether git may be given a login for the target: https, or http
// when allowed. ssh logs in with the user's keys and agent.
func (r *Runner) canLogin() bool { return r.target.Scheme == "https" || r.target.Scheme == "http" }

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
	env := slices.Clone(r.env)
	r.mu.Lock()
	if l := r.login; l != nil {
		// The helper reads the login from the environment, so it never shows in ps.
		full = append(full, "-c", "credential.helper="+loginHelper)
		env = append(env, "AHTO_GIT_HOST="+r.target.Host, "AHTO_GIT_USERNAME="+l.Username, "AHTO_GIT_PASSWORD="+l.Password)
	}
	r.mu.Unlock()
	if gitDir != "" {
		full = append(full, "--git-dir="+gitDir)
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, r.binary, full...) //nolint:gosec // the binary is from the settings; arguments are a list, never a shell line
	cmd.Env = env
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
//
// When an https remote asks for a login, or refuses the one in use, and stdin is nil,
// Run looks for one (Settings.Logins) and runs git again with each until the remote
// takes one, which is then kept for the runner's later calls. When none works it
// returns a *LoginError that says what was tried and how to sign in.
func (r *Runner) Run(ctx context.Context, gitDir string, stdin io.Reader, args ...string) ([]byte, error) {
	r.mu.Lock()
	used := r.login
	r.mu.Unlock()
	out, err := r.run(ctx, gitDir, stdin, nil, args...)
	if err == nil || ctx.Err() != nil {
		return out, err
	}
	if !r.canLogin() {
		if h := sshHint(errStderr(err), r.target.Host); h != "" && r.target.Scheme == "ssh" {
			err = fmt.Errorf("%w\n  %s", err, h)
		}
		return out, err
	}
	if stdin != nil || !NeedsLogin(err) {
		return out, err
	}
	return r.withLogin(ctx, used, err, func() ([]byte, error) { return r.run(ctx, gitDir, nil, nil, args...) })
}

// RunEnv is Run for work in a local repository that needs a variable of its own, such as
// GIT_INDEX_FILE for a throwaway index. env holds NAME=value pairs added to the runner's
// environment for this call only. It never looks for a login.
func (r *Runner) RunEnv(ctx context.Context, gitDir string, stdin io.Reader, env []string, args ...string) ([]byte, error) {
	return r.run(ctx, gitDir, stdin, env, args...)
}

// withLogin finds a login the remote takes and runs again with it. used is the login
// the failed call had; first is its error.
func (r *Runner) withLogin(ctx context.Context, used *Login, first error, again func() ([]byte, error)) ([]byte, error) {
	r.search.Lock()
	defer r.search.Unlock()
	r.mu.Lock()
	current := r.login
	r.mu.Unlock()
	if current != used {
		// Another call found a login while this one waited: try it first.
		if out, err := again(); err == nil || !NeedsLogin(err) {
			return out, err
		}
	}
	lerr := &LoginError{Remote: r.target.Host + r.target.Path, Err: first, target: r.target}
	refused := map[string]bool{}
	if used != nil {
		refused[used.Username+"\x00"+used.Password] = true
	}
	for f := range r.settings.Logins(ctx, r.target) {
		l := f.Login
		switch {
		case l == nil:
			lerr.Tried = append(lerr.Tried, f)
			continue
		case strings.ContainsAny(l.Username+l.Password, "\r\n"):
			lerr.Tried = append(lerr.Tried, Found{Source: f.Source, Note: "the login holds a line break, git cannot take it"})
			continue
		case refused[l.Username+"\x00"+l.Password]:
			lerr.Tried = append(lerr.Tried, Found{Source: f.Source, Note: noteRefused})
			continue
		}
		r.setLogin(l)
		out, err := again()
		if err == nil || !NeedsLogin(err) {
			return out, err
		}
		if ctx.Err() != nil {
			return out, err
		}
		refused[l.Username+"\x00"+l.Password] = true
		lerr.Tried = append(lerr.Tried, Found{Source: f.Source, Note: noteRefused})
		lerr.Err = err
	}
	r.setLogin(nil)
	return nil, lerr
}

func (r *Runner) setLogin(l *Login) {
	r.mu.Lock()
	r.login = l
	r.mu.Unlock()
}

// errStderr is the stderr of a git error, or "".
func errStderr(err error) string {
	if e, ok := errors.AsType[*Error](err); ok {
		return e.Stderr
	}
	return ""
}

func (r *Runner) run(ctx context.Context, gitDir string, stdin io.Reader, env []string, args ...string) ([]byte, error) {
	out, _, err := r.runCapped(ctx, gitDir, stdin, env, 0, args...)
	return out, err
}

// RunCapped is Run that keeps at most max bytes of stdout (max must be above 0): when git
// prints more it is stopped, never read to its end, and truncated is true with the first
// max bytes returned and no error. It never looks for a login, so it is for a local mirror.
func (r *Runner) RunCapped(ctx context.Context, gitDir string, max int, args ...string) (out []byte, truncated bool, err error) {
	if max <= 0 {
		return nil, false, errors.New("git: RunCapped needs a positive cap")
	}
	return r.runCapped(ctx, gitDir, nil, nil, max, args...)
}

// stopWriter keeps up to max bytes and, on the first byte past them, calls stop (which
// ends the git command) and drops the rest.
type stopWriter struct {
	buf  bytes.Buffer
	max  int
	hit  bool
	stop context.CancelFunc
}

func (w *stopWriter) Write(p []byte) (int, error) {
	if w.hit {
		return len(p), nil
	}
	if room := w.max - w.buf.Len(); len(p) > room {
		w.buf.Write(p[:room])
		w.hit = true
		w.stop()
		return len(p), nil
	}
	return w.buf.Write(p)
}

// runCapped runs git; with max above 0 stdout is cut as RunCapped says.
func (r *Runner) runCapped(ctx context.Context, gitDir string, stdin io.Reader, env []string, max int, args ...string) ([]byte, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	cmd := r.Command(ctx, gitDir, args...)
	cmd.Env = append(cmd.Env, env...)
	var stdout bytes.Buffer
	var out io.Writer = &stdout
	capped := &stopWriter{max: max, stop: cancel}
	if max > 0 {
		out = capped
	}
	stderr := &capbuf.Buffer{Max: stderrLimit}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, out, stderr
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
	if capped.hit {
		return capped.buf.Bytes(), true, nil
	}
	if max > 0 {
		stdout = capped.buf
	}
	if err != nil {
		return stdout.Bytes(), false, r.wrap(ctx, err, stderr.String(), args)
	}
	return stdout.Bytes(), false, nil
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
