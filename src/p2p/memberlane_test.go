package p2p

import (
	"fmt"
	"testing"

	rcmgr "github.com/libp2p/go-libp2p/p2p/host/resource-manager"
	ma "github.com/multiformats/go-multiaddr"
)

func laneRM(t *testing.T) *memberLane {
	rm, err := rcmgr.NewResourceManager(rcmgr.NewFixedLimiter(rcmgr.DefaultLimits.AutoScale()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rm.Close() })
	return newMemberLane(rcmgr.GetAllowlist(rm))
}

// A live member's source address is allowlisted (IPv4 per address, IPv6 per /64, a v4-mapped
// IPv6 address as IPv4), a neighbour's is not, and the table never holds more than its bound.
func TestMemberLane(t *testing.T) {
	l := laneRM(t)
	for _, c := range []struct {
		learn, in, out string
	}{
		{"/ip4/203.0.113.7/udp/4100/quic-v1", "/ip4/203.0.113.7/udp/55555/quic-v1", "/ip4/203.0.113.8/udp/4100/quic-v1"},
		{"/ip4/198.51.100.2/tcp/4100", "/ip4/198.51.100.2/tcp/1", "/ip4/198.51.100.3/tcp/4100"},
		{"/ip6/2001:db8:1:2:aaaa::1/udp/4100/quic-v1", "/ip6/2001:db8:1:2:bbbb::9/udp/7/quic-v1", "/ip6/2001:db8:1:3::1/udp/4100/quic-v1"},
	} {
		l.learn(ma.StringCast(c.learn))
		if !l.al.Allowed(ma.StringCast(c.in)) {
			t.Errorf("%s: a source next to a learned member address is not in the lane", c.in)
		}
		if l.al.Allowed(ma.StringCast(c.out)) {
			t.Errorf("%s: an unrelated source is in the lane", c.out)
		}
	}
	if l.size() != 3 {
		t.Errorf("lane holds %d sources, want 3", l.size())
	}
	l.learn(ma.StringCast("/ip4/203.0.113.7/udp/9/quic-v1"))
	if l.size() != 3 {
		t.Errorf("a source seen twice is held twice: %d", l.size())
	}
	l.learn(ma.StringCast("/ip4/1.2.3.4/p2p-circuit")) // not IP based
	l.learn(ma.StringCast("/ip4/127.0.0.1/tcp/1"))     // loopback is never limited
	if l.size() != 3 {
		t.Errorf("lane holds %d sources after a loopback one, want 3", l.size())
	}
	for i := range 2 * maxLaneSources {
		l.learn(ma.StringCast(fmt.Sprintf("/ip4/10.%d.%d.1/udp/1/quic-v1", i>>8, i&255)))
	}
	if l.size() != maxLaneSources {
		t.Errorf("lane holds %d sources, want the bound %d", l.size(), maxLaneSources)
	}
	if !l.al.Allowed(ma.StringCast("/ip4/10.7.207.1/udp/1/quic-v1")) {
		t.Error("the newest source was evicted")
	}
	if l.al.Allowed(ma.StringCast("/ip4/10.0.0.1/udp/1/quic-v1")) {
		t.Error("an evicted source is still in the lane")
	}
}
