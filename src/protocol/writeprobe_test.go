package protocol

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/inorbithr/ahto/src/testwait"
)

// probeBinEnv names the built ahto binary TestWriteGateProbe runs. Unset, a local run
// skips, so `go test ./...` never needs a binary, and a run with CI set fails; CI and the
// release job set it.
const probeBinEnv = "AHTO_PROBE_BIN"

// probeWrite is a write that does nothing on a gateway with no such function: Remove of a
// name nothing holds. A gateway that lets it through answers not_found; one that holds
// the gate answers permission_denied.
const (
	probeFunction = "write-probe-absent"
	probeRpc      = "function.FunctionService.Remove"
)

// TestWriteGateProbe is the monitor of the loopback write gate (issue #669): it starts the
// built binary as a throwaway gateway (identity off, a loopback port of its own, a data dir
// of its own, an environment with no AHTO_* variable) and sends a write WITHOUT the write
// token over REST (no Ahto-Write header), /ws (no auth frame) and /mqtt (no header). Every
// one must be refused with permission_denied. A read must still work on each, so a gateway
// that is dead or refuses everything does not pass. The probe never reads the token the
// gateway mints, so it has none to send. TestWriteGate and TestWebSocketWriteGate prove the
// same in process; this one proves it on the binary that ships, after a release and on main.
//
//	AHTO_PROBE_BIN=dist/ahto go test -run TestWriteGateProbe ./src/protocol
//
// The port is one the system offers. With CI set, a missing AHTO_PROBE_BIN fails instead of
// skipping.
func TestWriteGateProbe(t *testing.T) {
	bin := probeBin(t)
	url := startProbeGateway(t, bin)

	t.Run("rest", func(t *testing.T) {
		if code, body := do(t, http.MethodGet, url+"/v1/base/ping", ""); code != http.StatusOK {
			t.Fatalf("read: %d %s, want 200", code, body)
		}
		code, body := do(t, http.MethodDelete, url+"/v1/functions/"+probeFunction, "")
		if code != http.StatusForbidden || !strings.Contains(body, `"code":"permission_denied"`) {
			t.Errorf("write without the Ahto-Write header was accepted: %d %s, want 403 permission_denied", code, body)
		}
	})

	t.Run("ws", func(t *testing.T) {
		send, recv := wsRaw(t, url)
		call := func(id, rpc, body string) Frame {
			t.Helper()
			msg, _ := json.Marshal(Frame{Type: FrameCall, ID: id, Rpc: rpc, Body: json.RawMessage(body)})
			send(string(msg))
			for {
				raw := recv()
				var f Frame
				if err := json.Unmarshal([]byte(raw), &f); err != nil {
					t.Fatalf("frame %s: %v", raw, err)
				}
				if f.ID == id && f.Type != FrameEnd {
					return f
				}
			}
		}
		if f := call("r", "base.Ping", `{"message":"hi"}`); f.Type != FrameData || !strings.Contains(string(f.Body), `"message":"hi"`) {
			t.Fatalf("read: %+v, want the ping", f)
		}
		// No auth frame was sent, so the write has no token.
		if f := call("w", probeRpc, `{"name":"`+probeFunction+`"}`); f.Type != FrameError || f.Error == nil || f.Error.Code != "permission_denied" {
			t.Errorf("write with no auth frame was accepted: type %q, error %v, want a permission_denied error", f.Type, f.Error)
		}
	})

	t.Run("mqtt", func(t *testing.T) {
		write, read := mqttClient(t, url, "")
		write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Subscribe, Qos: 1}, PacketID: 1, Filters: packets.Subscriptions{{Filter: "rpc/#"}}})
		read(packets.Suback)
		publish := func(rpc, body string) packets.Packet {
			t.Helper()
			write(packets.Packet{FixedHeader: packets.FixedHeader{Type: packets.Publish}, TopicName: MQTTTopic + rpc, Payload: []byte(body)})
			return read(packets.Publish)
		}
		if pk := publish("base.Ping", `{"message":"hi"}`); !strings.Contains(string(pk.Payload), `"message":"hi"`) {
			t.Fatalf("read: %s %s, want the ping", pk.TopicName, pk.Payload)
		}
		if pk := publish(probeRpc, `{"name":"`+probeFunction+`"}`); pk.TopicName != MQTTTopic+probeRpc+"/error" || !strings.Contains(string(pk.Payload), `"code":"permission_denied"`) {
			t.Errorf("write with no Ahto-Write header was accepted: %s %s, want a permission_denied error", pk.TopicName, pk.Payload)
		}
	})
}

// probeFreeAddr returns a loopback address nothing listens on right now.
func probeFreeAddr(t *testing.T) string {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	return addr
}

// probeBin returns the binary to probe. Unset it skips, so a plain `go test ./...` needs
// no binary; with CI set it fails, so a broken variable in a workflow cannot pass silently.
func probeBin(t *testing.T) string {
	t.Helper()
	bin := os.Getenv(probeBinEnv)
	if bin == "" {
		if os.Getenv("CI") != "" {
			t.Fatal(probeBinEnv + " is not set in CI: the probe would not run")
		}
		t.Skip(probeBinEnv + " is not set: no binary to probe")
	}
	return bin
}

// startProbeGateway runs bin as `serve` on a free loopback port and returns its URL once
// the child itself says it listens there and answers a read.
func startProbeGateway(t *testing.T, bin string, env ...string) string {
	t.Helper()
	url, err := launchProbeGateway(t, bin, probeFreeAddr(t), env...)
	if err != nil {
		t.Fatal(err)
	}
	return url
}

// launchProbeGateway runs bin as `serve` on addr. The gateway gets a data dir and a home of
// its own and an environment of three variables plus env, so no token, config or port of the machine
// reaches it; the process ends with the test. It returns only when the child has logged
// "gateway is listening" on addr and is still running and the address answers a read: a
// gateway that already holds the address answers too, but the child then fails to bind and
// never logs it, so the probe cannot pass against another gateway.
func launchProbeGateway(t *testing.T, bin, addr string, env ...string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), bin, "serve", "--listen", addr, "--otlp-listen", "off") //nolint:gosec // the binary under test
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "XDG_DATA_HOME=" + dir}, env...)
	out := &testwait.Buffer{}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return "", err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("gateway log:\n%s", out.String())
		}
	})
	alive := func() bool {
		select {
		case <-exited:
			return false
		default:
			return true
		}
	}
	listening := "gateway is listening address=" + addr
	deadline := time.Now().Add(30 * time.Second)
	for !strings.Contains(out.String(), listening) {
		if !alive() {
			return "", errors.New("the gateway exited before it listened on " + addr + ":\n" + out.String())
		}
		if time.Now().After(deadline) {
			return "", errors.New("the gateway did not log that it listens on " + addr + ":\n" + out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	url := "http://" + addr
	deadline = time.Now().Add(30 * time.Second)
	for {
		if !alive() {
			return "", errors.New("the gateway exited:\n" + out.String())
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url+"/v1/base/ping", nil)
		if err != nil {
			return "", err
		}
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return url, nil
			}
		}
		if time.Now().After(deadline) {
			return "", errors.New("the gateway does not answer a read on " + addr + ":\n" + out.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestIngestGateProbe is the monitor of the remote debug intake (issue #785, RFC 0021): it
// starts the built binary with debug.ingest on a port of its own and a token of its own, and
// sends a trace with no token and with a wrong token (each must be 401), then with the right
// token (200, so a gateway that refuses everything does not pass). Reads stay out of reach: a
// GET on the intake with the right token is not served. It reads no token the gateway mints;
// the token is the probe's. It passes only against the gateway it started.
//
//	AHTO_PROBE_BIN=dist/ahto go test -run TestIngestGateProbe ./src/protocol
func TestIngestGateProbe(t *testing.T) {
	bin := probeBin(t)
	const token = "probe-ingest-token-0123456789"
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	ingest := probeFreeAddr(t)
	startProbeGateway(t, bin, "AHTO_DEBUG_INGEST_LISTEN="+ingest, "AHTO_DEBUG_INGEST_TOKEN_FILE="+file)
	url := "http://" + ingest
	const empty = `{"resourceSpans":[]}`
	post := func(auth string) int {
		t.Helper()
		h := []string{"Content-Type", "application/json"}
		if auth != "" {
			h = append(h, "Authorization", auth)
		}
		code, _ := do(t, http.MethodPost, url+"/v1/traces", empty, h...)
		return code
	}
	deadline := time.Now().Add(30 * time.Second)
	for post("Bearer "+token) != http.StatusOK { // the intake starts with the gateway
		if time.Now().After(deadline) {
			t.Fatal("the intake does not take a trace with the right token on " + ingest)
		}
		time.Sleep(20 * time.Millisecond)
	}
	for name, auth := range map[string]string{"no token": "", "wrong token": "Bearer " + token + "x", "wrong scheme": "Basic " + token} {
		if code := post(auth); code != http.StatusUnauthorized {
			t.Errorf("%s: %d, want 401", name, code)
		}
	}
	if code, _ := do(t, http.MethodGet, url+"/v1/probes?service=a&version=b", "", "Authorization", "Bearer "+token); code == http.StatusOK {
		t.Error("the intake answered a read")
	}
}

// TestWriteGateProbeSquatter proves the probe cannot pass against another gateway: with a
// server answering reads on the address, the child cannot bind, and the probe must fail.
func TestWriteGateProbeSquatter(t *testing.T) {
	bin := probeBin(t)
	addr := probeFreeAddr(t)
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"message":""}`))
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	if _, err := launchProbeGateway(t, bin, addr); err == nil {
		t.Fatal("the probe passed against a gateway it did not start")
	}
}
