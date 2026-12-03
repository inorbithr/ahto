package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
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

// A psk invite carries the key sealed under a one-time code: the joiner with the code gets
// the same key file, 0600, and the settings point at it; a wrong or missing code, a second
// join and an expired invite are refused; and the key itself shows nowhere the node prints.
func TestP2PPSKInvite(t *testing.T) {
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
	code := regexp.MustCompile(`(?m)^code: (\S+) `).FindStringSubmatch(out)
	fp := regexp.MustCompile(`(?m)^fingerprint: (\S+) `).FindStringSubmatch(out)
	if err != nil || inv == nil || code == nil || fp == nil {
		t.Fatalf("psk invite: %q %v", out, err)
	}
	noLeak("invite output", out)
	if body, _ := base64.RawURLEncoding.DecodeString(inv[1]); len(body) == 0 || strings.Contains(string(body), code[1]) {
		t.Error("the invite carries its own code")
	} else {
		noLeak("invite body", string(body))
	}
	if !strings.Contains(out, "--code-file <file>") || !strings.Contains(out, EnvPrefix+"JOIN_CODE") || !strings.Contains(out, "shows in ps") {
		t.Errorf("the join hint does not prefer a file, stdin or the environment over --code:\n%s", out)
	}
	if strings.Contains(out, "--fingerprint <fingerprint> --code <code>") {
		t.Errorf("the join hint puts the code on the command line:\n%s", out)
	}
	if _, _, err := openInvite(inv[1], fp[1], time.Now().Add(2*time.Hour)); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Errorf("a psk invite past its 1h default life: %v", err)
	}

	keys := filepath.Join(f.dir, "laptop")
	cfgPath := filepath.Join(f.dir, "laptop.yaml")
	writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", keys))
	saved := filepath.Join(f.dir, "saved.yaml")
	writeConfig(t, saved, "")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	pskPath := filepath.Join(keys, "acme.psk")

	for name, args := range map[string][]string{
		"no code":    {"join", inv[1], "--fingerprint", fp[1]},
		"wrong code": {"join", inv[1], "--fingerprint", fp[1], "--code", "AAAAAAAAAAAAAAAAAAAAAA"},
	} {
		o, err := ahtoAt(t, cfgPath, args...)
		if err == nil || !strings.Contains(err.Error(), "--code") {
			t.Errorf("join with %s: %q %v", name, o, err)
			continue
		}
		noLeak(name+" output", o+err.Error())
		if _, serr := os.Stat(pskPath); serr == nil {
			t.Errorf("join with %s wrote the key file", name)
		}
		if b, _ := os.ReadFile(saved); strings.Contains(string(b), "acme") {
			t.Errorf("join with %s wrote the saved file:\n%s", name, b)
		}
	}

	out, err = ahtoAt(t, cfgPath, "join", inv[1], "--fingerprint", fp[1], "--code", code[1], "--p2p-listen", "/ip4/127.0.0.1/tcp/0")
	if err != nil || !strings.Contains(out, "peer id: ") {
		t.Fatalf("join: %q %v", out, err)
	}
	noLeak("join output", out)
	b, err := os.ReadFile(pskPath)
	if err != nil || !strings.Contains(string(b), hexKey) {
		t.Fatalf("the joiner's key file: %q %v", b, err)
	}
	if fi, _ := os.Stat(pskPath); fi.Mode().Perm() != 0o600 {
		t.Errorf("key file mode %v, want 0600", fi.Mode().Perm())
	}
	sb, _ := os.ReadFile(saved)
	if !strings.Contains(string(sb), "psk_file: acme.psk") {
		t.Errorf("saved file lacks psk_file:\n%s", sb)
	}
	noLeak("saved settings", string(sb))
	for _, args := range [][]string{{"network", "--network", "acme"}, {"id", "--network", "acme"}} {
		o, err := ahtoAt(t, cfgPath, args...)
		if err != nil {
			t.Errorf("%v: %v", args, err)
		}
		noLeak(args[0]+" output", o)
	}

	// The same invite again, with the right code, is refused: the node is in the network.
	if _, err := ahtoAt(t, cfgPath, "join", inv[1], "--fingerprint", fp[1], "--code", code[1]); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("a reused invite: %v", err)
	}
	// Opened under another network's name the seal does not open.
	if _, err := openPSK("other", code[1], mustSealed(t, inv[1])); err == nil {
		t.Error("a seal opened under another network id")
	}
}

// The code reaches join from a file, from stdin, from the environment and from --code; each
// opens the key, and a file wins over --code.
func TestP2PJoinCodeSources(t *testing.T) {
	f, hexKey := newPSKFixture(t)
	out, err := ahtoAt(t, f.adminCfg, "invite")
	inv := regexp.MustCompile(`(?m)^invite: (\S+)$`).FindStringSubmatch(out)
	code := regexp.MustCompile(`(?m)^code: (\S+) `).FindStringSubmatch(out)
	fp := regexp.MustCompile(`(?m)^fingerprint: (\S+) `).FindStringSubmatch(out)
	if err != nil || inv == nil || code == nil || fp == nil {
		t.Fatalf("psk invite: %q %v", out, err)
	}
	codeFile := filepath.Join(f.dir, "code.txt")
	if err := os.WriteFile(codeFile, []byte(code[1]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args  []string
		env   string
		stdin string
	}{
		"file":           {args: []string{"--code-file", codeFile}},
		"stdin":          {args: []string{"--code-file", "-"}, stdin: code[1] + "\n"},
		"env":            {env: code[1]},
		"flag":           {args: []string{"--code", code[1]}},
		"file over flag": {args: []string{"--code-file", codeFile, "--code", "AAAAAAAAAAAAAAAAAAAAAA"}},
	} {
		t.Run(name, func(t *testing.T) {
			p2pEnv(t)
			t.Setenv(EnvPrefix+"JOIN_CODE", c.env)
			saved := filepath.Join(f.dir, name+"-saved.yaml")
			writeConfig(t, saved, "")
			t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
			keys := filepath.Join(f.dir, name)
			cfgPath := filepath.Join(f.dir, name+".yaml")
			writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", keys))
			var o, eo bytes.Buffer
			cmd := New("test")
			cmd.Writer, cmd.ErrWriter, cmd.Reader = &o, &eo, strings.NewReader(c.stdin)
			args := append([]string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p", "join", inv[1], "--fingerprint", fp[1], "--p2p-listen", "/ip4/127.0.0.1/tcp/0"}, c.args...)
			if err := cmd.Run(t.Context(), args); err != nil {
				t.Fatalf("join: %v", err)
			}
			if b, err := os.ReadFile(filepath.Join(keys, "acme.psk")); err != nil || !strings.Contains(string(b), hexKey) {
				t.Errorf("key file: %q %v", b, err)
			}
		})
	}
	t.Run("oversized file", func(t *testing.T) {
		big := filepath.Join(f.dir, "big.txt")
		if err := os.WriteFile(big, []byte(strings.Repeat("A", 5000)), 0o600); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(f.dir, "big.yaml")
		writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, "bigkeys")))
		if _, err := ahtoAt(t, cfgPath, "join", inv[1], "--fingerprint", fp[1], "--code-file", big); err == nil || !strings.Contains(err.Error(), "more than") {
			t.Errorf("join with an oversized code file: %v", err)
		}
	})
	t.Run("missing file", func(t *testing.T) {
		cfgPath := filepath.Join(f.dir, "none.yaml")
		writeConfig(t, cfgPath, fmt.Sprintf("p2p:\n  dir: %s\n", filepath.Join(f.dir, "none")))
		if _, err := ahtoAt(t, cfgPath, "join", inv[1], "--fingerprint", fp[1], "--code-file", filepath.Join(f.dir, "absent")); err == nil || !strings.Contains(err.Error(), "--code-file") {
			t.Errorf("join with a missing code file: %v", err)
		}
	})
}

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

func mustSealed(t *testing.T, invite string) []byte {
	t.Helper()
	b, _ := base64.RawURLEncoding.DecodeString(invite)
	var inv nodeInvite
	if err := json.Unmarshal(b, &inv); err != nil || len(inv.PSK) == 0 {
		t.Fatalf("invite has no sealed psk: %v", err)
	}
	return inv.PSK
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
	admin := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, f.adminCfg)))
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath)))

	inv, err := admin.CreateInvite(t.Context(), &p2pv1.CreateInviteRequest{Network: "acme", TtlSeconds: 3600})
	if err != nil || inv.GetInvite() == "" || inv.GetFingerprint() != f.fingerprint || inv.GetCode() != "" {
		t.Fatalf("CreateInvite: %v %v", inv, err)
	}
	if left := time.Until(inv.GetExpires().AsTime()); left <= 0 || left > time.Hour {
		t.Errorf("expires in %s, want within the hour", left)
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
	res, err := node.JoinNetwork(t.Context(), &p2pv1.JoinNetworkRequest{Invite: inv.GetInvite(), Fingerprint: inv.GetFingerprint()})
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
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath)))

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
	node := p2p.NewServer(nil, nil).WithOps(p2pOps(ctxOf(t, cfgPath)))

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
