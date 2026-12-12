package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/lake/lakedir"
)

// `ahto serve --background` (-b) starts the same server again as a detached process, waits
// until it answers /healthz and returns. `ahto serve --stop` ends it. The pid file and the
// log live in the state folder, one pair per port, so a second background server on the
// same port, or on the same lake folder, is refused with the PID of the one running.

// serveStopTimeout is how long --stop waits for the server to leave after SIGTERM.
const serveStopTimeout = 30 * time.Second

// serveLogMax is the size at which a start moves the log to serve-<port>.log.1 (one old
// file is kept) and begins a new one.
const serveLogMax = 10 << 20

// serveExe and serveArgv say what is started again: this binary with its own arguments.
// A test points them at its own helper process.
var (
	serveExe  = os.Executable
	serveArgv = func() []string { return os.Args[1:] }
)

// serveRecord is the pid file: one line each of PID, listen address and lake folder.
type serveRecord struct {
	PID    int
	Listen string
	Data   string // the lake folder
}

func serveStateDir() (string, error) {
	d := lakedir.State()
	if d == "" {
		return "", errors.New("serve: neither XDG_STATE_HOME nor HOME is set, so there is no place for the pid file and the log")
	}
	return d, nil
}

func servePidPath(dir string, port string) string { return filepath.Join(dir, "serve-"+port+".pid") }
func serveLogPath(dir string, port string) string { return filepath.Join(dir, "serve-"+port+".log") }

// rotateServeLog moves the log at path to path+".1", replacing an older one, when it is
// larger than max bytes. A failure is ignored: the log then just keeps growing.
func rotateServeLog(path string, max int64) {
	if fi, err := os.Stat(path); err == nil && fi.Size() > max {
		_ = os.Rename(path, path+".1")
	}
}

func readServeRecord(path string) (serveRecord, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return serveRecord{}, err
	}
	f := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
	if len(f) < 3 {
		return serveRecord{}, fmt.Errorf("%s is not a pid file", path)
	}
	pid, err := strconv.Atoi(f[0])
	if err != nil || pid <= 0 {
		return serveRecord{}, fmt.Errorf("%s is not a pid file", path)
	}
	return serveRecord{PID: pid, Listen: f[1], Data: f[2]}, nil
}

// serveStartWindow is how long a server may take to start answering. Inside it a live PID is
// trusted; after it the server must answer /healthz, or the PID is taken as recycled.
const serveStartWindow = 10 * time.Minute

// serveLive is whether the pid file at path still stands for a running ahto server. A bare
// PID is not enough: after a crash or a reboot the number may belong to another process.
func serveLive(ctx context.Context, path string, r serveRecord) bool {
	if !processAlive(r.PID) {
		return false
	}
	if healthy(ctx, "http://"+r.Listen) {
		return true
	}
	fi, err := os.Stat(path)
	return err == nil && time.Since(fi.ModTime()) < serveStartWindow
}

// lakeKey is a lake folder in one spelling, so a relative path, an absolute one and a
// symlink to it compare equal.
func lakeKey(p string) string {
	if p == "" {
		return ""
	}
	if a, err := filepath.Abs(p); err == nil {
		p = a
	}
	if e, err := filepath.EvalSymlinks(p); err == nil {
		p = e
	}
	return p
}

// runningServe is the live background server on port or on data, if any. A pid file whose
// process is gone is stale and removed.
func runningServe(ctx context.Context, dir, port, data string) (serveRecord, bool) {
	files, _ := filepath.Glob(filepath.Join(dir, "serve-*.pid"))
	for _, f := range files {
		r, err := readServeRecord(f)
		if err != nil || !serveLive(ctx, f, r) {
			_ = os.Remove(f)
			continue
		}
		_, p, _ := net.SplitHostPort(r.Listen)
		if p == port || (data != "" && lakeKey(r.Data) == lakeKey(data)) {
			return r, true
		}
	}
	return serveRecord{}, false
}

// removeIfPID removes the pid file only while it still names pid, so a failed start never
// deletes the file of a server that won the same port.
func removeIfPID(path string, pid int) {
	if r, err := readServeRecord(path); err == nil && r.PID == pid {
		_ = os.Remove(path)
	}
}

// serveAddr is the port the server would listen on, and the base URL to reach it.
func serveAddr(ctx context.Context, cmd *ucli.Command) (port, base string, err error) {
	base, err = gatewayBase(ctx, cmd)
	if err != nil {
		return "", "", err
	}
	_, port, err = net.SplitHostPort(strings.TrimPrefix(base, "http://"))
	if err != nil || port == "0" {
		return "", "", errors.New("serve: --background, --stop and --status need a fixed port in --listen (not 0)")
	}
	return port, base, nil
}

// withoutBackground is args without -b and --background, after the serve word.
func withoutBackground(args []string) []string {
	out := make([]string, 0, len(args))
	seenServe := false
	for _, a := range args {
		if seenServe && (a == "-b" || a == "--background" || strings.HasPrefix(a, "--background=")) {
			continue
		}
		if a == "serve" {
			seenServe = true
		}
		out = append(out, a)
	}
	return out
}

// serveBackground starts the server detached, waits for it to answer, and prints where.
func serveBackground(ctx context.Context, cmd *ucli.Command) error {
	port, base, err := serveAddr(ctx, cmd)
	if err != nil {
		return err
	}
	dir, err := serveStateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	cfg, _ := config.FromContext[Settings](ctx)
	data := cfg.Lake.Dir
	if r, ok := runningServe(ctx, dir, port, data); ok {
		return fmt.Errorf("serve: a background server already runs (PID %d, %s, lake %s); stop it with `ahto serve --stop`", r.PID, r.Listen, r.Data)
	}
	exe, err := serveExe()
	if err != nil {
		return err
	}
	logPath := serveLogPath(dir, port)
	rotateServeLog(logPath, serveLogMax)
	logFrom := int64(0) // the log is appended, so a failed start shows only its own lines
	if fi, err := os.Stat(logPath); err == nil {
		logFrom = fi.Size()
	}
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = lf.Close() }()
	// The child outlives this command, so it is not tied to ctx.
	child := exec.CommandContext(context.WithoutCancel(ctx), exe, //nolint:gosec // this binary again, with its own arguments
		withoutBackground(serveArgv())...)
	child.Stdout, child.Stderr = lf, lf // stdin stays nil: /dev/null
	detach(child)
	if err := child.Start(); err != nil {
		return err
	}
	exited := make(chan struct{})
	go func() { _ = child.Wait(); close(exited) }() // also reaps it, so a stopped server leaves no zombie
	pid := child.Process.Pid
	pidPath := servePidPath(dir, port)
	rec := fmt.Sprintf("%d\n%s\n%s\n", pid, strings.TrimPrefix(base, "http://"), data)
	// O_EXCL: of two starts racing for one port only one writes the pid file.
	pf, err := os.OpenFile(pidPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err == nil {
		_, err = pf.WriteString(rec)
		if cerr := pf.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		_ = child.Process.Kill()
		<-exited
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("serve: another start is under way on port %s (see %s)", port, pidPath)
		}
		_ = os.Remove(pidPath)
		return err
	}
	fail := func(why string) error {
		_ = child.Process.Kill()
		<-exited
		removeIfPID(pidPath, pid)
		return fmt.Errorf("serve: %s; the log %s ends:\n%s", why, logPath, logTail(logPath, logFrom))
	}
	// The port opens at once unless --warm-wait keeps it closed while the heads load, so wait that long and more.
	deadline := time.After(cmd.Duration("warm-wait") + 30*time.Second)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-exited:
			removeIfPID(pidPath, pid)
			return fmt.Errorf("serve: the server exited at start; the log %s ends:\n%s", logPath, logTail(logPath, logFrom))
		case <-deadline:
			return fail("the server did not answer in time")
		case <-ctx.Done():
			return fail("stopped while waiting")
		case <-tick.C:
			if healthy(ctx, base) {
				_, err := fmt.Fprintf(cmd.Root().Writer, "ahto serve is listening on %s (PID %d)\nlog: %s\nstop: ahto serve --stop\n", strings.TrimPrefix(base, "http://"), pid, logPath)
				return err
			}
		}
	}
}

// healthy is whether the gateway at base answers /healthz.
func healthy(ctx context.Context, base string) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
	if err != nil {
		return false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = res.Body.Close() }()
	_, _ = io.Copy(io.Discard, res.Body)
	return res.StatusCode == http.StatusOK
}

// verboseHealth is what the gateway at base says at /healthz?verbose.
func verboseHealth(ctx context.Context, base string) (h struct {
	RestartsRecent  int    `json:"restarts_recent"`
	LastUncleanStop string `json:"last_unclean_stop"`
}, ok bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz?verbose", nil)
	if err != nil {
		return h, false
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return h, false
	}
	defer func() { _ = res.Body.Close() }()
	return h, res.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&h) == nil
}

// logTail is the last lines of the log from byte offset from, the start of this run.
func logTail(path string, from int64) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	if from > 0 && from <= int64(len(b)) {
		b = b[from:]
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.Join(lines[max(0, len(lines)-15):], "\n")
}

// serveStop ends the background server on the port: SIGTERM (a kill on Windows), then
// waits for it to leave.
func serveStop(ctx context.Context, cmd *ucli.Command) error {
	port, _, err := serveAddr(ctx, cmd)
	if err != nil {
		return err
	}
	dir, err := serveStateDir()
	if err != nil {
		return err
	}
	pidPath := servePidPath(dir, port)
	r, ok := liveServeRecord(ctx, pidPath)
	if !ok {
		return fmt.Errorf("serve: no background server on port %s", port)
	}
	if err := terminate(r.PID); err != nil {
		return err
	}
	deadline := time.Now().Add(serveStopTimeout)
	for processAlive(r.PID) {
		if time.Now().After(deadline) {
			return fmt.Errorf("serve: PID %d did not stop in %s", r.PID, serveStopTimeout)
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = os.Remove(pidPath)
	_, err = fmt.Fprintf(cmd.Root().Writer, "stopped ahto serve (PID %d)\n", r.PID)
	return err
}

// liveServeRecord is the record at pidPath when it stands for a running server; else the
// stale file is removed.
func liveServeRecord(ctx context.Context, pidPath string) (serveRecord, bool) {
	r, err := readServeRecord(pidPath)
	if err != nil || !serveLive(ctx, pidPath, r) {
		_ = os.Remove(pidPath)
		return serveRecord{}, false
	}
	return r, true
}

// serveStatus prints the PID, address and uptime of the background server on the port, or
// returns an error (exit code 1) when there is none. The pid file is written at start, so
// its age is the uptime.
func serveStatus(ctx context.Context, cmd *ucli.Command) error {
	port, _, err := serveAddr(ctx, cmd)
	if err != nil {
		return err
	}
	dir, err := serveStateDir()
	if err != nil {
		return err
	}
	pidPath := servePidPath(dir, port)
	r, ok := liveServeRecord(ctx, pidPath)
	if !ok {
		return fmt.Errorf("serve: no background server on port %s", port)
	}
	up := time.Duration(0)
	if fi, err := os.Stat(pidPath); err == nil {
		up = time.Since(fi.ModTime()).Round(time.Second)
	}
	_, err = fmt.Fprintf(cmd.Root().Writer, "ahto serve is running on %s (PID %d, up %s, lake %s)\nlog: %s\n", r.Listen, r.PID, up, r.Data, serveLogPath(dir, port))
	if err != nil {
		return err
	}
	// The restart record, from the server itself (/healthz?verbose). A loop shows here.
	if h, ok := verboseHealth(ctx, "http://"+r.Listen); ok {
		_, err = fmt.Fprintf(cmd.Root().Writer, "restarts_recent: %d\nlast_unclean_stop: %s\n", h.RestartsRecent, orNone(h.LastUncleanStop))
	}
	return err
}
