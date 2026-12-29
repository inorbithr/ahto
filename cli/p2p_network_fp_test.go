package cli

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/p2p"
)

// `ahto p2p network` prints the fingerprint the sign-in challenge names next to the log's own,
// which differ, on the node that founded the network. A member node of the authority has no
// genesis file, so it says so instead of printing the log's fingerprint as the sign-in one.
func TestP2PNetworkPrintsTheSignInFingerprint(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	founder, member := filepath.Join(dir, "founder"), filepath.Join(dir, "member")
	run := func(cfgPath string, args ...string) string {
		t.Helper()
		var out bytes.Buffer
		cmd := New("test")
		cmd.Writer, cmd.ErrWriter = &out, &bytes.Buffer{}
		if err := cmd.Run(t.Context(), append([]string{"ahto", "--config", cfgPath, "--log-level", "error", "p2p"}, args...)); err != nil {
			t.Fatalf("p2p %v: %v", args, err)
		}
		return out.String()
	}
	cfg := func(name, p2pDir string) string {
		path := filepath.Join(dir, name+".yaml")
		writeConfig(t, path, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: acme\n      authority: {member: true}\n", p2pDir))
		return path
	}
	founderCfg := cfg("founder", founder)
	run(founderCfg, "ca", "init")
	out := run(founderCfg, "network", "--network", "acme")
	v1 := regexp.MustCompile(`(?m)^fingerprint: (\S+)$`).FindStringSubmatch(out)
	v2 := regexp.MustCompile(`(?m)^sign-in fingerprint: (\S+)$`).FindStringSubmatch(out)
	if v1 == nil || v2 == nil || v1[1] == v2[1] {
		t.Fatalf("the founder must print both fingerprints, and they differ:\n%s", out)
	}
	s := p2p.Settings{Dir: founder, Networks: []p2p.Network{{ID: "acme", Authority: p2p.Authority{Member: true}}}}
	s.SetDefaults()
	if got, err := signInFingerprint(s, s.Networks[0]); err != nil || got != v2[1] {
		t.Fatalf("signInFingerprint %q, %v; printed %q", got, err, v2[1])
	}

	// The settings of a network that CreateNetwork made name its CA: the same line. With the CA of
	// another network the file is not this one's, and that is said.
	ca := regexp.MustCompile(`(?m)^ca: (\S+)$`).FindStringSubmatch(out)
	if ca == nil {
		t.Fatalf("no ca line:\n%s", out)
	}
	withCA := func(name, key string) string {
		path := filepath.Join(dir, name+".yaml")
		writeConfig(t, path, fmt.Sprintf("p2p:\n  dir: %s\n  networks:\n    - id: acme\n      ca: %s\n      authority: {member: true}\n", founder, key))
		return path
	}
	if got := run(withCA("with-ca", ca[1]), "network", "--network", "acme"); !strings.Contains(got, "sign-in fingerprint: "+v2[1]+"\n") {
		t.Fatalf("with its ca in the settings the founder must print the same sign-in fingerprint %s:\n%s", v2[1], got)
	}
	stranger := s
	stranger.Networks = []p2p.Network{{ID: "acme", CA: otherCA(t), Authority: p2p.Authority{Member: true}}}
	if got, err := signInFingerprint(stranger, stranger.Networks[0]); err == nil || got != "" {
		t.Fatalf("a genesis of another CA: %q, %v; want an error", got, err)
	}

	// A member: the log of the network is here; the identity log's entries arrive by sync
	// (what the authority group's FSM does with each committed entry), and the genesis is kept
	// once the log first holds one, so the member prints the founder's sign-in fingerprint.
	ms := p2p.Settings{Dir: member, Networks: []p2p.Network{{ID: "acme", Authority: p2p.Authority{Member: true}}}}
	ms.SetDefaults()
	log, err := os.ReadFile(s.LogPath(s.Networks[0]))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(ms.LogPath(ms.Networks[0])), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ms.LogPath(ms.Networks[0]), log, 0o600); err != nil {
		t.Fatal(err)
	}
	memberCfg := cfg("member", member)
	out = run(memberCfg, "network", "--network", "acme")
	if !strings.Contains(out, "sign-in fingerprint: not kept on this node yet") || strings.Contains(out, "sign-in fingerprint: "+v1[1]) {
		t.Fatalf("a member with no synced identity log must not print a sign-in fingerprint:\n%s", out)
	}
	founded, err := p2p.LoadLogV2(s.GenesisPath(s.Networks[0]), "acme", nil)
	if err != nil || founded.Len() < 2 {
		t.Fatalf("founding log: %v (%d entries)", err, founded.Len())
	}
	ml := p2p.NewLogV2("acme", nil)
	keepGenesis(ms.GenesisPath(ms.Networks[0]), "acme", ml)
	for i, raw := range founded.Since(0) {
		if _, err := ml.AppendCommitted(raw); err != nil {
			t.Fatalf("entry %d: %v", i, err)
		}
	}
	waitFor(t, "the genesis file", func() bool { _, err := os.Stat(ms.GenesisPath(ms.Networks[0])); return err == nil })
	out = run(memberCfg, "network", "--network", "acme")
	if !strings.Contains(out, "sign-in fingerprint: "+v2[1]+"\n") {
		t.Fatalf("the member must print the founder's sign-in fingerprint %s:\n%s", v2[1], out)
	}
	if got, err := signInFingerprint(ms, ms.Networks[0]); err != nil || got != founded.Fingerprint() {
		t.Fatalf("member reads %q, %v; founder %q", got, err, founded.Fingerprint())
	}

	// Written once, never over a different genesis: another network's genesis is refused and
	// the file stays as it was; the same one is kept as it is.
	path := ms.GenesisPath(ms.Networks[0])
	before, _ := os.ReadFile(path)
	if kept, err := ml.KeepGenesis(path); !kept || err != nil {
		t.Fatalf("the same genesis again: kept %v, %v", kept, err)
	}
	other := filepath.Join(dir, "other")
	otherCfg := cfg("other", other)
	run(otherCfg, "ca", "init")
	os2 := p2p.Settings{Dir: other, Networks: []p2p.Network{{ID: "acme", Authority: p2p.Authority{Member: true}}}}
	os2.SetDefaults()
	ol, err := p2p.LoadLogV2(os2.GenesisPath(os2.Networks[0]), "acme", nil)
	if err != nil || ol.Fingerprint() == ml.Fingerprint() {
		t.Fatalf("a second network must have its own genesis: %v", err)
	}
	if _, err := ol.KeepGenesis(path); err == nil || !strings.Contains(err.Error(), "not overwriting") {
		t.Fatalf("a different genesis must be refused loudly, got %v", err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Fatal("the refused genesis changed the file")
	}
}

// otherCA is the text of a CA key nobody uses.
func otherCA(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return p2p.FormatCA(pub)
}
