package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/inorbithr/ahto/src/identity"
	"github.com/inorbithr/ahto/src/nodestats"
	"github.com/inorbithr/ahto/src/p2p"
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

// openInvite takes only an invite the CA signed, before it expires, for the fingerprint
// given.
func TestOpenInvite(t *testing.T) {
	f := newInviteFixture(t)
	now := time.Now()
	inv, l, err := openInvite(f.invite, f.fingerprint, now)
	if err != nil || inv.Network != "acme" || l.Len() != 1 || len(inv.Bootstrap) != 1 || inv.Bootstrap[0] != f.boot {
		t.Fatalf("open: %+v %v", inv, err)
	}

	// edit decodes the invite, changes it and encodes it again, keeping the signature.
	edit := func(change func(*nodeInvite)) string {
		b, err := base64.RawURLEncoding.DecodeString(f.invite)
		if err != nil {
			t.Fatal(err)
		}
		var v nodeInvite
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		change(&v)
		if b, err = json.Marshal(v); err != nil {
			t.Fatal(err)
		}
		return base64.RawURLEncoding.EncodeToString(b)
	}
	for name, c := range map[string]struct {
		text, fingerprint string
		at                time.Time
		want              string
	}{
		"wrong fingerprint": {f.invite, "sha256:0000", now, "fingerprint"},
		"expired":           {f.invite, f.fingerprint, inv.Expires, "expired"},
		"other bootstrap": {edit(func(v *nodeInvite) {
			v.Bootstrap = []string{"/ip4/203.0.113.9/tcp/4001/p2p/" + strings.Split(f.boot, "/p2p/")[1]}
		}), f.fingerprint, now, "signature"},
		"later expiry":  {edit(func(v *nodeInvite) { v.Expires = v.Expires.Add(time.Hour) }), f.fingerprint, now, "signature"},
		"other network": {edit(func(v *nodeInvite) { v.Network = "beta" }), f.fingerprint, now, "signature"},
		"no signature":  {edit(func(v *nodeInvite) { v.Sig = nil }), f.fingerprint, now, "signature"},
		"version":       {edit(func(v *nodeInvite) { v.V = 2 }), f.fingerprint, now, "version"},
		"not base64":    {"%%%", f.fingerprint, now, "does not read"},
	} {
		if _, _, err := openInvite(c.text, c.fingerprint, c.at); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

// Invite refuses what it cannot carry or would make wrong: a psk network, no bootstrap,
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
	psk := filepath.Join(f.dir, "acme.psk")
	writeConfig(t, psk, "")
	writeConfig(t, f.adminCfg, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: acme\n      psk_file: %s\n      listen: [/ip4/127.0.0.1/tcp/0]\n      bootstrap: [%s]\n", keys, psk, f.boot))
	if _, err := ahtoAt(t, f.adminCfg, "invite"); err == nil || !strings.Contains(err.Error(), "pre-shared key") {
		t.Errorf("invite for a psk network: %v", err)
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
		"invite":      inviteDomain,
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
