package p2p

import (
	"net/netip"
	"time"

	"github.com/libp2p/go-libp2p/x/rate"
	ma "github.com/multiformats/go-multiaddr"
	manet "github.com/multiformats/go-multiaddr/net"
)

// connRateLimiter is go-libp2p's default rate limiter for new connections (a /32 or /56 source
// may open 16 in a burst, then 1 every 5 s; loopback is free) with the IP addresses of the
// node's bootstrap peers left out, when it has any.
//
// A connection that arrives through a relay is counted at its end under the relay's IP address
// (go-libp2p v0.52.0, p2p/net/upgrader/listener.go:198 for the node reached, p2p/protocol/
// circuitv2/client/transport.go:64 for the one that dials), so every circuit through one relay
// shares one source budget: the 17th circuit in a burst, and then all but one every 5 s, is
// refused with "rate limit exceeded" (p2p/host/resource-manager/rcmgr.go:386). A phone or a
// node behind a router gets all its members through its relay, which is a bootstrap peer.
// The per-IP connection cap (limits.max_conns_per_ip) and the gater's rate (limits.max_conn_rate)
// stay; a relay found later than the bootstrap list is still limited (study 0100).
func connRateLimiter(boot []string) *rate.Limiter {
	l := &rate.Limiter{
		NetworkPrefixLimits: []rate.PrefixLimit{ // go-libp2p's defaults: localhost always succeeds
			{Prefix: netip.MustParsePrefix("127.0.0.0/8")},
			{Prefix: netip.MustParsePrefix("::1/128")},
		},
		SubnetRateLimiter: rate.SubnetLimiter{
			IPv4SubnetLimits: []rate.SubnetLimit{{PrefixLength: 32, Limit: rate.Limit{RPS: 0.2, Burst: 16}}},
			IPv6SubnetLimits: []rate.SubnetLimit{
				{PrefixLength: 56, Limit: rate.Limit{RPS: 0.2, Burst: 16}},
				{PrefixLength: 48, Limit: rate.Limit{RPS: 0.5, Burst: 80}},
			},
			GracePeriod: time.Minute,
		},
	}
	for _, b := range boot {
		a, err := ma.NewMultiaddr(b)
		if err != nil {
			continue
		}
		if ip, err := manet.ToIP(a); err == nil { // a DNS name has no IP to read here
			if p, ok := netip.AddrFromSlice(ip); ok {
				l.NetworkPrefixLimits = append(l.NetworkPrefixLimits, rate.PrefixLimit{Prefix: netip.PrefixFrom(p.Unmap(), p.Unmap().BitLen())})
			}
		}
	}
	return l
}
