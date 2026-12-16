package p2p

import (
	"net/netip"
	"testing"
)

// A circuit through a relay is counted under the relay's IP address, so the relay a node
// bootstraps from must not be held to go-libp2p's 16-burst, 1-per-5-s source limit (study 0100).
func TestConnRateLimiterExemptsBootstrapRelay(t *testing.T) {
	relay, other := netip.MustParseAddr("192.0.2.10"), netip.MustParseAddr("192.0.2.11")
	boot := []string{"/ip4/192.0.2.10/udp/4001/quic-v1/p2p/12D3KooWD1BrqPjjbE4tp97wquJUTGUyrSTGPYoRt3vj3byENLpG", "/dns4/relay.example/tcp/1"}
	count := func(l interface{ Allow(netip.Addr) bool }, ip netip.Addr) (ok int) {
		for range 100 {
			if l.Allow(ip) {
				ok++
			}
		}
		return ok
	}
	if got := count(connRateLimiter(nil), relay); got != 16 {
		t.Fatalf("without the bootstrap list the relay's address gets %d of 100 in a burst, want go-libp2p's 16", got)
	}
	l := connRateLimiter(boot)
	if got := count(l, relay); got != 100 {
		t.Errorf("the bootstrap relay's address got %d of 100, want all", got)
	}
	if got := count(l, other); got != 16 {
		t.Errorf("another address got %d of 100, want the limit of 16", got)
	}
	if !l.Allow(netip.MustParseAddr("127.0.0.1")) {
		t.Error("loopback must stay free")
	}
}
