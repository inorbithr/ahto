package cli

import (
	"context"
	"fmt"
	"github.com/inorbithr/ahto/src/safego"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// RestartGateway (atlas/rfc/0011): `ahto serve` stops the way a signal stops it, which
// drains the calls in flight and closes the lake and the stores, and then starts the same
// program again in the same process (exec). The process id stays, so systemd, Docker,
// launchd and the pid file of `serve --background` keep tracking one process and need no
// restart policy of their own.

// restartMinUptime is how long a gateway runs before it takes a restart request, so a
// loop of calls cannot make a loop of restarts.
const restartMinUptime = 5 * time.Second

// restartMinGap is the least time between two restarts. exec starts the clock of the new
// process over, so the time of the last restart is carried across the exec in
// restartedEnv; a gateway that restarted less than this ago refuses another.
const restartMinGap = 60 * time.Second

// restartedEnv carries the unix time (seconds) of the last restart across the exec. It is
// the one channel the program already uses to pass state to the process it becomes: the
// environment (the other is the pid file of serve --background, which names the process,
// not the time).
const restartedEnv = "AHTO_RESTARTED_AT"

// restartDelay is how long the gateway waits after answering before it begins to stop,
// so the reply is on the wire first.
var restartDelay = 200 * time.Millisecond

// restarter is the restart of one `ahto serve`, carried in the context of its gateway.
type restarter struct {
	cancel     context.CancelFunc // ends serve, as a signal does
	started    time.Time
	last       time.Time // the last restart, carried across the exec; zero for a first start
	supervisor string
	blocked    string // why a restart cannot be done here, "" when it can
	requested  atomic.Bool
}

type restarterKey struct{}

// newRestarter reads what runs this process from the environment and the files around it.
func newRestarter(cancel context.CancelFunc) *restarter {
	return &restarter{
		cancel:     cancel,
		started:    time.Now(),
		last:       restartedAt(os.Getenv),
		supervisor: detectSupervisor(os.Getenv, runtime.GOOS, fileExists, isBackgroundServe),
		blocked:    restartBlocked(runtime.GOOS, selfPath),
	}
}

// restartedAt reads the time of the last restart a previous process of this one left in
// its environment; zero when there is none or it is not a past time.
func restartedAt(env func(string) string) time.Time {
	n, err := strconv.ParseInt(env(restartedEnv), 10, 64)
	if err != nil || n <= 0 {
		return time.Time{}
	}
	t := time.Unix(n, 0)
	if t.After(time.Now()) {
		return time.Time{}
	}
	return t
}

// withRestartedAt is env with the restart time set to now, the old value replaced.
func withRestartedAt(env []string, now time.Time) []string {
	out := make([]string, 0, len(env)+1)
	for _, e := range env {
		if !strings.HasPrefix(e, restartedEnv+"=") {
			out = append(out, e)
		}
	}
	return append(out, restartedEnv+"="+strconv.FormatInt(now.Unix(), 10))
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil } //nolint:gosec // paths are the user's own (config folder, settings file)

// detectSupervisor names what runs the gateway from facts the process has: systemd sets
// INVOCATION_ID for every unit, Kubernetes sets KUBERNETES_SERVICE_HOST in a pod, a
// container has /.dockerenv or a container variable, launchd sets XPC_SERVICE_NAME to the
// job's label (a login shell has "0"), and `serve --background` leaves a pid file naming
// this process. Anything else is a process someone started in a terminal.
func detectSupervisor(env func(string) string, goos string, exists func(string) bool, background func() bool) string {
	switch {
	case env("INVOCATION_ID") != "":
		return "systemd"
	case env("KUBERNETES_SERVICE_HOST") != "":
		return "kubernetes"
	case exists("/.dockerenv") || env("container") != "":
		return "docker"
	case goos == "darwin" && env("XPC_SERVICE_NAME") != "" && env("XPC_SERVICE_NAME") != "0":
		return "launchd"
	case background():
		return "background"
	}
	return "foreground"
}

// isBackgroundServe says whether a pid file of `serve --background` names this process.
func isBackgroundServe() bool {
	dir, err := serveStateDir()
	if err != nil {
		return false
	}
	files, _ := filepath.Glob(filepath.Join(dir, "serve-*.pid"))
	for _, f := range files {
		if r, err := readServeRecord(f); err == nil && r.PID == os.Getpid() {
			return true
		}
	}
	return false
}

// selfPath is the program to start again. A binary replaced on disk since the start shows
// as "<path> (deleted)" on Linux: the path is then the new one, which is what an upgrade
// wants.
func selfPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe = strings.TrimSuffix(exe, " (deleted)")
	if _, err := os.Stat(exe); err != nil {
		return "", err
	}
	return exe, nil
}

// restartBlocked says why the process cannot be started again in place, or "".
func restartBlocked(goos string, self func() (string, error)) string {
	if goos == "windows" {
		return "Windows cannot replace a running program: restart the service or the process by hand"
	}
	if _, err := self(); err != nil {
		return "the program file is gone, so it cannot start again: " + err.Error()
	}
	return ""
}

// Request begins the restart for person (the caller's id, "" for none) over surface, and
// returns what supervises the gateway. The first call arms it; a call while it restarts
// does nothing more. Within restartMinUptime of the start, or restartMinGap of the last
// restart, it is refused.
func (r *restarter) Request(person, surface string) (string, error) {
	if r.requested.Load() {
		return r.supervisor, nil
	}
	left := restartMinUptime - time.Since(r.started)
	if !r.last.IsZero() {
		left = max(left, restartMinGap-time.Since(r.last))
	}
	if left > 0 {
		return "", status.Errorf(codes.ResourceExhausted, "settings: the gateway restarted or started a moment ago; try again in %d seconds", int(left.Seconds())+1)
	}
	if !r.requested.CompareAndSwap(false, true) {
		return r.supervisor, nil
	}
	log.Info().Str("supervisor", r.supervisor).Str("person", person).Str("surface", surface).Msg("restart asked for: the gateway stops, then starts again in this process")
	delay := restartDelay // read here: a test changes it between runs
	safego.Go("restart gateway", func() {
		time.Sleep(delay)
		r.cancel()
	})
	return r.supervisor, nil
}

// restarterFrom is the restarter serve put in ctx; nil for a gateway that is not
// `ahto serve`.
func restarterFrom(ctx context.Context) *restarter {
	r, _ := ctx.Value(restarterKey{}).(*restarter)
	return r
}

// restartNow starts this program again in this process, after serve has stopped and
// closed everything. It returns only when that failed.
func restartNow() error {
	exe, err := selfPath()
	if err != nil {
		return fmt.Errorf("restart: %w", err)
	}
	return fmt.Errorf("restart: %w", execSelf(exe, os.Args, withRestartedAt(os.Environ(), time.Now())))
}

// restartable wraps serve's action: the gateway it runs may be restarted (RestartGateway),
// which ends serve cleanly and then starts the program again. --stdio, --stop, --status
// and --background run as they are.
func restartable(serve func(context.Context, *ucli.Command) error) func(context.Context, *ucli.Command) error {
	return func(ctx context.Context, cmd *ucli.Command) error {
		if cmd.Bool("stop") || cmd.Bool("status") || cmd.Bool("background") || cmd.Bool("stdio") {
			return serve(ctx, cmd)
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		rs := newRestarter(cancel)
		err := serve(context.WithValue(ctx, restarterKey{}, rs), cmd)
		if err == nil && rs.requested.Load() {
			return restartNow()
		}
		return err
	}
}
