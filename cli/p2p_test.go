package cli

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/p2p"
)

func p2pEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{"ENV", "CONFIG", "LOG_LEVEL", "LOG_FORMAT", "LAKE_DIR"} {
		t.Setenv(EnvPrefix+k, "")
	}
	oldLog, oldCtx := log.Logger, zerolog.DefaultContextLogger
	t.Cleanup(func() { log.Logger, zerolog.DefaultContextLogger = oldLog, oldCtx })
}

func writeConfig(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// `ahto p2p init` makes the key once and prints the peer ID; `ahto p2p id` prints the
// same ID, and asks for init while there is no key. A network not in the config yet
// can be named.
func TestP2PKeyCommands(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ahto.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: acme\n", filepath.Join(dir, "keys")))
	ahto := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = &out, &errOut
		err := cmd.Run(t.Context(), append([]string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p"}, args...))
		return out.String(), err
	}
	if _, err := ahto("id"); err == nil || !strings.Contains(err.Error(), "ahto p2p init") {
		t.Errorf("id with no key: %v", err)
	}
	out, err := ahto("init")
	if err != nil || !strings.Contains(out, "peer id: 12D3KooW") || !strings.Contains(out, "network: acme") {
		t.Fatalf("init: %q %v", out, err)
	}
	id, err := ahto("id")
	if err != nil || !strings.Contains(out, "peer id: "+strings.TrimSpace(id)) {
		t.Errorf("id %q does not match init %q: %v", id, out, err)
	}
	if again, err := ahto("init"); err != nil || again != out {
		t.Errorf("a second init changed the key: %q %v", again, err)
	}
	if out, err := ahto("init", "--network", "beta"); err != nil || !strings.Contains(out, "network: beta") {
		t.Errorf("init of a network not in the config: %q %v", out, err)
	}
	if _, err := ahto("init", "--network", "Not Valid"); err == nil {
		t.Error("init took a bad network id")
	}
	if _, err := os.Stat(filepath.Join(dir, "keys", "beta.key")); err != nil {
		t.Error(err)
	}
}

// `ahto serve` with p2p on: an enabled peer gets in, and after the config disables it
// and the process gets SIGHUP, the peer is cut off.
func TestP2PServeReloadsPeers(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	_, aID, err := p2p.LoadKey(filepath.Join(keys, "acme.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	// b is a client node with its own key.
	bs := p2p.Settings{Enabled: true, Mode: p2p.ModeClient, Dir: filepath.Join(dir, "b")}
	bs.NAT = p2p.NAT{PortMap: new(false), AutoNAT: new(false), HolePunching: new(false)}
	_, bID, err := p2p.LoadKey(filepath.Join(bs.Dir, "acme.key"), true)
	if err != nil {
		t.Fatal(err)
	}

	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()

	cfgPath := filepath.Join(dir, "ahto.yaml")
	config := func(enabled bool) string {
		return fmt.Sprintf(`p2p:
  enabled: true
  dir: %s
  listen: [/ip4/127.0.0.1/tcp/%d]
  nat: {port_map: false, autonat: false, hole_punching: false}
  networks:
    - id: acme
      peers:
        - {id: %s, name: laptop-1, enabled: %t}
`, keys, port, bID, enabled)
	}
	writeConfig(t, cfgPath, config(true))

	connected := func(nd *p2p.Node, id fmt.Stringer) bool {
		for _, p := range nd.Peers() {
			if p.ID.String() == id.String() {
				return true
			}
		}
		return false
	}
	waitFor := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			if ok() {
				return
			}
		}
		t.Fatal(what)
	}

	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: Flags(o), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, _ *ucli.Command) error {
			_, stop, err := serveP2P(ctx)
			if err != nil {
				return err
			}
			defer stop()

			bs.Networks = []p2p.Network{{ID: "acme", Bootstrap: []string{fmt.Sprintf("/ip4/127.0.0.1/tcp/%d/p2p/%s", port, aID)}}}
			bs.SetDefaults()
			b, err := p2p.New(bs, bs.Networks[0])
			if err != nil {
				return err
			}
			defer func() { _ = b.Close() }()
			if err := b.Start(ctx); err != nil {
				return fmt.Errorf("the enabled peer did not get in: %w", err)
			}

			writeConfig(t, cfgPath, config(false))
			if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
				return err
			}
			waitFor("b still connected after the reload", func() bool { return !connected(b, aID) })
			if err := b.Start(ctx); err == nil {
				return fmt.Errorf("b got back in after it was disabled")
			}
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error"}); err != nil {
		t.Fatal(err)
	}
}
