package cli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	ucli "github.com/urfave/cli/v3"
)

// A public node refuses to start with its sign-in on a network it does not hold the CA key of: one it
// only joined, or the entry of a bootstrap node of another's network (id, ca, announce, listen, no
// bootstrap list). It also refuses one that is another of its networks under a second id.
func TestPublicNodeAuthorityIsItsOwn(t *testing.T) {
	dir := t.TempDir()
	ca := func(id string) string { // the CA key `ahto p2p ca init` keeps, and the ca it names
		k, _, err := p2p.LoadEd25519(filepath.Join(dir, id+".ca.key"), true)
		if err != nil {
			t.Fatal(err)
		}
		return p2p.FormatCA(k.Public().(ed25519.PublicKey))
	}
	own := p2p.Network{ID: "demo", CA: ca("demo"), Authority: p2p.Authority{Member: true}}
	// What the demo's relay entry looks like in another's network: no bootstrap list, no CA key here.
	relayEntry := p2p.Network{ID: "studio", CA: "ed25519:AAAA", Announce: []string{"/dns4/demo.example/tcp/4001"}, Listen: []string{"/ip4/0.0.0.0/tcp/4001"}}
	asAuthority := relayEntry
	asAuthority.Authority.Member = true
	joined := asAuthority
	joined.Bootstrap = []string{"/ip4/192.0.2.1/tcp/4001/p2p/12D3KooWExample"}
	stale := own // a copied or stale key file: the ca no longer matches it
	stale.ID, stale.CA = "stale", own.CA
	if err := os.WriteFile(filepath.Join(dir, "stale.ca.key"), []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	twin := own
	twin.ID = "demo-alias"
	nets := func(n ...p2p.Network) p2p.Settings { return p2p.Settings{Enabled: true, Dir: dir, Networks: n} }
	for _, c := range []struct {
		name string
		s    Settings
		want string // a substring of the refusal, "" for none
	}{
		{"own network for sign-in, relay member of another", Settings{Public: true, P2P: nets(own, relayEntry)}, ""},
		{"the demo's relay entry with authority.member", Settings{Public: true, P2P: nets(asAuthority)}, "founded"},
		{"the network it joined", Settings{Public: true, P2P: nets(joined, own)}, "founded"},
		{"a key file that is not the CA's", Settings{Public: true, P2P: nets(stale)}, "founded"},
		{"the same network twice", Settings{Public: true, P2P: nets(own, twin)}, "same network"},
		{"not public: a team's gateway may", Settings{P2P: nets(asAuthority)}, ""},
		{"public with sign-in off", Settings{Public: true, P2P: nets(relayEntry)}, ""},
		{"p2p off", Settings{Public: true, P2P: p2p.Settings{Dir: dir, Networks: []p2p.Network{asAuthority}}}, ""},
	} {
		err := c.s.publicAuthority(true)
		switch {
		case c.want == "" && err != nil, c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "PRIVATE") {
			t.Errorf("%s: the refusal names key material", c.name)
		}
	}
	// It is part of Validate, not a second validator.
	bad := Settings{Public: true, P2P: nets(asAuthority)}
	if err := bad.Validate(); err == nil || !strings.Contains(err.Error(), "founded") {
		t.Errorf("Validate does not carry the check: %v", err)
	}
}

// A public node keeps the P2P, phone-link and picture services, and the debugger, out of its
// catalog with sign-in on as well as off; allow_remote leaves them out while sign-in is off. The
// admin listener is never started for a public node.
func TestPublicNodeKeepsDenyListsWithSignIn(t *testing.T) {
	remote := Settings{Protocol: protocol.Settings{AllowRemote: true}}
	pub := Settings{Public: true}
	for _, c := range []struct {
		name   string
		s      Settings
		signIn bool
		deny   bool
	}{
		{"public, sign-in off", pub, false, true},
		{"public, sign-in on", pub, true, true},
		{"allow_remote, sign-in off", remote, false, true},
		{"allow_remote, sign-in on: an admin governs it", remote, true, false},
		{"loopback", Settings{}, true, false},
	} {
		if got := denyP2P(c.s, c.signIn); got != c.deny {
			t.Errorf("%s: deny %v, want %v", c.name, got, c.deny)
		}
	}
	if d := debugDeny(true); slices.Contains(d, "debug.*") || len(d) == 0 || slices.Contains(d, "debug.GetNodeStats") {
		t.Errorf("sign-in on denies by name but GetNodeStats: %v", d)
	}
	pub.Protocol = protocol.Settings{AllowRemote: true, AdminListen: "127.0.0.1:8081"}
	for _, identity := range []bool{false, true} {
		if a := adminAddr(pub, identity); a != "" {
			t.Errorf("a public node ran the admin listener %q (sign-in %v)", a, identity)
		}
	}
}

// `config` only prints the settings, so a public sign-in setting whose CA key is in another user's
// data dir prints and exits 0 (issue 1861); serve with the same settings, and a reload, still refuse
// it, and the shape check (the same network twice) still refuses on `config` too.
func TestConfigPrintSkipsCAKeyCheck(t *testing.T) {
	dir := t.TempDir()                                                                     // holds no CA key
	other, _, err := p2p.LoadEd25519(filepath.Join(t.TempDir(), "elsewhere.ca.key"), true) // the service user's key
	if err != nil {
		t.Fatal(err)
	}
	ca := p2p.FormatCA(other.Public().(ed25519.PublicKey))
	body := func(extra string) string {
		return "public: true\np2p:\n  enabled: true\n  dir: " + dir + "\n  networks:\n    - id: demo\n      ca: \"" + ca + "\"\n      authority: {member: true}\n" + extra
	}
	out, err := runCLI(t, body(""), "config")
	if err != nil || !strings.Contains(out, "public: true") {
		t.Fatalf("config: %v, %q, want it printed", err, out)
	}
	if _, err := runCLI(t, body(""), "serve"); err == nil || !strings.Contains(err.Error(), "founded") {
		t.Fatalf("serve: %v, want the CA refusal", err)
	}
	if _, err := runCLI(t, body("    - id: demo\n      ca: \""+ca+"\"\n"), "config"); err == nil || !strings.Contains(err.Error(), "same network") {
		t.Fatalf("config with a twin network: %v, want the shape refusal", err)
	}

	// A reload loads with the full checks: the file turns public after the first load.
	path := filepath.Join(t.TempDir(), "ahto.yaml")
	if err := os.WriteFile(path, []byte("log:\n  level: error\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPrefix+"CONFIG", "")
	var got error
	cmd := New("test")
	cmd.Commands = append(cmd.Commands, &ucli.Command{Name: "reloadprobe", Action: func(ctx context.Context, _ *ucli.Command) error {
		if err := os.WriteFile(path, []byte(body("")), 0o600); err != nil {
			return err
		}
		_, _, got = reloadSettings(ctx)
		return nil
	}})
	cmd.Writer, cmd.ErrWriter = &bytes.Buffer{}, &bytes.Buffer{}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", path, "reloadprobe"}); err != nil {
		t.Fatal(err)
	}
	if got == nil || !strings.Contains(got.Error(), "founded") {
		t.Fatalf("reload: %v, want the CA refusal", got)
	}
}
