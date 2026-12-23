package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/testwait"
)

// TestServeHelper is the background server's child: the test binary run as `ahto`, with
// the arguments after "--". It does nothing in an ordinary test run.
func TestServeHelper(t *testing.T) {
	if os.Getenv("AHTO_TEST_SERVE_HELPER") != "1" {
		t.Skip("only as the child of TestServeBackground")
	}
	args := []string{"ahto"}
	for i, a := range os.Args {
		if a == "--" {
			args = append(args, os.Args[i+1:]...)
			break
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := Run(ctx, args, "test")
	stop()
	if err != nil {
		_, _ = os.Stderr.WriteString("ahto: " + err.Error() + "\n")
		os.Exit(1)
	}
	os.Exit(0)
}

// serve -b starts a detached server that answers /healthz, prints its address and PID,
// refuses a second start on the same port and on the same lake while naming the PID, and
// serve --stop ends it and removes its pid file.
func TestServeBackground(t *testing.T) {
	if testing.Short() {
		t.Skip("starts a child process")
	}
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT"} {
		t.Setenv(EnvPrefix+k, "")
	}
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", filepath.Join(dir, "data"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("AHTO_TEST_SERVE_HELPER", "1")
	cfg := filepath.Join(dir, "ahto.yaml")
	if err := os.WriteFile(cfg, []byte("lake:\n  dir: "+filepath.Join(dir, "lake")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	free := func() string {
		var lc net.ListenConfig
		l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		return l.Addr().String()
	}
	addr := free()
	serveExe = func() (string, error) { return os.Args[0], nil }
	var args []string
	serveArgv = func() []string { return append([]string{"-test.run=^TestServeHelper$", "--"}, args...) }
	t.Cleanup(func() {
		serveExe, serveArgv = os.Executable, func() []string { return os.Args[1:] }
	})
	serve := func(listen string, extra ...string) (string, error) {
		args = append([]string{"--config", cfg, "--log-level", "error", "serve", "--listen", listen, "--warm-wait", "0", "--otlp-listen", "off"}, extra...)
		var out bytes.Buffer
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = &out, &bytes.Buffer{}
		err := cmd.Run(t.Context(), append([]string{"ahto"}, args...))
		return out.String(), err
	}

	out, err := serve(addr, "-b")
	if err != nil {
		t.Fatalf("serve -b: %v", err)
	}
	pidPath := servePidPath(filepath.Join(dir, "state", "ahto"), addr[strings.LastIndex(addr, ":")+1:])
	rec, err := readServeRecord(pidPath)
	if err != nil {
		t.Fatalf("pid file: %v", err)
	}
	if !strings.Contains(out, addr) || !strings.Contains(out, "PID") {
		t.Errorf("serve -b printed %q", out)
	}
	t.Cleanup(func() { _ = terminate(rec.PID) })
	if !processAlive(rec.PID) || !healthy(t.Context(), "http://"+addr) {
		t.Fatalf("PID %d alive %v, healthy %v", rec.PID, processAlive(rec.PID), healthy(t.Context(), "http://"+addr))
	}

	// The detached server answers an MCP tool call.
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"describe_tools","arguments":{}}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(body), `"result"`) || strings.Contains(string(body), `"error"`) {
		t.Errorf("describe_tools over the background server: %d %s", res.StatusCode, body)
	}

	// SIGHUP does not end a gateway, with p2p off as here.
	if runtime.GOOS != "windows" {
		if err := sendReloadTo(rec.PID); err != nil {
			t.Fatal(err)
		}
		for range 10 {
			time.Sleep(50 * time.Millisecond)
			if !healthy(t.Context(), "http://"+addr) {
				t.Fatal("the server does not answer after SIGHUP")
			}
		}
	}

	// The same port, then another port on the same lake: both are refused, naming the PID.
	for _, listen := range []string{addr, free()} {
		if _, err := serve(listen, "-b"); err == nil || !strings.Contains(err.Error(), "already runs (PID "+itoa(rec.PID)+",") {
			t.Errorf("second start on %s: %v", listen, err)
		}
	}

	if out, err := serve(addr, "--status"); err != nil || !strings.Contains(out, "PID "+itoa(rec.PID)) || !strings.Contains(out, addr) || !strings.Contains(out, "up ") {
		t.Errorf("serve --status: %q %v", out, err)
	}
	if out, err := serve(addr, "--stop"); err != nil || !strings.Contains(out, itoa(rec.PID)) {
		t.Fatalf("serve --stop: %q %v", out, err)
	}
	testwait.Eventually(t, "the server process is gone", func() bool { return !processAlive(rec.PID) })
	if _, err := os.Stat(pidPath); err == nil {
		t.Error("the pid file is still there")
	}
	if _, err := serve(addr, "--status"); err == nil || !strings.Contains(err.Error(), "no background server") {
		t.Errorf("status with nothing running: %v", err)
	}
	if _, err := serve(addr, "--stop"); err == nil || !strings.Contains(err.Error(), "no background server") {
		t.Errorf("stop with nothing running: %v", err)
	}
}

func TestWithoutBackground(t *testing.T) {
	got := withoutBackground([]string{"--config", "x", "serve", "-b", "--listen", "a", "--background=true", "--background"})
	if strings.Join(got, " ") != "--config x serve --listen a" {
		t.Errorf("got %v", got)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

// A pid file whose PID is alive but does not answer, and is older than the start window, is
// a recycled PID: it is not a running server, so it neither blocks a start nor gets a signal.
func TestServeLiveRecycledPID(t *testing.T) {
	dir := t.TempDir()
	path := servePidPath(dir, "1")
	rec := serveRecord{PID: os.Getpid(), Listen: "127.0.0.1:1", Data: dir}
	body := fmt.Sprintf("%d\n%s\n%s\n", rec.PID, rec.Listen, rec.Data)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if !serveLive(ctx, path, rec) {
		t.Fatal("a fresh pid file with a live PID should count as starting")
	}
	old := time.Now().Add(-2 * serveStartWindow)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if serveLive(ctx, path, rec) {
		t.Fatal("an old pid file that does not answer should be stale")
	}
	if _, ok := runningServe(ctx, dir, "1", dir); ok {
		t.Fatal("a stale pid file should not refuse a start")
	}
	if lakeKey(dir) != lakeKey(filepath.Join(dir, ".")) {
		t.Fatal("lakeKey should treat equal paths as equal")
	}
}

// A log over the limit moves to .1 (replacing an older one); a small one stays.
func TestRotateServeLog(t *testing.T) {
	p := filepath.Join(t.TempDir(), "serve-1.log")
	write := func(path, s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(p, "small")
	rotateServeLog(p, 10)
	if _, err := os.Stat(p + ".1"); err == nil {
		t.Fatal("a small log was rotated")
	}
	write(p+".1", "older")
	write(p, "this is longer than ten")
	rotateServeLog(p, 10)
	if b, _ := os.ReadFile(p + ".1"); string(b) != "this is longer than ten" {
		t.Errorf(".1 holds %q", b)
	}
	if _, err := os.Stat(p); err == nil {
		t.Error("the big log is still in place")
	}
}
