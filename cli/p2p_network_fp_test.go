package cli

import (
	"bytes"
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
	if got := signInFingerprint(s, s.Networks[0]); got != v2[1] {
		t.Fatalf("signInFingerprint %q, printed %q", got, v2[1])
	}

	// A member: the log of the network is here, the identity log's genesis file is not.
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
	out = run(cfg("member", member), "network", "--network", "acme")
	if !strings.Contains(out, "sign-in fingerprint: not kept on this node") || strings.Contains(out, "sign-in fingerprint: "+v1[1]) {
		t.Fatalf("a member must not print a sign-in fingerprint:\n%s", out)
	}
}
