//go:build unix

package firecracker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeVMM serves the Firecracker API on a Unix socket and records each call.
type fakeVMM struct {
	mu      sync.Mutex
	calls   []string
	bodies  map[string]string
	version string
	config  string
	fail    map[string]string
}

func startFake(t *testing.T, f *fakeVMM) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "fc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "api.sock")
	lis, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f.bodies = map[string]string{}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.calls = append(f.calls, r.Method+" "+r.URL.Path)
		f.bodies[r.URL.Path] = string(b)
		fault, failing := f.fail[r.URL.Path]
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case failing:
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"fault_message": fault})
		case r.Method == http.MethodGet && r.URL.Path == "/":
			_, _ = io.WriteString(w, `{"id":"x","state":"Not started","vmm_version":"`+f.version+`","app_name":"Firecracker"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/vm/config":
			_, _ = io.WriteString(w, f.config)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestClientConfiguresAndChecks(t *testing.T) {
	f := &fakeVMM{version: "1.18.0", config: goodConfig}
	c := newClient(unixDial(startFake(t, f)))
	defer c.close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	info, err := c.waitReady(ctx)
	if err != nil || checkVersion(info.VMMVersion) != nil {
		t.Fatalf("ready: %+v %v", info, err)
	}
	m := machine{VCPU: 1, MemMiB: 256}
	for _, call := range m.configure() {
		if err := c.put(ctx, call.path, call.body); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := c.vmConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.checkConfig(cfg); err != nil {
		t.Fatalf("a good config refused: %v", err)
	}
	if !strings.Contains(f.bodies["/boot-source"], "init=/sbin/ahto-guest") || strings.Contains(f.bodies["/boot-source"], "console=") {
		t.Errorf("boot args: %s", f.bodies["/boot-source"])
	}
	if !strings.Contains(f.bodies["/drives/rootfs"], `"is_read_only":true`) {
		t.Errorf("root drive not read-only: %s", f.bodies["/drives/rootfs"])
	}
}

func TestClientFault(t *testing.T) {
	f := &fakeVMM{version: "1.18.0", fail: map[string]string{"/boot-source": "kernel not found"}}
	c := newClient(unixDial(startFake(t, f)))
	defer c.close()
	err := c.put(context.Background(), "/boot-source", bootSource{})
	var api *apiError
	if !errors.As(err, &api) || api.Status != 400 || api.Fault != "kernel not found" {
		t.Errorf("got %v", err)
	}
}

func TestClientBoundsAnswer(t *testing.T) {
	f := &fakeVMM{version: "1.18.0", config: `{"x":"` + strings.Repeat("a", maxBody) + `"}`}
	c := newClient(unixDial(startFake(t, f)))
	defer c.close()
	if _, err := c.vmConfig(context.Background()); err == nil || !strings.Contains(err.Error(), "answer over") {
		t.Errorf("an answer over the bound: %v", err)
	}
}

func TestWaitReadyGivesUp(t *testing.T) {
	c := newClient(unixDial(filepath.Join(t.TempDir(), "none.sock")))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.waitReady(ctx); err == nil {
		t.Error("no socket, no error")
	}
}

func unixDial(path string) func(context.Context) (net.Conn, error) {
	return func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", path)
	}
}
