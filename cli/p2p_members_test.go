package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/p2p"
)

// The admin's round: `ca init` makes the CA and the log once; `admit` and `revoke` sign
// entries; `network` prints them; `publish` hands the log to a live bootstrap node that
// started from a copy of the log; `psk` writes a key once and never replaces it.
func TestP2PMembersCommands(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: acme\n", keys))
	ahto := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = &out, &errOut
		err := cmd.Run(t.Context(), append([]string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p"}, args...))
		return out.String(), err
	}

	if _, err := ahto("admit", "12D3KooWNotYet"); err == nil {
		t.Error("admit before ca init")
	}
	out, err := ahto("ca", "init")
	ca := regexp.MustCompile(`(?m)^ca: (ed25519:\S+)$`).FindStringSubmatch(out)
	if err != nil || ca == nil || !strings.Contains(out, "fingerprint: ") {
		t.Fatalf("ca init: %q %v", out, err)
	}
	if again, err := ahto("ca", "init"); err != nil || again != out {
		t.Errorf("a second ca init changed something: %q %v", again, err)
	}

	// The admin node's own key, and a bootstrap node with its key in another directory.
	if _, err := ahto("init"); err != nil {
		t.Fatal(err)
	}
	_, admin, err := p2p.LoadKey(filepath.Join(keys, "acme.key"), false)
	if err != nil {
		t.Fatal(err)
	}
	bs := p2p.Settings{Mode: p2p.ModeServer, Dir: filepath.Join(dir, "boot"), Listen: []string{"/ip4/127.0.0.1/tcp/0"}}
	bs.NAT = p2p.NAT{PortMap: new(false), AutoNAT: new(false), HolePunching: new(false)}
	_, boot, err := p2p.LoadKey(filepath.Join(bs.Dir, "acme.key"), true)
	if err != nil {
		t.Fatal(err)
	}

	if out, err := ahto("admit", boot.String(), "--name", "boot-1", "--role", "bootstrap", "--role", "relay", "--expires", "30d"); err != nil ||
		!strings.Contains(out, "entry 1: admit "+boot.String()+" (boot-1), roles bootstrap,relay, expires 20") {
		t.Fatalf("admit: %q %v", out, err)
	}
	if _, err := ahto("admit", admin.String(), "--name", "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := ahto("admit", "not-a-peer"); err == nil {
		t.Error("admit took a bad peer id")
	}
	if _, err := ahto("admit", boot.String(), "--expires", "soon"); err == nil || !strings.Contains(err.Error(), "--expires") {
		t.Errorf("admit took a bad --expires: %v", err)
	}
	if _, err := ahto("admit", boot.String(), "--role", "root"); err == nil {
		t.Error("admit took an unknown role")
	}

	// The bootstrap node starts from a copy of the log, as the docs say for the first time.
	log, err := os.ReadFile(filepath.Join(keys, "acme.members"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bs.Dir, "acme.members"), log, 0o600); err != nil {
		t.Fatal(err)
	}
	bs.Networks = []p2p.Network{{ID: "acme", CA: ca[1]}}
	bs.SetDefaults()
	bn, err := p2p.New(bs, bs.Networks[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bn.Close() })
	to := fmt.Sprintf("%s/p2p/%s", bn.Host().Addrs()[0], boot)

	_, newcomer, err := p2p.LoadKey(filepath.Join(dir, "laptop", "acme.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ahto("admit", newcomer.String(), "--name", "laptop-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := ahto("revoke", newcomer.String()); err != nil {
		t.Fatal(err)
	}
	out, err = ahto("network")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"network: acme", "ca: " + ca[1], "entries: 5,", "boot-1", "admin", "laptop-1"} {
		if !strings.Contains(out, want) {
			t.Errorf("network output lacks %q:\n%s", want, out)
		}
	}
	if !regexp.MustCompile(`(?m)^laptop-1 .*never +revoked$`).MatchString(out) {
		t.Errorf("laptop-1 is not shown revoked:\n%s", out)
	}

	out, err = ahto("publish", "--to", to)
	if err != nil || !strings.Contains(out, boot.String()+": ok") || !strings.Contains(out, "log: 5 entries") {
		t.Fatalf("publish: %q %v", out, err)
	}
	if n := bn.Log().Len(); n != 5 {
		t.Errorf("the bootstrap node has %d entries after publish, want 5", n)
	}
	if m, ok := bn.Log().Member(newcomer); !ok || !m.Revoked {
		t.Errorf("the bootstrap node does not know laptop-1 is revoked: %+v %v", m, ok)
	}
	if _, err := ahto("publish"); err == nil || !strings.Contains(err.Error(), "--to") {
		t.Errorf("publish with no bootstrap and no --to: %v", err)
	}

	out, err = ahto("psk")
	if err != nil || !strings.Contains(out, "psk: "+filepath.Join(keys, "acme.psk")) {
		t.Fatalf("psk: %q %v", out, err)
	}
	if _, err := p2p.LoadPSK(filepath.Join(keys, "acme.psk")); err != nil {
		t.Errorf("the psk file does not load: %v", err)
	}
	if _, err := ahto("psk"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("a second psk: %v", err)
	}
}

func TestParseExpires(t *testing.T) {
	now := time.Date(2026, 11, 24, 10, 0, 0, 500, time.UTC)
	for in, want := range map[string]time.Time{
		"":                          {},
		"30d":                       now.Add(30 * 24 * time.Hour).Truncate(time.Second),
		"720h":                      now.Add(720 * time.Hour).Truncate(time.Second),
		"2027-01-31":                time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC),
		"2027-01-31T08:00:00+02:00": time.Date(2027, 1, 31, 6, 0, 0, 0, time.UTC),
	} {
		if got, err := parseExpires(in, now); err != nil || !got.Equal(want) {
			t.Errorf("parseExpires(%q) = %v %v, want %v", in, got, err, want)
		}
	}
	for _, in := range []string{"soon", "0d", "-1h", "-3d", "31/01/2027"} {
		if _, err := parseExpires(in, now); err == nil {
			t.Errorf("parseExpires(%q) took it", in)
		}
	}
}
