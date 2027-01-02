package cli

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"
	"go.yaml.in/yaml/v4"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"

	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/nodestats"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/p2p/invite"
	"github.com/inorbithr/ahto/src/protocol"
)

// ahtoAt runs `ahto p2p <args>` with the config at cfgPath and returns what it printed.
func ahtoAt(t *testing.T, cfgPath string, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	cmd := New("test")
	cmd.Writer, cmd.ErrWriter = &out, &errOut
	err := cmd.Run(t.Context(), append([]string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p"}, args...))
	return out.String(), err
}

// inviteFixture is an admin with a founded network acme and one bootstrap address, and
// the invite and fingerprint it printed.
type inviteFixture struct {
	dir, adminCfg, invite, fingerprint, boot string
}

func newInviteFixture(t *testing.T) inviteFixture {
	t.Helper()
	p2pEnv(t)
	dir := t.TempDir()
	_, bootID, err := p2p.LoadKey(filepath.Join(dir, "boot.key"), true)
	if err != nil {
		t.Fatal(err)
	}
	f := inviteFixture{dir: dir, adminCfg: filepath.Join(dir, "admin.yaml"), boot: "/ip4/127.0.0.1/tcp/4001/p2p/" + bootID.String()}
	writeConfig(t, f.adminCfg, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: acme\n      bootstrap: [%s]\n", filepath.Join(dir, "admin"), f.boot))
	if _, err := ahtoAt(t, f.adminCfg, "invite"); err == nil || !strings.Contains(err.Error(), "ca init") {
		t.Errorf("invite before ca init: %v", err)
	}
	if _, err := ahtoAt(t, f.adminCfg, "ca", "init"); err != nil {
		t.Fatal(err)
	}
	f.invite, f.fingerprint = inviteFrom(t, f.adminCfg)
	return f
}

// inviteFrom runs `ahto p2p invite` with the config at cfgPath and returns the invite and
// the fingerprint it printed.
func inviteFrom(t *testing.T, cfgPath string, args ...string) (invite, fingerprint string) {
	t.Helper()
	out, err := ahtoAt(t, cfgPath, append([]string{"invite"}, args...)...)
	inv := regexp.MustCompile(`(?m)^invite: (\S+)$`).FindStringSubmatch(out)
	fp := regexp.MustCompile(`(?m)^fingerprint: (\S+) `).FindStringSubmatch(out)
	if err != nil || inv == nil || fp == nil {
		t.Fatalf("invite: %q %v", out, err)
	}
	return inv[1], fp[1]
}

// A node joins from an invite: the network lands in the saved settings file next to what
// was there, the log and key land where serve looks, and the node then reads the network
// as the admin wrote it.
func TestP2PJoin(t *testing.T) {
	f := newInviteFixture(t)
	keys := filepath.Join(f.dir, "laptop")
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", keys))
	saved := filepath.Join(f.dir, "saved.yaml")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)

	if _, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", "sha256:nope"); err == nil || !strings.Contains(err.Error(), "do not join") {
		t.Errorf("join with the wrong fingerprint: %v", err)
	}
	if b, _ := os.ReadFile(saved); strings.Contains(string(b), "acme") {
		t.Errorf("a refused join wrote the saved file:\n%s", b)
	}

	out, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", strings.ToUpper(f.fingerprint)+" ", "--p2p-listen", "/ip4/127.0.0.1/tcp/0")
	id := regexp.MustCompile(`(?m)^peer id: (\S+)$`).FindStringSubmatch(out)
	if err != nil || id == nil || !strings.Contains(out, "settings: "+saved) {
		t.Fatalf("join: %q %v", out, err)
	}
	b, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"listen: 127.0.0.1:18099", "enabled: true", "id: acme", f.boot, "/ip4/127.0.0.1/tcp/0"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("saved file lacks %q:\n%s", want, b)
		}
	}

	// The node now reads acme from its settings: the same key, the same log.
	if got, err := ahtoAt(t, cfgPath, "id", "--network", "acme"); err != nil || strings.TrimSpace(got) != id[1] {
		t.Errorf("id after join: %q %v, want %s", got, err, id[1])
	}
	if got, err := ahtoAt(t, cfgPath, "network", "--network", "acme"); err != nil || !strings.Contains(got, f.fingerprint) {
		t.Errorf("network after join: %q %v", got, err)
	}
	if _, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", f.fingerprint); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("a second join: %v", err)
	}
}

// A join saves the invite's fingerprint with the network (issue #363), and a join that
// stopped after the settings write is finished by running it again (issue #362): the log
// and key come back, the settings keep one acme, and a finished join is still refused.
func TestP2PJoinFinishesAHalfJoin(t *testing.T) {
	f := newInviteFixture(t)
	keys := filepath.Join(f.dir, "laptop")
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", keys))
	saved := filepath.Join(f.dir, "saved.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	listen := []string{"--p2p-listen", "/ip4/127.0.0.1/tcp/0"}

	out, err := ahtoAt(t, cfgPath, append([]string{"join", f.invite, "--fingerprint", f.fingerprint}, listen...)...)
	id := regexp.MustCompile(`(?m)^peer id: (\S+)$`).FindStringSubmatch(out)
	if err != nil || id == nil {
		t.Fatalf("join: %q %v", out, err)
	}
	b, err := os.ReadFile(saved)
	if err != nil || !strings.Contains(string(b), "fingerprint: "+f.fingerprint) {
		t.Fatalf("the join did not save the fingerprint: %v\n%s", err, b)
	}

	// The crash: the settings are written, the log and the key are not.
	for _, name := range []string{"acme.members", "acme.key"} {
		if err := os.Remove(filepath.Join(keys, name)); err != nil {
			t.Fatal(err)
		}
	}
	out, err = ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", f.fingerprint)
	if err != nil || !strings.Contains(out, "peer id: ") || !strings.Contains(out, "finished the join") {
		t.Fatalf("the second join: %q %v", out, err)
	}
	if again, err := os.ReadFile(saved); err != nil || string(again) != string(b) {
		t.Errorf("the finished join changed the settings: %v\n%s", err, again)
	}
	if got, err := ahtoAt(t, cfgPath, "id", "--network", "acme"); err != nil || !strings.Contains(out, strings.TrimSpace(got)) {
		t.Errorf("the peer id after the finished join: %q %v; join printed %q", got, err, out)
	}
	if got, err := ahtoAt(t, cfgPath, "network", "--network", "acme"); err != nil || !strings.Contains(got, f.fingerprint) {
		t.Errorf("network after the finished join: %q %v", got, err)
	}
	if _, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", f.fingerprint); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("a join of a finished network: %v", err)
	}

	// A half join with a log that has entries keeps them; the key alone is made again.
	if err := os.Remove(filepath.Join(keys, "acme.key")); err != nil {
		t.Fatal(err)
	}
	logBefore, _ := os.ReadFile(filepath.Join(keys, "acme.members"))
	if _, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", f.fingerprint); err != nil {
		t.Errorf("a join with only the key missing: %v", err)
	}
	if logAfter, _ := os.ReadFile(filepath.Join(keys, "acme.members")); !bytes.Equal(logBefore, logAfter) {
		t.Error("the finished join rewrote the log")
	}
}

// A half join from before the pin has no fingerprint saved: finishing it saves the invite's
// (issue #383), after the CA check, and the node then checks its log against it.
func TestP2PJoinHalfJoinSavesTheFingerprint(t *testing.T) {
	f := newInviteFixture(t)
	keys := filepath.Join(f.dir, "laptop")
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", keys))
	saved := filepath.Join(f.dir, "saved.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	if _, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", f.fingerprint); err != nil {
		t.Fatal(err)
	}
	// The old half join: no fingerprint in the settings, no log, no key.
	b, err := os.ReadFile(saved)
	if err != nil {
		t.Fatal(err)
	}
	old := regexp.MustCompile(`(?m)^\s*fingerprint: \S+\n`).ReplaceAll(b, nil)
	if bytes.Equal(old, b) {
		t.Fatalf("no fingerprint line to remove:\n%s", b)
	}
	if err := os.WriteFile(saved, old, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"acme.members", "acme.key"} {
		if err := os.Remove(filepath.Join(keys, name)); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", f.fingerprint); err != nil || !strings.Contains(out, "peer id: ") {
		t.Fatalf("finishing the old half join: %q %v", out, err)
	}
	got, err := os.ReadFile(saved)
	if err != nil || strings.Count(string(got), "id: acme") != 1 || !strings.Contains(string(got), "fingerprint: "+f.fingerprint) {
		t.Errorf("the finished join did not save the fingerprint once: %v\n%s", err, got)
	}
	if _, err := ahtoAt(t, cfgPath, "network", "--network", "acme"); err != nil {
		t.Errorf("network after the pinned finish: %v", err)
	}
}

// A half join is finished only under the CA and fingerprint the settings hold.
func TestP2PJoinHalfJoinRefusesAnotherNetworkCA(t *testing.T) {
	f := newInviteFixture(t)
	other := newInviteFixture(t) // an acme with another CA
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, "laptop")))
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(f.dir, "saved.yaml"))
	if _, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", f.fingerprint); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(f.dir, "laptop", "acme.members")); err != nil {
		t.Fatal(err)
	}
	if _, err := ahtoAt(t, cfgPath, "join", other.invite, "--fingerprint", other.fingerprint); err == nil || !strings.Contains(err.Error(), "CA") {
		t.Errorf("a half join finished under another CA: %v", err)
	}
}

// With no SETTINGS_FILE a first join creates settings.yaml in the user config directory;
// a blank saved file is taken as empty.
func TestP2PJoinCreatesTheDefaultSavedFile(t *testing.T) {
	f := newInviteFixture(t)
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, "laptop")))
	t.Setenv(EnvPrefix+"SETTINGS_FILE", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(f.dir, "xdg"))
	if _, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", f.fingerprint); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(SavedFile(EnvPrefix, ""))
	if err != nil || !strings.Contains(string(b), "id: acme") || !strings.Contains(string(b), "enabled: true") {
		t.Errorf("default saved file: %q %v", b, err)
	}

	// A blank saved file is the same as none.
	saved := filepath.Join(f.dir, "blank.yaml")
	writeConfig(t, saved, "\n  \n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	cfgPath = filepath.Join(f.dir, "desk.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, "desk")))
	if _, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", f.fingerprint); err != nil {
		t.Errorf("join over a blank saved file: %v", err)
	}
}

// Join refuses where it cannot save: a config file that sets p2p.networks itself (the saved file would hide those networks).
func TestP2PJoinRefusesWhereItCannotSave(t *testing.T) {
	f := newInviteFixture(t)
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, "laptop")))
	saved := filepath.Join(f.dir, "saved.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: home\n", filepath.Join(f.dir, "laptop")))
	_, err := ahtoAt(t, cfgPath, "join", f.invite, "--fingerprint", f.fingerprint)
	if err == nil || !strings.Contains(err.Error(), "p2p.networks is set in "+cfgPath) || !strings.Contains(err.Error(), "id: acme") {
		t.Errorf("join over a config that sets p2p.networks: %v", err)
	}
	if _, err := os.Stat(saved); !os.IsNotExist(err) {
		t.Errorf("a refused join wrote the saved file: %v", err)
	}
}

// The command says when nothing in the invite can be dialed from another host.
func TestP2PInviteWarnsHostOnly(t *testing.T) {
	f := newInviteFixture(t)
	const want = "warning: no address in this invite can be dialed from another host"
	if out, err := ahtoAt(t, f.adminCfg, "invite"); err != nil || !strings.Contains(out, want) {
		t.Errorf("a loopback-only invite: %q %v", out, err)
	}
	lan := strings.Replace(f.boot, "127.0.0.1", "192.0.2.7", 1)
	if out, err := ahtoAt(t, f.adminCfg, "invite", "--bootstrap", lan); err != nil || strings.Contains(out, want) {
		t.Errorf("an invite with a reachable address: %q %v", out, err)
	}
}

// Invite refuses what it cannot carry or would make wrong: no bootstrap,
// a ttl out of range.
func TestP2PInviteRefuses(t *testing.T) {
	f := newInviteFixture(t)
	if _, err := ahtoAt(t, f.adminCfg, "invite", "--ttl", "200h"); err == nil || !strings.Contains(err.Error(), "--ttl") {
		t.Errorf("ttl over the cap: %v", err)
	}
	out, err := ahtoAt(t, f.adminCfg, "invite", "--ttl", "1h", "--bootstrap", f.boot+"x")
	if err != nil || !strings.Contains(out, "expires: ") {
		t.Errorf("invite with --bootstrap: %q %v", out, err)
	}

	keys := filepath.Join(f.dir, "admin")
	writeConfig(t, f.adminCfg, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: acme\n", keys))
	if _, err := ahtoAt(t, f.adminCfg, "invite"); err == nil || !strings.Contains(err.Error(), "no bootstrap") {
		t.Errorf("invite with no bootstrap: %v", err)
	}
}

// pskFixture is an admin whose network acme has a pre-shared key and the TCP bootstrap.
func newPSKFixture(t *testing.T) (f inviteFixture, hexKey string) {
	t.Helper()
	f = newInviteFixture(t)
	keys := filepath.Join(f.dir, "admin")
	writeConfig(t, f.adminCfg, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: acme\n      psk_file: acme.psk\n      listen: [/ip4/127.0.0.1/tcp/0]\n      bootstrap: [%s]\n", keys, f.boot))
	if _, err := ahtoAt(t, f.adminCfg, "psk"); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(keys, "acme.psk"))
	if err != nil {
		t.Fatal(err)
	}
	return f, strings.TrimSpace(strings.Split(string(b), "\n")[2])
}

// pskNode joins the psk network of f under its own data dir and saved settings file, and
// returns its config path, peer id, grant key and the invite id the join printed.
func pskNode(t *testing.T, f inviteFixture, invite, fingerprint, name string) (cfg, peerID, grantKey, inviteID string) {
	t.Helper()
	cfg = filepath.Join(f.dir, name+".yaml")
	writeConfig(t, cfg, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, name)))
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(f.dir, name+"-saved.yaml"))
	out, err := ahtoAt(t, cfg, "join", invite, "--fingerprint", fingerprint, "--p2p-listen", "/ip4/127.0.0.1/tcp/0")
	id := regexp.MustCompile(`(?m)^peer id: (\S+)$`).FindStringSubmatch(out)
	gk := regexp.MustCompile(`(?m)^grant key: (\S+)$`).FindStringSubmatch(out)
	inv := regexp.MustCompile(`--invite (\S+)`).FindStringSubmatch(out)
	if err != nil || id == nil || gk == nil || inv == nil {
		t.Fatalf("join %s: %q %v", name, out, err)
	}
	return cfg, id[1], gk[1], inv[1]
}

// A psk invite no longer carries the key, sealed or not, and no code: the invite, what
// invite prints and what join prints and saves show none of the key's encodings.
func TestP2PPSKInviteCarriesNoKey(t *testing.T) {
	f, hexKey := newPSKFixture(t)
	raw, _ := hex.DecodeString(hexKey)
	leaks := []string{hexKey, base64.StdEncoding.EncodeToString(raw), base64.RawURLEncoding.EncodeToString(raw)}
	noLeak := func(what, text string) {
		t.Helper()
		for _, l := range leaks {
			if strings.Contains(text, l) {
				t.Errorf("%s shows the pre-shared key", what)
			}
		}
	}
	out, err := ahtoAt(t, f.adminCfg, "invite")
	inv := regexp.MustCompile(`(?m)^invite: (\S+)$`).FindStringSubmatch(out)
	fp := regexp.MustCompile(`(?m)^fingerprint: (\S+) `).FindStringSubmatch(out)
	if err != nil || inv == nil || fp == nil {
		t.Fatalf("psk invite: %q %v", out, err)
	}
	noLeak("invite output", out)
	if regexp.MustCompile(`(?m)^code: `).MatchString(out) || !strings.Contains(out, "--grant") {
		t.Errorf("the invite output still has a code, or does not name the grant:\n%s", out)
	}
	body, _ := base64.RawURLEncoding.DecodeString(inv[1])
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["psk"]; ok {
		t.Errorf("the invite body has a psk field: %s", body)
	}
	if string(m["needs_psk"]) != "true" {
		t.Errorf("the invite does not say the network needs a key: %s", body)
	}
	noLeak("invite body", string(body))

	cfg, _, gk, _ := pskNode(t, f, inv[1], fp[1], "laptop")
	pskPath := filepath.Join(f.dir, "laptop", "acme.psk")
	if _, err := os.Stat(pskPath); err == nil {
		t.Error("join wrote a key file before any grant")
	}
	sb, _ := os.ReadFile(filepath.Join(f.dir, "laptop-saved.yaml"))
	if !strings.Contains(string(sb), "psk_file: acme.psk") {
		t.Errorf("saved file lacks psk_file:\n%s", sb)
	}
	noLeak("saved settings", string(sb))
	if o, err := ahtoAt(t, cfg, "network", "--network", "acme"); err != nil {
		t.Error(err)
	} else {
		noLeak("network output", o)
	}
	mk, _ := filepath.Glob(filepath.Join(f.dir, "laptop", "*.x25519"))
	if len(mk) != 1 {
		t.Fatalf("grant key files: %v", mk)
	}
	xb, _ := os.ReadFile(mk[0])
	if strings.Contains(string(xb), gk) {
		t.Error("the grant key file holds the public key text, not the private key")
	}
}

// The whole flow: join prints a grant key, `admit --grant` prints a grant, and `join --grant`
// writes the same key file, 0600. A grant sealed to node B used on node C is refused and
// writes nothing.
func TestP2PGrantFlow(t *testing.T) {
	f, hexKey := newPSKFixture(t)
	invite, fp := inviteFrom(t, f.adminCfg)
	cfgB, peerB, gkB, invB := pskNode(t, f, invite, fp, "bee")
	cfgC, peerC, gkC, _ := pskNode(t, f, invite, fp, "cee")
	if gkB == gkC {
		t.Fatal("two nodes, one grant key")
	}
	admit := func(peerID, gk string, extra ...string) (string, error) {
		return ahtoAt(t, f.adminCfg, append([]string{"admit", peerID, "--network", "acme", "--grant", gk}, extra...)...)
	}
	// A bad grant key stops the admit before the log changes.
	if _, err := admit(peerB, "not-a-key", "--invite", invB); err == nil {
		t.Error("admit with a bad grant key")
	}
	if o, _ := ahtoAt(t, f.adminCfg, "network", "--network", "acme"); strings.Contains(o, peerB) {
		t.Errorf("a failed admit signed the peer:\n%s", o)
	}
	out, err := admit(peerB, gkB, "--invite", invB)
	gr := regexp.MustCompile(`(?m)^grant: (\S+)$`).FindStringSubmatch(out)
	if err != nil || gr == nil {
		t.Fatalf("admit --grant: %q %v", out, err)
	}
	if strings.Contains(out, hexKey) {
		t.Error("admit shows the key in the clear")
	}
	// Used on C: refused, nothing written.
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(f.dir, "cee-saved.yaml"))
	if _, err := ahtoAt(t, cfgC, "join", "--grant", gr[1]); err == nil || !strings.Contains(err.Error(), "sealed to peer "+peerB) {
		t.Errorf("a grant for B used on C: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "cee", "acme.psk")); err == nil {
		t.Error("C has a key file after a refused grant")
	}
	_ = peerC
	// Used on B: opens.
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(f.dir, "bee-saved.yaml"))
	if o, err := ahtoAt(t, cfgB, "join", "--grant", gr[1]); err != nil || !strings.Contains(o, "acme.psk") {
		t.Fatalf("join --grant on B: %q %v", o, err)
	}
	pskPath := filepath.Join(f.dir, "bee", "acme.psk")
	if b, err := os.ReadFile(pskPath); err != nil || !strings.Contains(string(b), hexKey) {
		t.Fatalf("B's key file: %q %v", b, err)
	}
	if fi, _ := os.Stat(pskPath); fi.Mode().Perm() != 0o600 {
		t.Errorf("key file mode %v, want 0600", fi.Mode().Perm())
	}
	// A key file is never replaced.
	if _, err := ahtoAt(t, cfgB, "join", "--grant", gr[1]); err == nil {
		t.Error("a second join --grant replaced the key file")
	}
}

// testBinding is the admit entry and deadline the fixture grants follow.
func testBinding() grantBinding {
	return grantBinding{Index: 3, Hash: "abc123", Expires: time.Now().Add(time.Hour).Truncate(time.Second)}
}

// grantFixture is a CA, a psk, a node key pair and a grant sealed to that node.
func grantFixture(t *testing.T) (ca crypto.PrivKey, caPub ed25519.PublicKey, psk []byte, id peer.ID, x *ecdh.PrivateKey, text string) {
	t.Helper()
	ca, _, err := crypto.GenerateEd25519Key(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := ca.GetPublic().Raw()
	caPub = ed25519.PublicKey(raw)
	_, nodePub, _ := crypto.GenerateEd25519Key(rand.Reader)
	id, _ = peer.IDFromPublicKey(nodePub)
	psk = bytes.Repeat([]byte{0x5a}, pskLen)
	x, _ = ecdh.X25519().GenerateKey(rand.Reader)
	text, err = makeGrant(ca, "acme", id, x.PublicKey().Bytes(), psk, testBinding())
	if err != nil {
		t.Fatal(err)
	}
	return
}

// A grant opens on the node it was sealed to and on no other: another node's X25519 key
// fails, and so does the right key under another peer id.
func TestGrantOpensOnlyOnItsNode(t *testing.T) {
	_, caPub, psk, id, x, text := grantFixture(t)
	g, err := decodeGrant(text)
	if err != nil {
		t.Fatal(err)
	}
	got, err := openGrant(g, caPub, "acme", id, x, time.Now())
	if err != nil || !bytes.Equal(got, psk) {
		t.Fatalf("the node it was sealed to: %v", err)
	}
	other, _ := ecdh.X25519().GenerateKey(rand.Reader)
	if _, err := openGrant(g, caPub, "acme", id, other, time.Now()); err == nil {
		t.Error("another node's X25519 key opened the grant")
	}
	_, otherPub, _ := crypto.GenerateEd25519Key(rand.Reader)
	otherID, _ := peer.IDFromPublicKey(otherPub)
	if _, err := openGrant(g, caPub, "acme", otherID, x, time.Now()); err == nil {
		t.Error("the grant opened under another peer id")
	}
	if _, err := openGrant(g, caPub, "other", id, x, time.Now()); err == nil {
		t.Error("the grant opened under another network")
	}
}

// A grant signed by another CA, or changed after the CA signed it, is refused.
func TestGrantRefusesBadSignatureAndTampering(t *testing.T) {
	_, caPub, _, id, x, text := grantFixture(t)
	g, _ := decodeGrant(text)

	otherCA, _, _ := crypto.GenerateEd25519Key(rand.Reader)
	oraw, _ := otherCA.GetPublic().Raw()
	if _, err := openGrant(g, ed25519.PublicKey(oraw), "acme", id, x, time.Now()); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Errorf("a grant checked against another CA: %v", err)
	}
	bad := g
	bad.Sig = append([]byte{}, g.Sig...)
	bad.Sig[0] ^= 1
	if _, err := openGrant(bad, caPub, "acme", id, x, time.Now()); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Errorf("a grant with a bad signature: %v", err)
	}
	for name, mut := range map[string]func(*pskGrant){
		"sealed":  func(g *pskGrant) { g.Sealed = append([]byte{}, g.Sealed...); g.Sealed[len(g.Sealed)-1] ^= 1 },
		"eph":     func(g *pskGrant) { g.Eph = append([]byte{}, g.Eph...); g.Eph[0] ^= 1 },
		"peer":    func(g *pskGrant) { g.Peer = "12D3KooWtampered" },
		"network": func(g *pskGrant) { g.Network = "other" },
		"index":   func(g *pskGrant) { g.Index++ },
		"hash":    func(g *pskGrant) { g.Hash = "other" },
		"expires": func(g *pskGrant) { g.Expires += 3600 },
	} {
		tampered := g
		mut(&tampered)
		if _, err := openGrant(tampered, caPub, tampered.Network, id, x, time.Now()); err == nil {
			t.Errorf("a grant with a changed %s opened", name)
		}
	}
	// Re-signed by an attacker with their own key, the sealed psk is still theirs to choose
	// only if the CA signs: a grant whose signature is dropped is refused.
	g.Sig = nil
	if _, err := openGrant(g, caPub, "acme", id, x, time.Now()); err == nil {
		t.Error("an unsigned grant opened")
	}
}

// The seal binds the admit index, hash and expiry on its own, not only through the CA's
// signature: a grant the CA signs again over a changed index, hash or expiry, with the
// original sealed psk and ephemeral key kept, must fail on the seal. This pins the AAD and
// the HKDF info; the tamper table above stops at the signature and cannot.
func TestGrantSealBindsItsTerms(t *testing.T) {
	ca, caPub, psk, id, x, text := grantFixture(t)
	g, _ := decodeGrant(text)
	if got, err := openGrant(g, caPub, "acme", id, x, time.Now()); err != nil || !bytes.Equal(got, psk) {
		t.Fatalf("the untouched grant: %v", err)
	}
	for name, mut := range map[string]func(*pskGrant){
		"index":   func(g *pskGrant) { g.Index++ },
		"hash":    func(g *pskGrant) { g.Hash = "other" },
		"expires": func(g *pskGrant) { g.Expires += 60 },
	} {
		r := g
		mut(&r)
		msg, err := r.signed()
		if err != nil {
			t.Fatal(err)
		}
		if r.Sig, err = ca.Sign(msg); err != nil {
			t.Fatal(err)
		}
		if _, err := openGrant(r, caPub, "acme", id, x, time.Now()); err == nil {
			t.Errorf("a grant re-signed over a changed %s opened", name)
		} else if !strings.Contains(err.Error(), "grant key") {
			t.Errorf("changed %s: failed before the seal: %v", name, err)
		}
	}
}

// Each layer of the seal binds the terms alone. openGrant mixes the terms into the HKDF info
// and into the AAD, so dropping either one leaves the other to fail the open; this checks
// each directly, with the other layer held fixed.
func TestGrantSealLayersBindAlone(t *testing.T) {
	_, _, psk, id, x, text := grantFixture(t)
	g, _ := decodeGrant(text)
	b := grantBinding{Index: g.Index, Hash: g.Hash, Expires: time.Unix(g.Expires, 0)}
	eph, err := ecdh.X25519().NewPublicKey(g.Eph)
	if err != nil {
		t.Fatal(err)
	}
	shared, _ := x.ECDH(eph)
	key := func(b grantBinding) []byte {
		k, err := grantSealKey(shared, g.Eph, x.PublicKey().Bytes(), g.Network, g.Peer, b)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	k := key(b)
	if got, err := gcmOpen(k, grantAAD(g.Network, g.Peer, b), g.Sealed); err != nil || !bytes.Equal(got, psk) {
		t.Fatalf("the seal under its own terms: %v", err)
	}
	for name, c := range map[string]grantBinding{
		"index":   {Index: b.Index + 1, Hash: b.Hash, Expires: b.Expires},
		"hash":    {Index: b.Index, Hash: "other", Expires: b.Expires},
		"expires": {Index: b.Index, Hash: b.Hash, Expires: b.Expires.Add(time.Minute)},
	} {
		// AAD alone: the right key, the changed terms in the AAD.
		if _, err := gcmOpen(k, grantAAD(g.Network, g.Peer, c), g.Sealed); err == nil {
			t.Errorf("the AAD does not bind the %s", name)
		}
		// HKDF info alone: a changed term must derive another key.
		if bytes.Equal(key(c), k) {
			t.Errorf("the HKDF info does not bind the %s", name)
		}
	}
	if bytes.Equal(grantAAD("acme", id.String(), b), grantAAD("other", id.String(), b)) {
		t.Error("the AAD does not bind the network")
	}
}

// A grant past its deadline is refused, even with a good signature and the right key.
func TestGrantExpires(t *testing.T) {
	_, caPub, psk, id, x, text := grantFixture(t)
	g, _ := decodeGrant(text)
	exp := time.Unix(g.Expires, 0)
	if got, err := openGrant(g, caPub, "acme", id, x, exp.Add(-time.Second)); err != nil || !bytes.Equal(got, psk) {
		t.Fatalf("before the deadline: %v", err)
	}
	if _, err := openGrant(g, caPub, "acme", id, x, exp.Add(time.Second)); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("an expired grant: %v", err)
	}
}

// The node's own membership log decides what a signed, unexpired grant may still do: the admit
// entry must be the one it follows, and the peer must not have been revoked since.
func TestCheckGrantLog(t *testing.T) {
	ca, caPub, _, id, _, _ := grantFixture(t)
	l := p2p.NewLog("acme", caPub)
	if _, err := l.Add(ca, p2p.Entry{Action: p2p.ActGenesis, Key: mustPublicCA(t, ca)}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	g := pskGrant{Peer: id.String(), Index: 1}
	// The log has not reached entry 1: it cannot say, so the grant passes.
	if err := checkGrantLog(g, l, now); err != nil {
		t.Errorf("a log without the admit entry: %v", err)
	}
	if err := checkGrantLog(g, nil, now); err != nil {
		t.Errorf("no log: %v", err)
	}
	admit, err := l.Add(ca, p2p.Entry{Action: p2p.ActAdmit, Peer: id.String()})
	if err != nil {
		t.Fatal(err)
	}
	_, head := l.Head()
	g.Hash = head
	if err := checkGrantLog(g, l, now); err != nil {
		t.Errorf("the admit it follows: %v", err)
	}
	// A grant that names another index or another hash is refused.
	wrongIdx := g
	wrongIdx.Index = 0
	if err := checkGrantLog(wrongIdx, l, now); err == nil {
		t.Error("a grant following the genesis entry passed")
	}
	wrongHash := g
	wrongHash.Hash = "deadbeef"
	if err := checkGrantLog(wrongHash, l, now); err == nil {
		t.Error("a grant with another entry hash passed")
	}
	_ = admit
	// After a revoke the same grant is refused, with the log longer than the admit.
	if _, err := l.Add(ca, p2p.Entry{Action: p2p.ActRevoke, Peer: id.String()}); err != nil {
		t.Fatal(err)
	}
	if err := checkGrantLog(g, l, now); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Errorf("a grant after revoke: %v", err)
	}
}

func mustPublicCA(t *testing.T, k crypto.PrivKey) string {
	t.Helper()
	s, err := p2p.PublicCA(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// The whole flow with a revoke: the admin admits B with a grant, revokes B, and B's log has the
// revoke; B's join --grant is refused and writes nothing. An expired grant is refused too.
func TestP2PGrantAfterRevokeAndExpiry(t *testing.T) {
	f, _ := newPSKFixture(t)
	invite, fp := inviteFrom(t, f.adminCfg)
	cfgB, peerB, gkB, invB := pskNode(t, f, invite, fp, "bee")
	out, err := ahtoAt(t, f.adminCfg, "admit", peerB, "--network", "acme", "--grant", gkB, "--invite", invB, "--grant-ttl", "1h")
	gr := regexp.MustCompile(`(?m)^grant: (\S+)$`).FindStringSubmatch(out)
	if err != nil || gr == nil {
		t.Fatalf("admit --grant: %q %v", out, err)
	}
	if _, err := ahtoAt(t, f.adminCfg, "admit", peerB, "--network", "acme", "--grant", gkB, "--grant-ttl", "999h"); err == nil {
		t.Error("a grant ttl beyond the maximum")
	}
	if _, err := ahtoAt(t, f.adminCfg, "revoke", peerB, "--network", "acme"); err != nil {
		t.Fatal(err)
	}
	// B receives the log with the admit and the revoke.
	adminLog, err := os.ReadFile(filepath.Join(f.dir, "admin", "acme.members"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.dir, "bee", "acme.members"), adminLog, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(f.dir, "bee-saved.yaml"))
	if _, err := ahtoAt(t, cfgB, "join", "--grant", gr[1]); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Errorf("a grant after revoke: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "bee", "acme.psk")); err == nil {
		t.Error("B has a key file after a refused grant")
	}
}

// An invite from the sealed-psk format is refused with the new flow named, before anything is saved.
// A psk network takes tcp bootstrap addresses only; a quic one is refused at invite time.
func TestP2PPSKInviteRefusesQUICBootstrap(t *testing.T) {
	f, _ := newPSKFixture(t)
	quic := strings.Replace(f.boot, "/tcp/4001", "/udp/4001/quic-v1", 1)
	out, err := ahtoAt(t, f.adminCfg, "invite", "--bootstrap", quic)
	if err == nil || !strings.Contains(err.Error(), "TCP only") || out != "" {
		t.Errorf("psk invite with a quic bootstrap: %q %v", out, err)
	}
	if _, err := ahtoAt(t, f.adminCfg, "invite", "--bootstrap", f.boot); err != nil {
		t.Errorf("psk invite with a tcp bootstrap: %v", err)
	}
}

// TestSignatureDomainsDistinct lists every domain prefix ahto signs or hashes under. No
// prefix may equal or begin another, or one signed message could pass as another kind.
// The two membership-log prefixes are unexported in p2p and pinned by its TestLogDomains.
func TestSignatureDomainsDistinct(t *testing.T) {
	domains := map[string]string{
		"sign-in":     identity.SignContext,
		"possession":  identity.PossessionContext,
		"node stats":  nodestats.Domain,
		"invite":      invite.Domain,
		"grant":       grantDomain,
		"grant seal":  grantSealDomain,
		"members v1":  "ahto/members/v1\n",
		"members v2":  "ahto/members/v2\x00",
		"person hash": "ahto/person/v1\n",
	}
	for a, da := range domains {
		for b, db := range domains {
			if a != b && strings.HasPrefix(db, da) {
				t.Errorf("domain %s (%q) begins domain %s (%q)", a, da, b, db)
			}
		}
	}
}

// A join prints the invite id, and `admit --invite` spends it: the log takes one peer
// under an invite and refuses the next, in the same run and in a later one (each ahtoAt
// reads the log file again, as a restart does).
func TestP2PInviteAdmitsOnce(t *testing.T) {
	f := newInviteFixture(t)
	join := func(name string) (peerID, inviteID string) {
		cfg := filepath.Join(f.dir, name+".yaml")
		writeConfig(t, cfg, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, name)))
		t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(f.dir, name+"-saved.yaml"))
		out, err := ahtoAt(t, cfg, "join", f.invite, "--fingerprint", f.fingerprint)
		id := regexp.MustCompile(`(?m)^peer id: (\S+)$`).FindStringSubmatch(out)
		inv := regexp.MustCompile(`--invite (\S+)`).FindStringSubmatch(out)
		if err != nil || id == nil || inv == nil {
			t.Fatalf("join %s: %q %v", name, out, err)
		}
		return id[1], inv[1]
	}
	p1, inv := join("one")
	p2, inv2 := join("two")
	if inv != inv2 {
		t.Fatalf("one invite, two ids: %s %s", inv, inv2)
	}
	if _, err := ahtoAt(t, f.adminCfg, "admit", p1, "--network", "acme", "--invite", inv); err != nil {
		t.Fatal(err)
	}
	if _, err := ahtoAt(t, f.adminCfg, "admit", p2, "--network", "acme", "--invite", inv); err == nil || !strings.Contains(err.Error(), "spent") {
		t.Errorf("a second peer under the invite: %v", err)
	}
	if out, err := ahtoAt(t, f.adminCfg, "network", "--network", "acme"); err != nil || strings.Contains(out, p2) {
		t.Errorf("the refused peer is in the log: %q %v", out, err)
	}
}

// ctxOf runs a throwaway `ahto p2p` subcommand with the config at cfgPath and returns the
// context it ran in: the one `ahto serve` hands the gateway, with the settings and the
// saved file.
func ctxOf(t *testing.T, cfgPath string) context.Context {
	t.Helper()
	var got context.Context
	cmd := New("test")
	for _, c := range cmd.Commands {
		if c.Name == "p2p" {
			c.Commands = append(c.Commands, &ucli.Command{Name: "probe", Action: func(ctx context.Context, _ *ucli.Command) error { got = ctx; return nil }})
		}
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p", "probe"}); err != nil {
		t.Fatal(err)
	}
	return got
}

// The gateway makes an invite and joins from one over P2PService (issue #281), through the
// same functions the commands run: an admin's CreateInvite gives what `invite` prints, a
// node's JoinNetwork saves the network and answers the peer ID, and every refusal the
// command has is a refusal here.
func TestP2PServiceInviteAndJoin(t *testing.T) {
	f := newInviteFixture(t)
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, "laptop")))
	saved := filepath.Join(f.dir, "saved.yaml")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	admin := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, f.adminCfg), nil))
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath), nil))

	inv, err := admin.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "acme", TtlSeconds: 3600})
	if err != nil || inv.GetInvite() == "" || inv.GetFingerprint() != f.fingerprint || inv.GetNeedsPsk() {
		t.Fatalf("CreateInvite: %v %v", inv, err)
	}
	if left := time.Until(inv.GetExpires().AsTime()); left <= 0 || left > time.Hour {
		t.Errorf("expires in %s, want within the hour", left)
	}
	if !inv.GetHostOnly() {
		t.Error("an invite that carries only a loopback address is not flagged host_only")
	}
	lan := strings.Replace(f.boot, "127.0.0.1", "192.0.2.7", 1)
	if r, err := admin.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "acme", Bootstrap: []string{f.boot, lan}}); err != nil || r.GetHostOnly() {
		t.Errorf("an invite with an address other hosts can dial: host_only %v, %v", r.GetHostOnly(), err)
	}
	if _, err := admin.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "acme", TtlSeconds: 8 * 24 * 3600}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("a ttl over 168h: %v", err)
	}
	if _, err := admin.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("no network: %v", err)
	}

	if _, err := node.JoinNetwork(t.Context(), &p2pv1.JoinNetworkRequest{Invite: inv.GetInvite(), Fingerprint: "sha256:nope"}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "do not join") {
		t.Errorf("join with the wrong fingerprint: %v", err)
	}
	// An invite link does for both fields (issue #1950); one without f= still needs the other.
	link := "https://ahto.dev/join#v=1&i=" + inv.GetInvite()
	if _, err := node.JoinNetwork(t.Context(), &p2pv1.JoinNetworkRequest{Invite: link}); status.Code(err) != codes.InvalidArgument || !strings.Contains(err.Error(), "are required") {
		t.Errorf("a link without f= and no fingerprint: %v", err)
	}
	res, err := node.JoinNetwork(t.Context(), &p2pv1.JoinNetworkRequest{Invite: link + "&f=" + inv.GetFingerprint()})
	if err != nil || res.GetPeerId() == "" || res.GetNetwork() != "acme" || !res.GetRestartRequired() || res.GetInviteId() == "" {
		t.Fatalf("JoinNetwork: %v %v", res, err)
	}
	if b, _ := os.ReadFile(saved); !strings.Contains(string(b), "id: acme") {
		t.Errorf("saved file lacks the network:\n%s", b)
	}
	// The gateway still runs the networks it started with, so a second join of the same
	// network is read from the saved file and refused.
	if _, err := node.JoinNetwork(t.Context(), &p2pv1.JoinNetworkRequest{Invite: inv.GetInvite(), Fingerprint: inv.GetFingerprint()}); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("a second join: %v", err)
	}
	if _, err := p2p.NewServer(nil, nil).CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "acme"}); status.Code(err) != codes.Unimplemented {
		t.Errorf("a server with no ops: %v", err)
	}
}

// The whole join of a psk network over P2PService, no command: the admin makes the invite
// (needs_psk), the node joins and answers a grant key (the key file next to its node key),
// the admin admits it with that key and gets a grant, and the node's FinishJoin writes the
// psk. The node's service started before the join, as the gateway does, so FinishJoin finds
// the network in the saved file. A grant opens on that node only, once, with the log's entry.
func TestP2PServicePSKJoinFlow(t *testing.T) {
	f, hexKey := newPSKFixture(t)
	nodeDir := filepath.Join(f.dir, "laptop")
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", nodeDir))
	saved := filepath.Join(f.dir, "saved.yaml")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	admin := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, f.adminCfg), nil))
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath), nil))
	ctx := t.Context()

	inv, err := admin.CreateInvite(ctx, &p2pv1.CreateInviteRequest{Network: "acme", Bootstrap: []string{f.boot}})
	if err != nil || !inv.GetNeedsPsk() {
		t.Fatalf("CreateInvite: %v %v", inv, err)
	}
	joined, err := node.JoinNetwork(ctx, &p2pv1.JoinNetworkRequest{Invite: inv.GetInvite(), Fingerprint: inv.GetFingerprint(), Listen: []string{"/ip4/127.0.0.1/tcp/0"}})
	if err != nil || joined.GetGrantKey() == "" {
		t.Fatalf("JoinNetwork: %v %v", joined, err)
	}
	// The grant key is the public half of the key file beside the node key.
	x, err := loadGrantKey(filepath.Join(nodeDir, "acme.key.x25519"), false)
	if err != nil || base64.RawURLEncoding.EncodeToString(x.PublicKey().Bytes()) != joined.GetGrantKey() {
		t.Fatalf("grant key does not match acme.key.x25519: %v", err)
	}
	// No key yet: the finish refuses a grant that is not one.
	if _, err := node.FinishJoin(ctx, &p2pv1.FinishJoinRequest{Grant: "nope"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("FinishJoin with junk: %v", err)
	}
	if _, err := node.FinishJoin(ctx, &p2pv1.FinishJoinRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("FinishJoin with no grant: %v", err)
	}
	if _, err := admin.AdmitMember(ctx, &p2pv1.AdmitMemberRequest{Network: "acme", PeerId: joined.GetPeerId(), InviteId: joined.GetInviteId(), GrantKey: "!!"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("AdmitMember with a bad grant key: %v", err)
	}
	if _, err := admin.AdmitMember(ctx, &p2pv1.AdmitMemberRequest{Network: "acme", PeerId: joined.GetPeerId(), GrantKey: joined.GetGrantKey(), GrantTtlSeconds: -1}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("AdmitMember with a negative ttl: %v", err)
	}
	if _, err := admin.AdmitMember(ctx, &p2pv1.AdmitMemberRequest{Network: "acme", PeerId: "junk"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("AdmitMember with a bad peer id: %v", err)
	}
	adm, err := admin.AdmitMember(ctx, &p2pv1.AdmitMemberRequest{
		Network: "acme", PeerId: joined.GetPeerId(), Name: "laptop", InviteId: joined.GetInviteId(),
		GrantKey: joined.GetGrantKey(), GrantTtlSeconds: 3600,
	})
	if err != nil || adm.GetGrant() == "" || adm.GetEntryIndex() < 1 || adm.GetPeerId() != joined.GetPeerId() {
		t.Fatalf("AdmitMember: %v %v", adm, err)
	}
	if left := time.Until(adm.GetGrantExpires().AsTime()); left <= 0 || left > time.Hour {
		t.Errorf("grant expires in %s, want within the hour", left)
	}
	if strings.Contains(adm.String(), hexKey) {
		t.Errorf("the answer shows the key in the clear")
	}
	// A second peer under the spent invite is refused.
	if _, err := admin.AdmitMember(ctx, &p2pv1.AdmitMemberRequest{Network: "acme", PeerId: inv.GetFingerprint(), InviteId: joined.GetInviteId()}); err == nil {
		t.Errorf("a second admit under the invite passed")
	}
	fin, err := node.FinishJoin(ctx, &p2pv1.FinishJoinRequest{Grant: adm.GetGrant()})
	if err != nil || fin.GetNetwork() != "acme" || !fin.GetRestartRequired() {
		t.Fatalf("FinishJoin: %v %v", fin, err)
	}
	got, err := os.ReadFile(fin.GetPskFile())
	if err != nil || !strings.Contains(string(got), hexKey) {
		t.Errorf("the psk file does not hold the network's key: %v", err)
	}
	// The same grant opens on the admin's node? No: it is sealed to the joiner's key only.
	if _, err := admin.FinishJoin(ctx, &p2pv1.FinishJoinRequest{Grant: adm.GetGrant()}); err == nil {
		t.Errorf("the grant opened on a node it was not made for")
	}
}

// A network with no pre-shared key admits with no grant key, and the answer has no grant.
func TestP2PServiceAdmitWithoutPSK(t *testing.T) {
	f := newInviteFixture(t)
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, "laptop")))
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(f.dir, "saved.yaml"))
	writeConfig(t, filepath.Join(f.dir, "saved.yaml"), "protocol:\n  listen: 127.0.0.1:18099\n")
	admin := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, f.adminCfg), nil))
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath), nil))
	joined, err := node.JoinNetwork(t.Context(), &p2pv1.JoinNetworkRequest{Invite: f.invite, Fingerprint: f.fingerprint})
	if err != nil || joined.GetGrantKey() != "" {
		t.Fatalf("JoinNetwork: %v %v", joined, err)
	}
	adm, err := admin.AdmitMember(t.Context(), &p2pv1.AdmitMemberRequest{Network: "acme", PeerId: joined.GetPeerId(), Name: "laptop", InviteId: joined.GetInviteId(), Roles: []string{"member"}})
	if err != nil || adm.GetGrant() != "" || adm.GetGrantExpires() != nil || len(adm.GetRoles()) == 0 {
		t.Fatalf("AdmitMember: %v %v", adm, err)
	}
	// No bootstrap peer answers, so the publish fails with UNAVAILABLE, and still tells the log.
	if _, err := admin.PublishLog(t.Context(), &p2pv1.PublishLogRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("PublishLog with no network: %v", err)
	}
	if _, err := admin.FinishJoin(t.Context(), &p2pv1.FinishJoinRequest{Grant: "x"}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("FinishJoin on a network with no psk: %v", err)
	}
}

// P2PService.CreateNetwork and `ahto p2p init --save` run createNetwork: a Personal network
// (no CA, admits from a peer list) lands in the saved file with this node's key, and a
// second one of the same id is refused.
func TestP2PServiceCreateNetwork(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(dir, "p2p")))
	saved := filepath.Join(dir, "saved.yaml")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath), nil))

	res, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "home"})
	if err != nil || res.GetPeerId() == "" || res.GetNetwork() != "home" || !res.GetRestartRequired() {
		t.Fatalf("CreateNetwork: %v %v", res, err)
	}
	b, _ := os.ReadFile(saved)
	if !strings.Contains(string(b), "id: home") || strings.Contains(string(b), "ca:") {
		t.Errorf("saved file:\n%s", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "p2p", "home.key")); err != nil {
		t.Errorf("node key: %v", err)
	}
	if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "home"}); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("a second create: %v", err)
	}
	if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{}); status.Code(err) != codes.InvalidArgument {
		t.Errorf("no id: %v", err)
	}
}

// Settings and key failures are not the caller's bad argument: an existing id is
// ALREADY_EXISTS, a saved file that cannot be read is FAILED_PRECONDITION, a key that cannot
// be made is INTERNAL and leaves no network in the settings, and parallel creates all land.
func TestP2PServiceCreateNetworkCodesAndLock(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(dir, "p2p")))
	saved := filepath.Join(dir, "saved.yaml")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath), nil))

	// The key cannot be made (its path is a directory): INTERNAL, and nothing saved.
	if err := os.MkdirAll(filepath.Join(dir, "p2p", "blocked.key"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "blocked"}); status.Code(err) != codes.Internal {
		t.Errorf("a key that cannot be made: %v", err)
	}
	if b, _ := os.ReadFile(saved); strings.Contains(string(b), "blocked") {
		t.Errorf("settings name a network with no key:\n%s", b)
	}

	// Parallel creates: every network is in the file.
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: fmt.Sprintf("net%d", i), Listen: []string{fmt.Sprintf("/ip4/127.0.0.1/tcp/%d", 18330+i)}}); err != nil {
				t.Errorf("create net%d: %v", i, err)
			}
		}()
	}
	wg.Wait()
	b, _ := os.ReadFile(saved)
	for i := range 8 {
		if !strings.Contains(string(b), fmt.Sprintf("id: net%d\n", i)) {
			t.Errorf("net%d lost from the saved file:\n%s", i, b)
		}
	}

	// The saved file cannot be read as settings: FAILED_PRECONDITION.
	writeConfig(t, saved, "protocol: [not, a, map\n")
	if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "later"}); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("an unreadable saved file: %v", err)
	}
}

// A second network made with no listen gets free ports of its own, and a psk network joined
// next to it gets TCP-only addresses: both used to be refused by the settings check
// ("each network sets its own listen", "a psk works over TCP only"; issue #1583).
func TestP2PServiceSecondNetworkPicksListen(t *testing.T) {
	f, _ := newPSKFixture(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(dir, "p2p")))
	saved := filepath.Join(dir, "saved.yaml")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(dir, "admin-saved.yaml")) // another machine
	admin := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, f.adminCfg), nil))
	ctx := t.Context()
	inv, err := admin.CreateInvite(ctx, &p2pv1.CreateInviteRequest{Network: "acme", Bootstrap: []string{f.boot}})
	if err != nil || !inv.GetNeedsPsk() {
		t.Fatalf("CreateInvite: %v %v", inv, err)
	}
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath), nil))

	for _, id := range []string{"home", "work"} {
		if _, err := node.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: id}); err != nil {
			t.Fatalf("CreateNetwork %s: %v", id, err)
		}
	}
	if _, err := node.JoinNetwork(ctx, &p2pv1.JoinNetworkRequest{Invite: inv.GetInvite(), Fingerprint: inv.GetFingerprint()}); err != nil {
		t.Fatalf("JoinNetwork of a psk network: %v", err)
	}
	b, _ := os.ReadFile(saved)
	var doc struct {
		P2P p2p.Settings `yaml:"p2p"`
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	ports := map[string]string{}
	for _, n := range doc.P2P.Networks {
		switch n.ID {
		case "home":
			if len(n.Listen) != 0 {
				t.Errorf("the first network keeps the default listen: %v", n.Listen)
			}
		case "work", "acme":
			if len(n.Listen) == 0 {
				t.Errorf("%s has no listen of its own:\n%s", n.ID, b)
			}
			for _, a := range n.Listen {
				if n.ID == "acme" && strings.Contains(a, "quic") {
					t.Errorf("a psk network listens on %s", a)
				}
				if other, ok := ports[a]; ok {
					t.Errorf("%s and %s both listen on %s", n.ID, other, a)
				}
				ports[a] = n.ID
			}
		}
	}
	if len(doc.P2P.Networks) != 3 {
		t.Errorf("networks: %+v", doc.P2P.Networks)
	}
}

// A non-psk network joined next to another with no listen gets free ports of its own, the
// same pick CreateNetwork makes: a TCP port and the same UDP port. An explicit listen that
// collides is still refused, and the networks already saved are left as they were (issue #1651).
func TestP2PServiceSecondJoinPicksListen(t *testing.T) {
	f := newInviteFixture(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(dir, "p2p")))
	saved := filepath.Join(dir, "saved.yaml")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	admin := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, f.adminCfg), nil))
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath), nil))
	ctx := t.Context()
	read := func() map[string]p2p.Network {
		b, _ := os.ReadFile(saved)
		var doc struct {
			P2P p2p.Settings `yaml:"p2p"`
		}
		if err := yaml.Unmarshal(b, &doc); err != nil {
			t.Fatal(err)
		}
		m := map[string]p2p.Network{}
		for _, n := range doc.P2P.Networks {
			m[n.ID] = n
		}
		return m
	}

	for _, id := range []string{"home", "work"} {
		if _, err := node.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: id}); err != nil {
			t.Fatalf("CreateNetwork %s: %v", id, err)
		}
	}
	before := read()
	inv, err := admin.CreateInvite(ctx, &p2pv1.CreateInviteRequest{Network: "acme", Bootstrap: []string{f.boot}})
	if err != nil || inv.GetNeedsPsk() {
		t.Fatalf("CreateInvite: %v %v", inv, err)
	}
	req := &p2pv1.JoinNetworkRequest{Invite: inv.GetInvite(), Fingerprint: inv.GetFingerprint(), Listen: before["work"].Listen}
	if _, err := node.JoinNetwork(ctx, req); status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonSettingsInvalid {
		t.Fatalf("a join on another network's listen: %v", err)
	}
	if _, ok := read()["acme"]; ok {
		t.Fatal("the refused join was saved")
	}

	if _, err := node.JoinNetwork(ctx, &p2pv1.JoinNetworkRequest{Invite: inv.GetInvite(), Fingerprint: inv.GetFingerprint()}); err != nil {
		t.Fatalf("JoinNetwork with no listen: %v", err)
	}
	after := read()
	acme := after["acme"]
	if len(acme.Listen) != 2 {
		t.Fatalf("acme listen = %v, want a TCP and a UDP address", acme.Listen)
	}
	var tcp, udp string
	for _, a := range acme.Listen {
		parts := strings.Split(a, "/")
		switch {
		case strings.Contains(a, "/tcp/"):
			tcp = parts[len(parts)-1]
		case strings.Contains(a, "/udp/") && strings.Contains(a, "quic"):
			udp = parts[len(parts)-2]
		}
	}
	if tcp == "" || tcp != udp {
		t.Errorf("acme listen = %v, want the same TCP and UDP port", acme.Listen)
	}
	for _, id := range []string{"home", "work"} {
		if !reflect.DeepEqual(before[id], after[id]) {
			t.Errorf("%s changed: %+v -> %+v", id, before[id], after[id])
		}
		for _, a := range after[id].Listen {
			if slices.Contains(acme.Listen, a) {
				t.Errorf("acme and %s both listen on %s", id, a)
			}
		}
	}
}

// A psk network joined on a node whose p2p.listen holds the QUIC listener is saved with TCP-only
// listen addresses, not refused with "a psk works over TCP only" (issue #1583).
func TestP2PServicePSKJoinWithQUICListener(t *testing.T) {
	f, _ := newPSKFixture(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n  listen: [/ip4/0.0.0.0/udp/4311/quic-v1, /ip4/0.0.0.0/tcp/4311]\n", filepath.Join(dir, "p2p")))
	saved := filepath.Join(dir, "saved.yaml")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	admin := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, f.adminCfg), nil))
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath), nil))
	inv, err := admin.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "acme", Bootstrap: []string{f.boot}})
	if err != nil || !inv.GetNeedsPsk() {
		t.Fatalf("CreateInvite: %v %v", inv, err)
	}
	if _, err := node.JoinNetwork(t.Context(), &p2pv1.JoinNetworkRequest{Invite: inv.GetInvite(), Fingerprint: inv.GetFingerprint()}); err != nil {
		t.Fatalf("JoinNetwork: %v", err)
	}
	b, _ := os.ReadFile(saved)
	if !strings.Contains(string(b), "/ip4/0.0.0.0/tcp/4311") || strings.Contains(string(b), "quic") {
		t.Errorf("the psk network is not saved with TCP-only listen:\n%s", b)
	}
}

// A create whose new entry fails the settings check answers FAILED_PRECONDITION with the
// reason settings_invalid and a message that names the field; an existing id stays
// ALREADY_EXISTS; the other refusals of the path carry reasons too.
func TestP2PServiceCreateNetworkReasons(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "node.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(dir, "p2p")))
	saved := filepath.Join(dir, "saved.yaml")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath), nil))

	_, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "bad", Listen: []string{"not-an-address"}})
	if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != ReasonSettingsInvalid || !strings.Contains(err.Error(), "listen") {
		t.Errorf("a create whose settings do not hold: %v (reason %q)", err, protocol.Reason(err))
	}
	if b, _ := os.ReadFile(saved); strings.Contains(string(b), "bad") {
		t.Errorf("the refused network was saved:\n%s", b)
	}
	if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "home"}); err != nil {
		t.Fatal(err)
	}
	if _, err := node.CreateNetwork(t.Context(), &p2pv1.CreateNetworkRequest{Network: "home"}); status.Code(err) != codes.AlreadyExists {
		t.Errorf("a second create: %v", err)
	}
	if _, err := node.JoinNetwork(t.Context(), &p2pv1.JoinNetworkRequest{Invite: "garbage", Fingerprint: "x"}); status.Code(err) != codes.InvalidArgument || protocol.Reason(err) != ReasonInviteInvalid {
		t.Errorf("a join with a bad invite: %v (reason %q)", err, protocol.Reason(err))
	}
}

// Join takes the whole invite link (issue #1950): the invite and the fingerprint come out of
// it, the output says so, a fingerprint given apart must be the same one, and no output or
// error holds the invite.
func TestP2PJoinLink(t *testing.T) {
	f := newInviteFixture(t)
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, "laptop")))
	saved := filepath.Join(f.dir, "saved.yaml")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\n")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	link := "ahto://join#v=1&i=" + f.invite + "&f=" + strings.ToUpper(f.fingerprint) + "&n=acme"

	noInvite := func(name, text string) {
		t.Helper()
		if strings.Contains(text, f.invite[:16]) || strings.Contains(text, f.invite[len(f.invite)-16:]) {
			t.Errorf("%s holds the invite", name)
		}
	}
	for _, c := range []struct {
		name, says string
		args       []string
	}{
		{"other fingerprint", "differ", []string{link, "--fingerprint", "ffff"}},
		{"version", "version", []string{strings.Replace(link, "v=1", "v=2", 1)}},
		{"base", "not an invite link", []string{strings.Replace(link, "ahto://join", "https://example.org/join", 1)}},
		{"link without f", "--fingerprint", []string{"ahto://join#v=1&i=" + f.invite}},
		{"wrong f", "do not join", []string{"ahto://join#v=1&i=" + f.invite + "&f=ffff"}},
		{"bare without fingerprint", "--fingerprint", []string{f.invite}},
	} {
		out, err := ahtoAt(t, cfgPath, append([]string{"join"}, c.args...)...)
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want %q", c.name, err, c.says)
		}
		if err != nil {
			noInvite(c.name, out+err.Error())
		}
	}
	if b, _ := os.ReadFile(saved); strings.Contains(string(b), "acme") {
		t.Errorf("a refused join wrote the saved file:\n%s", b)
	}

	out, err := ahtoAt(t, cfgPath, "join", link)
	if err != nil || !strings.Contains(out, "from the link: the invite and the fingerprint\n") {
		t.Fatalf("join by link: %q %v", out, err)
	}
	noInvite("output", out)
}
