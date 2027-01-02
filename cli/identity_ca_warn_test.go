package cli

import (
	"bytes"
	"crypto/ed25519"
	"log/slog"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/p2p"
)

// A member entry without a ca starts and warns once; with a ca it does not warn.
func TestAuthorityMemberWithoutCAWarns(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	start := func(dir, ca string) {
		t.Helper()
		s := p2p.Settings{Dir: dir, Mode: p2p.ModeServer, Listen: []string{"/ip4/127.0.0.1/tcp/0"}, Networks: []p2p.Network{{ID: "acme", CA: ca, Authority: p2p.Authority{Member: true}}}}
		s.SetDefaults()
		if _, _, err := p2p.LoadKey(s.KeyPath(s.Networks[0]), true); err != nil {
			t.Fatal(err)
		}
		nd, err := p2p.New(s, s.Networks[0])
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = nd.Close() }()
		m, err := authorityMember(s, s.Networks[0], nd, nil)
		if err != nil {
			t.Fatalf("a member entry must start: %v", err)
		}
		defer m.close()
	}
	start(t.TempDir(), "")
	if got := strings.Count(buf.String(), "has no ca"); got != 1 || !strings.Contains(buf.String(), "network=acme") || !strings.Contains(buf.String(), "ahto p2p ca init") {
		t.Fatalf("want one warning naming the network and ca init, got %d:\n%s", got, buf.String())
	}
	buf.Reset()
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	start(t.TempDir(), p2p.FormatCA(pub))
	if strings.Contains(buf.String(), "has no ca") {
		t.Fatalf("a member with a ca must not warn:\n%s", buf.String())
	}
}
