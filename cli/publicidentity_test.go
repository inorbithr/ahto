package cli

import (
	"slices"
	"strings"
	"testing"

	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
)

// A public node refuses to start with its sign-in on a network it only belongs to, or on one that is
// also another of its networks under a second id (atlas/rfc/0059, section of 2026-12-17).
func TestPublicNodeAuthorityIsItsOwn(t *testing.T) {
	own := p2p.Network{ID: "demo", CA: "ed25519:own", Authority: p2p.Authority{Member: true}}
	studio := p2p.Network{ID: "studio", CA: "ed25519:studio", Bootstrap: []string{"/ip4/192.0.2.1/tcp/4001/p2p/12D3KooWExample"}}
	joinedAuthority := studio
	joinedAuthority.Authority.Member = true
	twin := own
	twin.ID = "studio-alias"
	nets := func(n ...p2p.Network) p2p.Settings { return p2p.Settings{Enabled: true, Networks: n} }
	for _, c := range []struct {
		name string
		s    Settings
		want string // a substring of the refusal, "" for none
	}{
		{"own network for sign-in, relay member of another", Settings{Public: true, P2P: nets(own, studio)}, ""},
		{"sign-in on the network it joined", Settings{Public: true, P2P: nets(joinedAuthority, own)}, "founded"},
		{"the same network twice", Settings{Public: true, P2P: nets(own, twin)}, "same network"},
		{"not public: a team's gateway may", Settings{P2P: nets(joinedAuthority)}, ""},
		{"public with sign-in off", Settings{Public: true, P2P: nets(studio)}, ""},
		{"p2p off", Settings{Public: true, P2P: p2p.Settings{Networks: []p2p.Network{joinedAuthority}}}, ""},
	} {
		err := c.s.publicAuthority()
		switch {
		case c.want == "" && err != nil, c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
	// It is part of Validate, not a second validator.
	bad := Settings{Public: true, P2P: nets(joinedAuthority)}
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
