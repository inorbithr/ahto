//go:build unix

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	settingsv1 "github.com/inorbithr/ahto/sdk/go/ahto/settings/v1"
	"github.com/inorbithr/ahto/src/filelock"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/testwait"
)

// remoteOnly makes every request look like it came from another machine: the socket peer
// and the Host are not loopback, which is what the gateway's guard checks.
func remoteOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr, r.Host = "192.0.2.7:4000", "gateway.example:8088"
		h.ServeHTTP(w, r)
	})
}

// The settings service's two writes, UpdateSettings and RestartGateway, need a caller the
// gateway can name (ADR 0069, issue 1372). With sign-in off and protocol.allow_remote on and
// no write token, the write gate is off, so before this check an anonymous remote caller
// saved settings and restarted the gateway. Both are refused now over REST, gRPC and MCP (a
// MCP view pinned to a repository also refuses the restart, see TestScopeRepoPin). Since
// ADR 0071's correction such a gateway starts only with a write token, and a caller with it
// is allowed while one without is refused, from this machine too; and ahto-loopback,
// ahto-person and ahto-surface sent by a remote caller as gRPC metadata or HTTP headers do
// not pass for one.
func TestRestartGatewayCallerCheck(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", file)
	t.Setenv(EnvPrefix+"ENV", "development")
	t.Setenv(EnvPrefix+"LOG_LEVEL", "")
	t.Setenv(EnvPrefix+"PROTOCOL_ALLOW_REMOTE", "true")
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)
	defer func(d time.Duration) { restartDelay = d }(restartDelay)
	restartDelay = 10 * time.Millisecond

	// forged are the headers a remote caller sets to look like the gateway's own.
	forged := []string{"ahto-loopback", "1", "ahto-person", "someone", "ahto-surface", "grpc"}

	type surface struct {
		name string
		call func(t *testing.T, base string, client *http.Client, token string, forge bool) error
	}
	type operation struct {
		name     string
		grpc     func(ctx context.Context, c settingsv1.SettingsServiceClient) error
		mcpTool  string
		mcpArgs  map[string]any
		restPath string
		restBody string
		// done says whether the call took effect: the restart armed, or the settings saved.
		done func(rs *restarter, stops *atomic.Int32) bool
		// reset undoes it, so the next call on the same gateway starts with nothing in effect.
		reset func(t *testing.T, rs *restarter, stops *atomic.Int32)
	}
	ops := []operation{{
		name: "restart",
		grpc: func(ctx context.Context, c settingsv1.SettingsServiceClient) error {
			_, err := c.RestartGateway(ctx, &settingsv1.RestartGatewayRequest{})
			return err
		},
		mcpTool: "settings_restart_gateway", mcpArgs: map[string]any{},
		restPath: "/v1/settings/restart", restBody: "{}",
		done: func(rs *restarter, stops *atomic.Int32) bool { return rs.requested.Load() || stops.Load() != 0 },
		reset: func(t *testing.T, rs *restarter, stops *atomic.Int32) {
			if rs.requested.Load() { // the stop comes restartDelay later: it must not count for the next call
				testwait.Eventually(t, "an armed restart did not stop the gateway", func() bool { return stops.Load() != 0 })
			}
			rs.requested.Store(false)
			stops.Store(0)
		},
	}, {
		name: "update",
		grpc: func(ctx context.Context, c settingsv1.SettingsServiceClient) error {
			_, err := c.UpdateSettings(ctx, &settingsv1.UpdateSettingsRequest{Values: map[string]string{"log.level": "debug"}})
			return err
		},
		mcpTool: "settings_update_settings", mcpArgs: map[string]any{"values": map[string]any{"log.level": "debug"}},
		restPath: "/v1/settings", restBody: `{"values":{"log.level":"debug"}}`,
		done: func(*restarter, *atomic.Int32) bool {
			b, _ := os.ReadFile(file)
			return strings.Contains(string(b), "debug")
		},
		reset: func(t *testing.T, _ *restarter, _ *atomic.Int32) {
			if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
		},
	}}
	// Each call below is one operation on one surface.
	surfaces := func(op operation) []surface {
		grpcCall := func(t *testing.T, base string, client *http.Client, token string, forge bool) error {
			cert := client.Transport.(*http.Transport).TLSClientConfig.Clone()
			conn, err := grpc.NewClient(strings.TrimPrefix(base, "https://"), grpc.WithTransportCredentials(credentials.NewTLS(cert)))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			ctx := t.Context()
			if token != "" {
				ctx = metadata.AppendToOutgoingContext(ctx, "ahto-write", token)
			}
			if forge {
				ctx = metadata.AppendToOutgoingContext(ctx, forged...)
			}
			return op.grpc(ctx, settingsv1.NewSettingsServiceClient(conn))
		}
		mcpCall := func(t *testing.T, base string, client *http.Client, token string, forge bool) error {
			hc := withHeaders(client, token, forge, forged)
			cl := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			s, err := cl.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: base + "/mcp?tools=all", DisableStandaloneSSE: true, HTTPClient: hc}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			res, err := s.CallTool(t.Context(), &mcp.CallToolParams{Name: op.mcpTool, Arguments: op.mcpArgs})
			if err != nil {
				return err
			}
			if res.IsError {
				return errors.New(res.Content[0].(*mcp.TextContent).Text)
			}
			return nil
		}
		restCall := func(t *testing.T, base string, client *http.Client, token string, forge bool) error {
			req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, base+op.restPath, strings.NewReader(op.restBody))
			req.Header.Set("Content-Type", "application/json")
			res, err := withHeaders(client, token, forge, forged).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if res.StatusCode != http.StatusOK {
				return fmt.Errorf("status %d", res.StatusCode)
			}
			return nil
		}
		return []surface{{"rest", restCall}, {"grpc", grpcCall}, {"mcp", mcpCall}}
	}

	// serve runs the gateway behind a TLS server (gRPC needs HTTP/2); remote says whether
	// its callers look like another machine's.
	serve := func(t *testing.T, writeToken string, remote bool, check func(base string, client *http.Client, rs *restarter, stops *atomic.Int32)) {
		t.Helper()
		t.Setenv(EnvPrefix+"PROTOCOL_WRITE_TOKEN", writeToken)
		var stops atomic.Int32
		rs := &restarter{cancel: func() { stops.Add(1) }, started: time.Now().Add(-time.Hour), supervisor: "systemd"}
		runRestart(t, rs, "", func(h http.Handler) {
			if remote {
				h = remoteOnly(h)
			}
			srv := httptest.NewUnstartedServer(h)
			srv.EnableHTTP2 = true
			srv.StartTLS()
			defer srv.Close()
			tr := srv.Client().Transport.(*http.Transport)
			tr.TLSClientConfig.NextProtos = []string{"h2", "http/1.1"}
			check(srv.URL, &http.Client{Transport: tr}, rs, &stops)
		})
	}
	// each runs one case for every operation and surface on one gateway: a start is nearly all
	// the time of a call, so what a call did is undone instead.
	each := func(t *testing.T, writeToken string, remote bool, check func(t *testing.T, op operation, s surface, base string, c *http.Client, done func() bool)) {
		serve(t, writeToken, remote, func(base string, c *http.Client, rs *restarter, stops *atomic.Int32) {
			for _, op := range ops {
				for _, s := range surfaces(op) {
					if op.done(rs, stops) {
						t.Fatalf("%s %s: in effect before the call", op.name, s.name)
					}
					check(t, op, s, base, c, func() bool { time.Sleep(20 * time.Millisecond); return op.done(rs, stops) })
					op.reset(t, rs, stops)
				}
			}
		})
	}

	// With allow_remote and sign-in off the gateway starts only with a write token
	// (atlas/adr/0071), so every case below runs with one.
	const token = "a-long-enough-test-write-token"
	t.Run("anonymous remote caller is refused", func(t *testing.T) {
		each(t, token, true, func(t *testing.T, op operation, s surface, base string, c *http.Client, done func() bool) {
			if err := s.call(t, base, c, "", false); err == nil || done() {
				t.Errorf("%s %s: an anonymous remote caller got through (%v)", op.name, s.name, err)
			}
		})
	})
	t.Run("forged ahto-loopback, ahto-person and ahto-surface from a remote caller are refused", func(t *testing.T) {
		each(t, token, true, func(t *testing.T, op operation, s surface, base string, c *http.Client, done func() bool) {
			if err := s.call(t, base, c, "", true); err == nil || done() {
				t.Errorf("%s %s: forged headers got through (%v)", op.name, s.name, err)
			}
		})
	})
	// A loopback socket may be a proxy on this machine, so with allow_remote a caller on it
	// needs the token like any other.
	t.Run("caller on this machine is refused without the token, allowed with it", func(t *testing.T) {
		each(t, token, false, func(t *testing.T, op operation, s surface, base string, c *http.Client, done func() bool) {
			if err := s.call(t, base, c, "", false); err == nil || done() {
				t.Errorf("%s %s: a loopback call without the token got through (%v)", op.name, s.name, err)
			}
			if err := s.call(t, base, c, token, false); err != nil {
				t.Errorf("%s %s: %v", op.name, s.name, err)
			}
			if !done() {
				t.Errorf("%s %s: a loopback call with the token had no effect", op.name, s.name)
			}
		})
	})
	t.Run("remote caller with the write token is allowed, without it refused", func(t *testing.T) {
		each(t, token, true, func(t *testing.T, op operation, s surface, base string, c *http.Client, done func() bool) {
			if err := s.call(t, base, c, "", false); err == nil || done() {
				t.Errorf("%s %s: a remote call without the token got through (%v)", op.name, s.name, err)
			}
			if err := s.call(t, base, c, token, false); err != nil {
				t.Errorf("%s %s with the token: %v", op.name, s.name, err)
			}
			if !done() {
				t.Errorf("%s %s: a call with the token had no effect", op.name, s.name)
			}
		})
	})
}

// withHeaders wraps client so every request carries the write token and, with forge, the
// headers a remote caller forges.
func withHeaders(client *http.Client, token string, forge bool, forged []string) *http.Client {
	if token == "" && !forge {
		return client
	}
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if token != "" {
			r.Header.Set("Ahto-Write", token)
		}
		if forge {
			for i := 0; i+1 < len(forged); i += 2 {
				r.Header.Set(forged[i], forged[i+1])
			}
		}
		return client.Transport.RoundTrip(r)
	})}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The sign-in branch of the caller check: an admin with a person id passes, a member, a
// failed standing and the "no person, admin" answer of sign-in off do not.
func TestWriteCallerSignedIn(t *testing.T) {
	standing := func(p string, admin bool, err error) func(context.Context) (string, bool, error) {
		return func(context.Context) (string, bool, error) { return p, admin, err }
	}
	for _, c := range []struct {
		name string
		st   func(context.Context) (string, bool, error)
		want string
		ok   bool
	}{
		{"admin", standing("01p", true, nil), "01p", true},
		{"member", standing("01p", false, nil), "", false},
		{"no session", standing("", false, errors.New("no session")), "", false},
		{"admin without a person", standing("", true, nil), "", false},
	} {
		// A loopback caller does not stand in for a missing admin when sign-in is on.
		ctx := metadata.NewIncomingContext(t.Context(), metadata.Pairs(protocol.MDLoopback, "1"))
		got, err := writeCaller(func() bool { return true }, c.st, true, false)(ctx)
		if (err == nil) != c.ok || got != c.want || (!c.ok && status.Code(err) != codes.PermissionDenied) {
			t.Errorf("%s: %q, %v", c.name, got, err)
		}
	}
	// Sign-in off: the loopback metadata stands for this machine only on a gateway without
	// allow_remote; with it only the write token counts (atlas/adr/0071).
	loop := metadata.NewIncomingContext(t.Context(), metadata.Pairs(protocol.MDLoopback, "1"))
	for _, c := range []struct {
		name             string
		hasToken, remote bool
		ok               bool
	}{
		{"loopback, no allow_remote", false, false, true},
		{"loopback, allow_remote, no token", false, true, false},
		{"allow_remote with the token", true, true, true},
	} {
		if _, err := writeCaller((*signIn)(nil).on, nil, c.hasToken, c.remote)(loop); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// The floor between restarts: the time of the last restart crosses the exec in the
// environment, a restart less than 60 s after it is refused, and a log line names the
// person and the surface.
func TestRestartFloorAcrossExec(t *testing.T) {
	var buf bytes.Buffer
	defer func(l zerolog.Logger) { log.Logger = l }(log.Logger)
	log.Logger = zerolog.New(&buf)

	env := withRestartedAt([]string{"A=1", restartedEnv + "=7"}, time.Now().Add(-10*time.Second))
	if len(env) != 2 || restartedAt(func(k string) string { return envValue(env, k) }).IsZero() {
		t.Fatalf("env %v", env)
	}
	newOne := func(last time.Time) *restarter {
		return &restarter{cancel: func() {}, started: time.Now().Add(-time.Hour), last: last, supervisor: "systemd"}
	}
	// 10 s after the last restart: refused, though the process itself is an hour old.
	rs := newOne(restartedAt(func(k string) string { return envValue(env, k) }))
	if _, err := rs.Request("p1", "grpc"); status.Code(err) != codes.ResourceExhausted {
		t.Errorf("10 s after a restart: %v", err)
	}
	// 61 s after: allowed, and the line names who asked.
	rs = newOne(time.Now().Add(-61 * time.Second))
	if _, err := rs.Request("01person", "mcp"); err != nil {
		t.Fatalf("61 s after a restart: %v", err)
	}
	if l := buf.String(); !strings.Contains(l, `"person":"01person"`) || !strings.Contains(l, `"surface":"mcp"`) {
		t.Errorf("log line: %s", l)
	}
	// A time in the future or junk is no restart.
	for _, v := range []string{"", "x", "-5", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)} {
		if !restartedAt(func(string) string { return v }).IsZero() {
			t.Errorf("%q read as a restart time", v)
		}
	}
}

func envValue(env []string, key string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, key+"="); ok {
			return v
		}
	}
	return ""
}

// The restart itself, live (ADR 0069): a process runs the real restartable/Request/
// restartNow/execSelf path while it holds a file lock and has a child process group; the
// process it becomes has the same pid, takes the lock, finds no process of the old group
// alive, and sees the restart time. The test binary is the program: it re-runs itself.
func TestRestartExecLive(t *testing.T) {
	dir := os.Getenv("AHTO_TEST_RESTART_DIR")
	if dir == "" {
		dir = t.TempDir()
		var out bytes.Buffer
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestRestartExecLive$", "-test.count=1") //nolint:gosec // the test binary itself
		cmd.Env = append(os.Environ(), "AHTO_TEST_RESTART_DIR="+dir)
		cmd.Stdout, cmd.Stderr = &out, &out
		if err := cmd.Run(); err != nil {
			t.Fatalf("%v\n%s", err, out.String())
		}
		report, _ := os.ReadFile(filepath.Join(dir, "report"))
		t.Logf("captured:\n%s", report)
		if !strings.Contains(string(report), "RESULT ok") {
			t.Fatalf("no ok result:\n%s\n%s", report, out.String())
		}
		return
	}
	note := func(f string, a ...any) {
		fh, _ := os.OpenFile(filepath.Join(dir, "report"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		defer func() { _ = fh.Close() }()
		_, _ = fmt.Fprintf(fh, f+"\n", a...)
	}
	lockPath, statePath := filepath.Join(dir, "lock"), filepath.Join(dir, "state")
	if restartedAt(os.Getenv).IsZero() {
		// Phase 1: hold the lock, run a child in its own group (with a grandchild), restart.
		lk, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if err := filelock.Lock(t.Context(), lk, 0); err != nil {
			t.Fatal(err)
		}
		var started string
		serve := func(ctx context.Context, _ *ucli.Command) error {
			child := exec.CommandContext(ctx, "sh", "-c", "sleep 300 & echo $! ; wait") //nolint:gosec // test shell
			child.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			child.Cancel = func() error { return syscall.Kill(-child.Process.Pid, syscall.SIGKILL) }
			stdout, _ := child.StdoutPipe()
			if err := child.Start(); err != nil {
				return err
			}
			b := make([]byte, 32)
			n, _ := stdout.Read(b)
			started = fmt.Sprintf("pgid %d grandchild %s pid %d", child.Process.Pid, strings.TrimSpace(string(b[:n])), os.Getpid())
			_ = os.WriteFile(statePath, []byte(fmt.Sprintf("%d %s %d", child.Process.Pid, strings.TrimSpace(string(b[:n])), os.Getpid())), 0o600)
			note("phase 1: %s, lock held", started)
			rs := restarterFrom(ctx)
			rs.started = time.Now().Add(-time.Minute) // past the uptime floor; the floor under test is the last restart's
			if _, err := rs.Request("01person", "rest"); err != nil {
				return err
			}
			<-ctx.Done() // serve stops on the restart's cancel, as on a signal
			_ = child.Wait()
			return filelock.Unlock(lk) // serve closes its stores before it returns
		}
		err = restartable(serve)(t.Context(), &ucli.Command{})
		t.Fatalf("restartNow returned: %v", err) // only a failed exec returns
	}
	// Phase 2: the same process, started again by exec.
	var pgid, grand, pid1 int
	b, _ := os.ReadFile(statePath)
	_, _ = fmt.Sscanf(string(b), "%d %d %d", &pgid, &grand, &pid1)
	lk, err := os.OpenFile(lockPath, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := filelock.Lock(t.Context(), lk, 0); err != nil {
		note("RESULT fail: lock not taken: %v", err)
		t.Fatal(err)
	}
	// A killed process stays a zombie until its parent reaps it, and the orphaned grandchild's
	// parent is whatever is pid 1 here: in a container that is often no init, so it is never
	// reaped and kill(pid, 0) says "alive" for a dead process. A zombie is gone; the signal
	// itself is delivered asynchronously, so poll for it instead of looking once.
	alive := func(pid int) bool {
		if syscall.Kill(pid, 0) != nil {
			return false
		}
		st, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)) // Linux; elsewhere no zombie check
		if err != nil {
			return true
		}
		return !strings.HasPrefix(string(st[strings.LastIndexByte(string(st), ')')+1:]), " Z")
	}
	for deadline := time.Now().Add(5 * time.Second); (alive(pgid) || alive(grand)) && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	groupGone := !alive(pgid) && !alive(grand)
	note("phase 2: pid %d (phase 1 pid %d), lock taken, old child alive %v, old grandchild alive %v, old group gone %v, restarted at %s",
		os.Getpid(), pid1, alive(pgid), alive(grand), groupGone, os.Getenv(restartedEnv))
	if os.Getpid() != pid1 || alive(pgid) || alive(grand) || !groupGone || restartedAt(os.Getenv).IsZero() {
		note("RESULT fail")
		t.Fatal("old group alive or no restart time")
	}
	note("RESULT ok")
}
