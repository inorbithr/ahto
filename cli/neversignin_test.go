package cli

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	ucli "github.com/urfave/cli/v3"

	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// never_share on a gateway others reach with sign-in off would bar nothing, so it is refused;
// on loopback, or with sign-in on, it is fine (atlas/rfc/0062).
func TestNeverShareNeedsSignIn(t *testing.T) {
	signed := p2p.Settings{Enabled: true, Networks: []p2p.Network{{ID: "n", Authority: p2p.Authority{Member: true}}}}
	for _, c := range []struct {
		name string
		s    Settings
		bad  bool
	}{
		{"no list", Settings{Public: true}, false},
		{"loopback", Settings{NeverShare: []string{"a.com/b/*"}}, false},
		{"public, no sign-in", Settings{Public: true, NeverShare: []string{"a.com/b/*"}}, true},
		{"remote, no sign-in", Settings{NeverShare: []string{"a.com/b/*"}, Protocol: protocol.Settings{AllowRemote: true}}, true},
		{"public, sign-in", Settings{Public: true, NeverShare: []string{"a.com/b/*"}, P2P: signed}, false},
	} {
		if err := c.s.neverNeedsSignIn(); (err != nil) != c.bad {
			t.Errorf("%s: %v, want refusal %v", c.name, err, c.bad)
		}
	}
}

// The list also comes from AHTO_NEVER_SHARE, and a settings folder that gives nothing stops the
// start: in both cases the node would else run without the list, or not at all.
func TestNeverShareFromVariable(t *testing.T) {
	load := func() (Settings, error) { return loadSettings(t) }
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
	for _, v := range []string{"github.com/acme/closed, git.example.com/private/*", "[github.com/acme/closed, git.example.com/private/*]"} {
		t.Setenv(EnvPrefix+"NEVER_SHARE", v)
		if got, err := load(); err != nil || !slices.Equal(got.NeverShare, []string{"github.com/acme/closed", "git.example.com/private/*"}) {
			t.Errorf("%s: never_share = %q, %v", v, got.NeverShare, err)
		}
	}
	for _, path := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing.yaml")} {
		t.Setenv(EnvPrefix+"CONFIG", path)
		if _, err := load(); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("AHTO_CONFIG=%s: err = %v, want a refusal that names the path", path, err)
		}
	}
}

// protocol.trusted_proxies and protocol.sign_in_peers read their own text: commas, spaces or
// both, as before lists could come from a variable, and now a YAML list too.
func TestAddressListFromVariable(t *testing.T) {
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(t.TempDir(), "settings.yaml"))
	t.Setenv(EnvPrefix+"PROTOCOL_ALLOW_REMOTE", "true") // sign_in_peers needs it
	want := []string{"172.17.0.1", "10.0.0.7"}
	for _, v := range []string{
		"172.17.0.1,10.0.0.7", "172.17.0.1 10.0.0.7", " 172.17.0.1, 10.0.0.7, ",
		"[172.17.0.1, 10.0.0.7]", `["172.17.0.1", "10.0.0.7"]`,
	} {
		t.Setenv(EnvPrefix+"PROTOCOL_TRUSTED_PROXIES", v)
		t.Setenv(EnvPrefix+"PROTOCOL_SIGN_IN_PEERS", v)
		got, err := loadSettings(t)
		if err != nil || !slices.Equal(got.Protocol.TrustedProxies, want) || !slices.Equal(got.Protocol.SignInPeers, want) {
			t.Errorf("%q: trusted_proxies = %q, sign_in_peers = %q, %v", v, got.Protocol.TrustedProxies, got.Protocol.SignInPeers, err)
		}
	}
}

// loadSettings reads the settings as a start does: flags, variables, file.
func loadSettings(t *testing.T) (got Settings, err error) {
	t.Helper()
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{Name: "ahto", Flags: Flags(o), Action: func(ctx context.Context, cmd *ucli.Command) error {
		env, sources, _, err := layers(cmd, o, nil)
		if err == nil {
			got, err = config.Load[Settings](ctx, env, sources...)
		}
		return err
	}}
	err = cmd.Run(t.Context(), []string{"ahto"})
	return got, err
}
