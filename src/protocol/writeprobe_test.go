package protocol

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/mochi-mqtt/server/v2/packets"

	"github.com/inorbithr/ahto/src/testwait"
)

// probeBinEnv names the built ahto binary TestWriteGateProbe runs. Unset, the test is
// skipped, so `go test ./...` never needs a binary; CI and the release set it.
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
// AHTO_PROBE_PORT picks the loopback port (default: one the system offers).
func TestWriteGateProbe(t *testing.T) {
	bin := os.Getenv(probeBinEnv)
	if bin == "" {
		t.Skip(probeBinEnv + " is not set: no binary to probe")
	}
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
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		c := dial(ctx, t, url+"/ws", "")
		call := func(id, rpc, body string) Frame {
			t.Helper()
			msg, _ := json.Marshal(Frame{Type: FrameCall, ID: id, Rpc: rpc, Body: json.RawMessage(body)})
			if err := c.Write(ctx, websocket.MessageText, msg); err != nil {
				t.Fatal(err)
			}
			for {
				_, raw, err := c.Read(ctx)
				if err != nil {
					t.Fatal(err)
				}
				var f Frame
				if err := json.Unmarshal(raw, &f); err != nil {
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

// startProbeGateway runs bin as `serve` on a loopback port and returns its URL once it
// answers. The gateway gets a data dir and a home of its own and an environment of three
// variables, so no token, config or port of the machine reaches it; the process ends with
// the test.
func startProbeGateway(t *testing.T, bin string) string {
	t.Helper()
	port := os.Getenv("AHTO_PROBE_PORT")
	if port == "" {
		l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port = strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
		_ = l.Close()
	}
	addr := "127.0.0.1:" + port
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), bin, "serve", "--listen", addr, "--otlp-listen", "off") //nolint:gosec // the binary under test
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "XDG_DATA_HOME=" + dir}
	out := &testwait.Buffer{}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("gateway log:\n%s", out.String())
		}
	})
	url := "http://" + addr
	testwait.Eventually(t, "the gateway answers a read on "+addr, func() bool {
		select {
		case <-exited:
			t.Fatalf("the gateway exited:\n%s", out.String())
		default:
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url+"/v1/base/ping", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return false
		}
		_ = res.Body.Close()
		return res.StatusCode == http.StatusOK
	})
	return url
}
