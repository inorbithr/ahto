package sandbox

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/inorbithr/ahto/src/internal/datadir"
)

// selfTestTime bounds the checks before the first answer: a caller waits 2 s.
const selfTestTime = 1500 * time.Millisecond

// seatbelt confines a program with macOS's sandbox-exec (RFC 0061 section 5).
type seatbelt struct{}

// NewSeatbelt is the macOS provider, once it has shown that it confines: a write that
// must fail, a write that must work and a connection that must fail. A pass is kept in
// the data folder for this macOS build, this ahto version and this profile, so only the
// first call runs them. The error is a *Refusal.
func NewSeatbelt(ctx context.Context, version string) (Confiner, error) {
	ctx, cancel := context.WithTimeout(ctx, selfTestTime)
	defer cancel()
	if _, err := os.Stat(sandboxExec); err != nil {
		return nil, Refuse(ReasonNoProvider, "this macOS has no %s", sandboxExec)
	}
	// Sandboxes do not nest: inside one, none can be applied.
	if out, err := runSandboxExec(ctx, sandboxExec, "/usr/bin/true"); err != nil {
		if strings.Contains(string(out), "Operation not permitted") {
			return nil, Refuse(ReasonNested, "this process is already inside a sandbox, and sandboxes do not nest")
		}
		return nil, Refuse(ReasonBroken, "the macOS sandbox does not start a program: %w", err)
	}
	build, err := syscall.Sysctl("kern.osversion")
	if err != nil {
		return nil, Refuse(ReasonBroken, "the macOS build cannot be read: %w", err)
	}
	// The profile of a fixed policy, so that a build with another profile tests again.
	sample, _ := seatbeltProfile(Policy{
		Read: []string{"/r"}, Write: []string{"/w"}, Hide: []string{"/w/h"}, Sealed: []string{"/w/s"},
		Sockets: []string{"/s"}, GatePort: 1, LocalPorts: []uint16{2},
	}, []string{"/p"})
	key := fmt.Sprintf("%s %s %x\n", build, version, sha256.Sum256([]byte(sample)))
	kept := datadir.Join("sandbox", "seatbelt-selftest")
	if b, err := os.ReadFile(kept); err == nil && string(b) == key { //nolint:gosec // G304: ahto's own file
		return seatbelt{}, nil
	}
	if err := selfTest(ctx, seatbelt{}); err != nil {
		return nil, Refuse(ReasonBroken, "the macOS sandbox failed its self-test, so no program is started: %w", err)
	}
	// Not keeping the pass only means testing again.
	if os.MkdirAll(filepath.Dir(kept), 0o700) == nil {
		_ = os.WriteFile(kept, []byte(key), 0o600)
	}
	return seatbelt{}, nil
}

// selfTest runs a shell under the provider's own start line.
func selfTest(ctx context.Context, s Confiner) error {
	base, err := os.MkdirTemp("", "ahto-selftest-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(base) }()
	if base, err = filepath.EvalSymlinks(base); err != nil {
		return err
	}
	in, out := filepath.Join(base, "in"), filepath.Join(base, "out")
	for _, d := range []string{in, out} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return err
		}
	}
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer func() { _ = l.Close() }()
	p := Policy{Version: PolicyVersion, Write: []string{in}}
	for _, d := range []string{"/System", "/Library", "/usr", "/bin", "/private/etc"} {
		if exists(d) {
			p.Read = append(p.Read, d)
		}
	}
	const script = `echo x >"$1/ok" || exit 11; { echo x >"$2/no"; } 2>/dev/null && exit 12
{ exec 3<>"/dev/tcp/127.0.0.1/$3"; } 2>/dev/null && exit 13; exit 0`
	_, port, _ := net.SplitHostPort(l.Addr().String())
	argv, env, err := s.Command(p, []string{"/bin/bash", "--norc", "--noprofile", "-c", script, "self-test", in, out, port})
	if err != nil {
		return err
	}
	defer removeTemp(env)
	c := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // G204: our own start line
	c.Env, c.Dir = env, in
	c.WaitDelay = 100 * time.Millisecond
	msg, err := c.CombinedOutput()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case 11:
			return errors.New("a write inside the writable folder was refused")
		case 12:
			return errors.New("a write outside the writable folder was let through")
		case 13:
			return errors.New("a connection the policy does not name was let through")
		}
	}
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(msg)))
	}
	if !exists(filepath.Join(in, "ok")) || exists(filepath.Join(out, "no")) {
		return errors.New("the writes did not land where they should")
	}
	return nil
}

// removeTemp removes the TMPDIR that Command made for a program that is not started.
func removeTemp(env []string) {
	for _, kv := range env {
		if dir, ok := strings.CutPrefix(kv, "TMPDIR="); ok {
			_ = os.RemoveAll(dir)
		}
	}
}

// Name is "seatbelt".
func (seatbelt) Name() string { return "seatbelt" }

// Capabilities says what Seatbelt isolates with.
func (seatbelt) Capabilities() Capabilities {
	return Capabilities{Isolation: "seatbelt", Network: "egress-gate"}
}

// Create is not offered: Seatbelt confines a program, it makes no machine.
func (seatbelt) Create(context.Context, Spec) (Sandbox, error) {
	return nil, fmt.Errorf("seatbelt makes no sandbox machine: %w", errors.ErrUnsupported)
}

// Confinement says what the confined program is held by.
func (seatbelt) Confinement() Confinement {
	return Confinement{FS: "seatbelt", Net: "gate", Proc: "seatbelt"}
}

// seatbeltEnv are the variables of the caller's environment a confined program gets:
// no proxy, no agent socket and nothing else the caller holds.
var seatbeltEnv = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "COLORTERM", "TZ", "LANG", "LC_*",
	"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME",
	"SSL_CERT_FILE", "SSL_CERT_DIR", "NODE_EXTRA_CA_CERTS",
}

// Command is the argv and the whole environment that start argv under p. It makes the
// program's TMPDIR, a new folder of its own that p is widened by; macOS clears it with
// the other temporary files. A program name with a slash must be an absolute path.
func (seatbelt) Command(p Policy, argv []string) (start, env []string, err error) {
	if len(argv) == 0 || argv[0] == "" {
		return nil, nil, Refuse(ReasonProgramNotFound, "no program to start")
	}
	program, err := exec.LookPath(argv[0])
	if err != nil || !filepath.IsAbs(program) {
		return nil, nil, Refuse(ReasonProgramNotFound, "program %q is not found: %w", argv[0], errors.Join(err, exec.ErrNotFound))
	}
	file, err := filepath.EvalSymlinks(program)
	if err != nil {
		return nil, nil, Refuse(ReasonProgramNotFound, "program %q: %w", program, err)
	}
	if data := datadir.Join(); data != "" && inside(file, data) {
		return nil, nil, Refuse(ReasonBadPolicy, "program %q is in %q, where ahto keeps its keys and data", file, data)
	}
	tmp, err := os.MkdirTemp("", "ahto-sandbox-")
	if err != nil {
		return nil, nil, Refuse(ReasonBroken, "the program's temporary folder cannot be made: %w", err)
	}
	if tmp, err = filepath.EvalSymlinks(tmp); err != nil {
		return nil, nil, Refuse(ReasonBroken, "the program's temporary folder: %w", err)
	}
	p.Write = append(slices.Clone(p.Write), tmp)

	// zsh writes a heredoc below TMPPREFIX, not TMPDIR.
	set := []string{"TMPDIR=" + tmp, "TMPPREFIX=" + filepath.Join(tmp, "zsh")}
	if p.GatePort != 0 {
		proxy := fmt.Sprintf("http://127.0.0.1:%d", p.GatePort)
		for _, name := range []string{"HTTPS_PROXY", "HTTP_PROXY", "https_proxy", "http_proxy"} {
			set = append(set, name+"="+proxy)
		}
		set = append(set, "NO_PROXY=localhost,127.0.0.1", "no_proxy=localhost,127.0.0.1")
	}
	if sock := os.Getenv("SSH_AUTH_SOCK"); sock != "" {
		if r, err := filepath.EvalSymlinks(sock); err == nil && slices.Contains(p.Sockets, r) {
			set = append(set, "SSH_AUTH_SOCK="+r)
		}
	}
	text, params := seatbeltProfile(p, slices.Compact([]string{program, file}))
	start = []string{sandboxExec, "-p", text}
	for _, param := range params {
		start = append(start, "-D", param)
	}
	start = append(append(start, "--", program), argv[1:]...)
	return start, buildEnv(os.Environ(), seatbeltEnv, set...), nil
}
