package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
)

// A node that holds a v1 membership log and a v2 identity log names its network by one
// fingerprint in node stats: the one ListNetworks answers, which `node stats verify` matches
// and `--fingerprint` compares with. The sign-in fingerprint is another value and stays out
// of the document (issue #1851).
func TestNodeStatsNameTheNetworkByTheListNetworksFingerprint(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	p2pDir := filepath.Join(dir, "p2p")
	cfgPath := filepath.Join(dir, "founder.yaml")
	body := func(ca string) string {
		return fmt.Sprintf("p2p:\n  enabled: true\n  dir: %s\n  nat: {port_map: false, autonat: false, hole_punching: false}\n  networks:\n    - {id: acme, ca: %q, listen: [/ip4/127.0.0.1/tcp/0], authority: {member: true}}\n", p2pDir, ca)
	}
	writeConfig(t, cfgPath, body(""))
	run := func(args ...string) {
		t.Helper()
		c := New("test")
		c.Writer, c.ErrWriter = &bytes.Buffer{}, &bytes.Buffer{}
		if err := c.Run(t.Context(), append([]string{"ahto", "--config", cfgPath, "--log-level", "error"}, args...)); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	run("p2p", "ca", "init")
	// The network admits by members once its config names the CA the log was founded with.
	s := p2p.Settings{Dir: p2pDir, Networks: []p2p.Network{{ID: "acme", Authority: p2p.Authority{Member: true}}}}
	s.SetDefaults()
	k, _, err := p2p.LoadEd25519(s.CAKeyPath(s.Networks[0]), false)
	if err != nil {
		t.Fatal(err)
	}
	writeConfig(t, cfgPath, body(p2p.FormatCA(k.Public().(ed25519.PublicKey))))

	o := Options{EnvPrefix: EnvPrefix}
	ran := false
	cmd := &ucli.Command{
		Name: "ahto", Flags: Flags(o), Before: Before[Settings](o), Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, c *ucli.Command) error {
			cfg, _ := config.FromContext[Settings](ctx)
			who, svc, stop, err := serveP2P(ctx)
			if err != nil {
				return err
			}
			defer stop()
			m := who.member()
			if m == nil {
				t.Fatal("no identity on an authority.member network")
			}
			coll := nodeStats(c, cfg, m, svc, time.Now())
			if coll == nil {
				t.Fatal("no stats collector")
			}
			var signIn string
			for end := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) { // the founding commits in the background
				if signIn, err = m.svc.Fingerprint(); err == nil {
					break
				}
				if time.Now().After(end) {
					t.Fatalf("no sign-in fingerprint: %v", err)
				}
			}
			stats, err := coll.Fingerprint()
			if err != nil {
				t.Fatal(err)
			}
			list, err := svc.ListNetworks(ctx, &p2pv1.ListNetworksRequest{})
			if err != nil || len(list.GetNetworks()) != 1 {
				t.Fatalf("list: %v %v", list, err)
			}
			if listed := list.GetNetworks()[0].GetFingerprint(); stats != listed {
				t.Fatalf("stats name %s, ListNetworks names %s", stats, listed)
			}
			if stats == signIn {
				t.Fatalf("the test needs both logs: stats and sign-in fingerprint are both %s", stats)
			}
			ran = true
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "--lake", filepath.Join(dir, "lake")}); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("the check did not run")
	}
	_ = os.RemoveAll(dir)
}
