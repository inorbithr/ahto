package cli

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"bytes"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/protocol"
)

// What runs the gateway is read from facts the process has.
func TestDetectSupervisor(t *testing.T) {
	none := func(string) bool { return false }
	no := func() bool { return false }
	for _, c := range []struct {
		name, goos, want string
		env              map[string]string
		docker, bg       bool
	}{
		{"systemd", "linux", "systemd", map[string]string{"INVOCATION_ID": "x"}, false, false},
		{"kubernetes", "linux", "kubernetes", map[string]string{"KUBERNETES_SERVICE_HOST": "10.0.0.1"}, true, false},
		{"docker file", "linux", "docker", nil, true, false},
		{"podman", "linux", "docker", map[string]string{"container": "podman"}, false, false},
		{"launchd", "darwin", "launchd", map[string]string{"XPC_SERVICE_NAME": "dev.ahto"}, false, false},
		{"mac terminal", "darwin", "foreground", map[string]string{"XPC_SERVICE_NAME": "0"}, false, false},
		{"background", "linux", "background", nil, false, true},
		{"foreground", "linux", "foreground", nil, false, false},
	} {
		exists := none
		if c.docker {
			exists = func(p string) bool { return p == "/.dockerenv" }
		}
		bg := no
		if c.bg {
			bg = func() bool { return true }
		}
		if got := detectSupervisor(func(k string) string { return c.env[k] }, c.goos, exists, bg); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRestartBlocked(t *testing.T) {
	ok := func() (string, error) { return "/bin/ahto", nil }
	gone := func() (string, error) { return "", context.Canceled }
	if restartBlocked("linux", ok) != "" || restartBlocked("windows", ok) == "" || restartBlocked("linux", gone) == "" {
		t.Error("restartBlocked: linux with a program file is the only one that restarts")
	}
}

// runRestart builds the gateway as `ahto serve` does, with rs as its restarter (nil for a
// gateway not run by serve) and public as AHTO_PUBLIC, and hands its router to check.
func runRestart(t *testing.T, rs *restarter, public string, check func(h http.Handler)) {
	t.Helper()
	runGateway(t, rs, public, func(g *protocol.Gateway) { check(g.Router()) })
}

// runGateway builds the gateway as `ahto serve` does and hands it to check.
func runGateway(t *testing.T, rs *restarter, public string, check func(g *protocol.Gateway)) {
	t.Helper()
	runGatewayOn(t, rs, public, t.TempDir(), check)
}

// runGatewayOn is runGateway over the lake folder the test gives.
func runGatewayOn(t *testing.T, rs *restarter, public, lakeDir string, check func(g *protocol.Gateway)) {
	t.Helper()
	t.Setenv(EnvPrefix+"PUBLIC", public)
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, cmd *ucli.Command) error {
			if rs != nil {
				ctx = context.WithValue(ctx, restarterKey{}, rs)
			}
			g, _, closeAll, err := gateway(ctx, cmd, nil, nil)
			if err != nil {
				return err
			}
			defer closeAll()
			check(g)
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--lake", lakeDir}); err != nil {
		t.Fatal(err)
	}
}

// RestartGateway through the router as `ahto serve` builds it: an unsupported process is
// refused with a reason, a public gateway is refused, and an allowed restart answers
// before serve is asked to stop; a second call restarts once.
func TestRestartGateway(t *testing.T) {
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)
	defer func(d time.Duration) { restartDelay = d }(restartDelay)
	restartDelay = 50 * time.Millisecond

	run := runRestart
	post := func(t *testing.T, h http.Handler, out any) int {
		return callPath(t, h, http.MethodPost, "/v1/settings/restart", "{}", out)
	}

	// Not run by `ahto serve` (no restarter in the context).
	run(t, nil, "", func(h http.Handler) {
		var list settingsList
		call(t, h, http.MethodGet, "", &list)
		if list.CanRestart || list.RestartBlockedReason == "" {
			t.Errorf("a gateway not run by serve can restart: %+v", list)
		}
		if code := post(t, h, nil); code != http.StatusPreconditionFailed && code != http.StatusBadRequest {
			t.Errorf("not run by serve answered %d", code)
		}
	})

	// A platform that cannot restart in place.
	stopped := make(chan struct{})
	cancel := func() { close(stopped) }
	run(t, &restarter{cancel: cancel, started: time.Now().Add(-time.Hour), supervisor: "foreground", blocked: "no way"}, "", func(h http.Handler) {
		if code := post(t, h, nil); code == http.StatusOK {
			t.Error("a blocked restart was accepted")
		}
	})
	select {
	case <-stopped:
		t.Fatal("a blocked restart stopped serve")
	default:
	}

	// A public gateway.
	run(t, &restarter{cancel: cancel, started: time.Now().Add(-time.Hour), supervisor: "systemd"}, "true", func(h http.Handler) {
		if code := post(t, h, nil); code == http.StatusOK {
			t.Error("a public gateway restarted")
		}
	})
	select {
	case <-stopped:
		t.Fatal("a public gateway stopped serve")
	default:
	}

	// Just started: refused with 429. Ahead of now, as a busy machine may take longer than restartMinUptime to build the gateway.
	run(t, &restarter{cancel: cancel, started: time.Now().Add(time.Hour), supervisor: "systemd"}, "", func(h http.Handler) {
		if code := post(t, h, nil); code != http.StatusTooManyRequests {
			t.Errorf("a gateway that just started answered %d, want 429", code)
		}
	})

	// Allowed: the answer comes first, serve is asked to stop later, and once.
	var cancels int
	stopAsked := make(chan struct{}, 2)
	rs := &restarter{cancel: func() { cancels++; stopAsked <- struct{}{} }, started: time.Now().Add(-time.Hour), supervisor: "systemd"}
	run(t, rs, "", func(h http.Handler) {
		var list settingsList
		if call(t, h, http.MethodGet, "", &list); !list.CanRestart {
			t.Errorf("list says no restart: %q", list.RestartBlockedReason)
		}
		var resp struct {
			Restarting bool   `json:"restarting"`
			Supervisor string `json:"supervisor"`
		}
		if code := post(t, h, &resp); code != http.StatusOK || !resp.Restarting || resp.Supervisor != "systemd" {
			t.Fatalf("restart: %d %+v", code, resp)
		}
		select {
		case <-stopAsked:
			t.Fatal("serve was asked to stop before the answer was sent")
		default:
		}
		if code := post(t, h, &resp); code != http.StatusOK || !resp.Restarting {
			t.Errorf("second call: %d %+v", code, resp)
		}
		select {
		case <-stopAsked:
		case <-time.After(5 * time.Second):
			t.Fatal("serve was never asked to stop")
		}
	})
	time.Sleep(3 * restartDelay)
	if cancels != 1 || !rs.requested.Load() {
		t.Errorf("serve asked to stop %d times, want 1", cancels)
	}
}
