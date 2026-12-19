package cli

import (
	"testing"

	"github.com/inorbithr/ahto/src/p2p"
)

// A node that relays for one network and serves sign-in for its own finds the key of the
// sign-in network; with two sign-in networks or none it still asks for --network.
func TestKeyNetworkPicksTheSignInNetwork(t *testing.T) {
	relay := p2p.Network{ID: "relay"}
	own := p2p.Network{ID: "own", Authority: p2p.Authority{Member: true}}
	other := p2p.Network{ID: "other", Authority: p2p.Authority{Member: true}}
	if n, err := keyNetwork(p2p.Settings{Networks: []p2p.Network{relay}}); err != nil || n.ID != "relay" {
		t.Errorf("one network: %v %v", n.ID, err)
	}
	if n, err := keyNetwork(p2p.Settings{Networks: []p2p.Network{relay, own}}); err != nil || n.ID != "own" {
		t.Errorf("relay and sign-in: %v %v", n.ID, err)
	}
	if _, err := keyNetwork(p2p.Settings{Networks: []p2p.Network{own, other}}); err == nil {
		t.Error("two sign-in networks picked one")
	}
	if _, err := keyNetwork(p2p.Settings{Networks: []p2p.Network{relay, {ID: "b"}}}); err == nil {
		t.Error("two networks and no sign-in picked one")
	}
}
