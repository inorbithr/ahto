package egress

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"
)

// BenchmarkGateOpen measures what the gate itself does for a listed host before the
// tunnel: the checks, the lookup and the dial, both faked.
func BenchmarkGateOpen(b *testing.B) {
	c, _ := net.Pipe()
	gt := &gate{
		Gate: Gate{Ports: []uint16{443}, DialTimeout: 10 * time.Second, refuse: testRefuse,
			Resolver: &fakeDNS{answers: map[string][]netip.Addr{"api.example.com": public}},
			Dial:     func(context.Context, string, string) (net.Conn, error) { return c, nil }},
		names: map[string]bool{"api.example.com": true}, slots: make(chan struct{}, 1), ctx: context.Background(),
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := gt.open(b.Context(), "api.example.com", 443); err != nil {
			b.Fatal(err)
		}
		gt.leave()
	}
}
