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

// `ahto serve` with p2p on and two networks (RFC 0034): each network is its own node with
// its own peer ID and listen address, and lets in only its own peers. After the config
// disables c in beta and the process gets SIGHUP, c is cut off and b stays in acme: the
// reload reaches every network, each with its own list.
func TestP2PServeReloadsPeers(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	_, aID, err := p2p.LoadKey(filepath.Join(keys, "acme.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	_, betaID, err := p2p.LoadKey(filepath.Join(keys, "beta.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	if aID == betaID {
		t.Fatal("the node has one peer ID in both networks")
	}
	// b is a client in acme, c a client in beta, each with its own key.
	client := func(name, network string) (p2p.Settings, fmt.Stringer) {
		s := p2p.Settings{Enabled: true, Mode: p2p.ModeClient, Dir: filepath.Join(dir, name)}
		s.NAT = p2p.NAT{PortMap: new(false), AutoNAT: new(false), HolePunching: new(false)}
		_, id, err := p2p.LoadKey(filepath.Join(s.Dir, network+".key"), true)
		if err != nil {
			t.Fatal(err)
		}
		return s, id
	}
	bs, bID := client("b", "acme")
	cs, cID := client("c", "beta")

	freePort := func() int {
		l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		return l.Addr().(*net.TCPAddr).Port
	}
	acmePort, betaPort := freePort(), freePort()

	cfgPath := filepath.Join(dir, "ahto.yaml")
	config := func(enabled bool) string {
		return fmt.Sprintf(`p2p:
  enabled: true
  dir: %s
  nat: {port_map: false, autonat: false, hole_punching: false}
  networks:
    - id: acme
      listen: [/ip4/127.0.0.1/tcp/%d]
      peers:
        - {id: %s, name: laptop-1}
    - id: beta
      listen: [/ip4/127.0.0.1/tcp/%d]
      peers:
        - {id: %s, name: laptop-2, enabled: %t}
`, keys, acmePort, bID, betaPort, cID, enabled)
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
	// dial starts a client node of network toward the given port and peer ID.
	dial := func(ctx context.Context, s p2p.Settings, network string, port int, id fmt.Stringer) (*p2p.Node, error) {
		s.Networks = []p2p.Network{{ID: network, Bootstrap: []string{fmt.Sprintf("/ip4/127.0.0.1/tcp/%d/p2p/%s", port, id)}}}
		s.SetDefaults()
		nd, err := p2p.New(s, s.Networks[0])
		if err != nil {
			return nil, err
		}
		return nd, nd.Start(ctx)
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

			// Each peer gets into its own network.
			b, err := dial(ctx, bs, "acme", acmePort, aID)
			if b != nil {
				defer func() { _ = b.Close() }()
			}
			if err != nil {
				return fmt.Errorf("b did not get into acme: %w", err)
			}
			c, err := dial(ctx, cs, "beta", betaPort, betaID)
			if c != nil {
				defer func() { _ = c.Close() }()
			}
			if err != nil {
				return fmt.Errorf("c did not get into beta: %w", err)
			}
			// And not into the other: b's acme key is not on beta's list, c's not on acme's.
			for _, x := range []struct {
				name    string
				s       p2p.Settings
				network string
				port    int
				id      fmt.Stringer
			}{{"b into beta", bs, "beta", betaPort, betaID}, {"c into acme", cs, "acme", acmePort, aID}} {
				x.s.Dir = filepath.Join(dir, "cross-"+x.network)
				if _, _, err := p2p.LoadKey(filepath.Join(x.s.Dir, x.network+".key"), true); err != nil {
					return err
				}
				nd, err := dial(ctx, x.s, x.network, x.port, x.id)
				if nd != nil {
					_ = nd.Close()
				}
				if err == nil {
					return fmt.Errorf("%s: a stranger got in", x.name)
				}
			}

			writeConfig(t, cfgPath, config(false))
			if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
				return err
			}
			waitFor("c still connected after the reload", func() bool { return !connected(c, betaID) })
			again, err := dial(ctx, cs, "beta", betaPort, betaID)
			if again != nil {
				_ = again.Close()
			}
			if err == nil {
				return fmt.Errorf("c got back in after it was disabled")
			}
			if !connected(b, aID) {
				return fmt.Errorf("the reload of beta cut b off acme")
			}
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error"}); err != nil {
		t.Fatal(err)
	}
}
