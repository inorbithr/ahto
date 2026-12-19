package cli

import (
	"testing"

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
