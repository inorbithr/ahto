package p2p

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	ma "github.com/multiformats/go-multiaddr"
)

// RFC 0051 step 4a: a keyed network refuses relay_client, and a stranger who opens
// connections is held to the connection rate and the resource limits.

func TestKeyedNetworkRefusesRelayClient(t *testing.T) {
	s := Settings{Enabled: true, NAT: NAT{RelayClient: true}, Networks: []Network{{ID: "acme", PSKFile: "acme.psk"}}}
	s.SetDefaults()
	err := s.Validate()
	if err == nil || !strings.Contains(err.Error(), "p2p.nat.relay_client:") || !strings.Contains(err.Error(), "acme") ||
		!strings.Contains(err.Error(), "TCP only") {
		t.Fatalf("a keyed network with relay_client: %v", err)
	}
	s.Networks[0].PSKFile = ""
	if err := s.Validate(); err != nil {
		t.Errorf("relay_client on a network without a key: %v", err)
	}
	s.Networks[0].PSKFile, s.NAT.RelayClient = "acme.psk", false
	if err := s.Validate(); err != nil {
		t.Errorf("a keyed network without relay_client: %v", err)
	}
	s.Limits.MaxConnRate = -1
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "p2p.limits.max_conn_rate:") {
		t.Errorf("a negative rate: %v", err)
	}
}

type fakeConn struct{ remote ma.Multiaddr }

func (c fakeConn) LocalMultiaddr() ma.Multiaddr  { return nil }
func (c fakeConn) RemoteMultiaddr() ma.Multiaddr { return c.remote }

var _ network.ConnMultiaddrs = fakeConn{}

func TestConnRate(t *testing.T) {
	r := newConnRate(10) // burst 2 seconds = 20 connections
	a, b := ma.StringCast("/ip4/192.0.2.1/tcp/4001"), ma.StringCast("/ip6/2001:db8::1/udp/4001/quic-v1")
	n := 0
	for r.allowAddr(a) {
		n++
	}
	if n < 19 || n > 21 {
		t.Errorf("burst of %d, want 20", n)
	}
	if !r.allowAddr(b) {
		t.Error("another IP shares the first one's budget")
	}
	if !r.allowAddr(ma.StringCast("/p2p-circuit")) || !r.allowAddr(nil) {
		t.Error("an address with no IP is limited")
	}
	time.Sleep(250 * time.Millisecond) // two or three intervals
	if !r.allowAddr(a) {
		t.Error("the budget does not refill")
	}
	if newConnRate(0) != nil {
		t.Error("rate 0 makes a limiter")
	}
	if got := testing.AllocsPerRun(1000, func() { r.allowAddr(a) }); got != 0 {
		t.Errorf("allow allocates %v", got)
	}
	if (&gater{}).InterceptAccept(fakeConn{a}) != true {
		t.Error("a gater without a rate refuses")
	}
}

func TestConnRatePrefix(t *testing.T) {
	spend := func(r *cellLimit, s string) {
		a := ma.StringCast(s)
		for r.allowAddr(a) {
		}
	}
	r := newConnRate(10)
	spend(r, "/ip6/2001:db8:1:2::1/tcp/4001")
	if r.allowAddr(ma.StringCast("/ip6/2001:db8:1:2:ffff:ffff:ffff:ffff/tcp/4001")) {
		t.Error("two addresses in one /64 do not share a budget")
	}
	if r.allowAddr(ma.StringCast("/ip6/2001:db8:1:2:aaaa::7/udp/4001/quic-v1")) {
		t.Error("an address in the /64 over QUIC escapes the budget")
	}
	// Different /64s: slots are hashed, so check several; at most a rare slot collision refuses.
	allowed := 0
	for i := range 20 {
		if r.allowAddr(ma.StringCast(fmt.Sprintf("/ip6/2001:db8:1:%x::1/tcp/4001", 0x100+i))) {
			allowed++
		}
	}
	if allowed < 18 {
		t.Errorf("only %d of 20 other /64s allowed", allowed)
	}
	// IPv4 is per address, and so is IPv4-mapped IPv6.
	r = newConnRate(10)
	spend(r, "/ip4/192.0.2.1/tcp/4001")
	allowed = 0
	for i := 2; i < 22; i++ {
		if r.allowAddr(ma.StringCast(fmt.Sprintf("/ip4/192.0.2.%d/tcp/4001", i))) {
			allowed++
		}
	}
	if allowed < 18 {
		t.Errorf("only %d of 20 other IPv4 addresses allowed", allowed)
	}
	r = newConnRate(10)
	spend(r, "/ip6/::ffff:192.0.2.1/tcp/4001")
	allowed = 0
	for i := 2; i < 22; i++ {
		if r.allowAddr(ma.StringCast(fmt.Sprintf("/ip6/::ffff:192.0.2.%d/tcp/4001", i))) {
			allowed++
		}
	}
	if allowed < 18 {
		t.Errorf("only %d of 20 other mapped addresses allowed", allowed)
	}
	v6 := ma.StringCast("/ip6/2001:db8::1/tcp/4001")
	if got := testing.AllocsPerRun(1000, func() { r.allowAddr(v6) }); got != 0 {
		t.Errorf("allow on IPv6 allocates %v", got)
	}
}

// strangerNode is a node on loopback with a tight rate, for the stranger tests.
func strangerNode(t *testing.T, rate int) (*Node, string) {
	t.Helper()
	s := testSettings(t, ModeServer)
	s.Listen = []string{"/ip4/127.0.0.1/tcp/0"}
	s.Limits.MaxConnsPerIP = 4
	s.Limits.MaxConnRate = rate
	keyFor(t, s)
	nd := start(t, s, Network{ID: "acme"})
	for _, m := range nd.Self().Listen {
		if strings.Contains(m.String(), "/tcp/") {
			host, _ := m.ValueForProtocol(ma.P_IP4)
			port, _ := m.ValueForProtocol(ma.P_TCP)
			return nd, net.JoinHostPort(host, port)
		}
	}
	t.Fatal("no tcp address")
	return nil, ""
}

// openStranger dials n raw TCP connections that never speak, holding the ones the node keeps (a reset or refused dial holds nothing).
func openStranger(t *testing.T, addr string, n int) (held []net.Conn, refused int) {
	t.Helper()
	for range n {
		c, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", addr)
		if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNREFUSED) {
			refused++
			continue // a full accept queue under load refuses the stranger before the node sees it: the same outcome as the node's own refusal
		}
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	return held, refused
}

func inboundConns(nd *Node) (n int) {
	_ = nd.h.Network().ResourceManager().ViewSystem(func(s network.ResourceScope) error {
		n = s.Stat().NumConnsInbound
		return nil
	})
	return n
}

// TestStrangerHandshakeCost: a stranger opening many connections that never finish the
// handshake costs the node no more than the rate-limit burst holds at once, and
// most are refused by the rate limit before any handshake work.
func TestStrangerHandshakeCost(t *testing.T) {
	nd, addr := strangerNode(t, 5) // burst 10
	held, dialRefused := openStranger(t, addr, 200)
	defer func() {
		for _, c := range held {
			_ = c.Close()
		}
	}()
	time.Sleep(300 * time.Millisecond)
	// The resource manager's per-IP limit is off for loopback (go-libp2p's default prefix
	// limit), so here the rate limit alone holds the stranger: the burst, 10, and no more.
	if got := inboundConns(nd); got > 12 {
		t.Errorf("%d inbound connections held for one IP, burst 10", got)
	}
	refused := dialRefused
	for _, c := range held {
		_ = c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		if _, err := c.Read(make([]byte, 1)); err != nil && !isTimeout(err) {
			refused++ // closed by the node
		}
	}
	if refused < 150 {
		t.Errorf("%d of 200 closed by the node, want most", refused)
	}
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// TestStrangerSoak: rounds of strangers under -race leave the node's goroutines at their
// baseline and its heap flat.
func TestStrangerSoak(t *testing.T) {
	nd, addr := strangerNode(t, 50)
	settle := func() (int, uint64) {
		var m runtime.MemStats
		for range 20 {
			runtime.GC()
			time.Sleep(100 * time.Millisecond)
		}
		runtime.ReadMemStats(&m)
		return runtime.NumGoroutine(), m.HeapInuse
	}
	rounds := 30
	if testing.Short() {
		rounds = 5
	}
	for range 3 { // warm up pools and caches
		held, _ := openStranger(t, addr, 100)
		for _, c := range held {
			_ = c.Close()
		}
	}
	g0, h0 := settle()
	for range rounds {
		held, _ := openStranger(t, addr, 100)
		for _, c := range held {
			_ = c.Close()
		}
	}
	g1, h1 := settle()
	t.Logf("SOAK %d rounds x 100 strangers: goroutines %d -> %d, HeapInuse %d -> %d KiB, inbound %d", rounds, g0, g1, h0>>10, h1>>10, inboundConns(nd))
	if g1 > g0+3 {
		t.Errorf("goroutines %d -> %d", g0, g1)
	}
	if h1 > h0+4<<20 {
		t.Errorf("heap grew %d KiB", (h1-h0)>>10)
	}
}

func BenchmarkGaterAccept(b *testing.B) {
	var remote network.ConnMultiaddrs = fakeConn{ma.StringCast("/ip4/192.0.2.1/tcp/4001")}
	for _, tc := range []struct {
		name string
		g    *gater
	}{
		{"norate", &gater{}},
		{"default_off", &gater{rate: newConnRate(Settings{}.Limits.MaxConnRate)}},
		{"rate_allow", &gater{rate: newConnRate(1 << 30)}},
		{"rate_refuse", &gater{rate: newConnRate(1)}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				tc.g.InterceptAccept(remote)
			}
		})
	}
	b.Run("rate_allow_ipv6", func(b *testing.B) {
		g := &gater{rate: newConnRate(1 << 30)}
		var v6 network.ConnMultiaddrs = fakeConn{ma.StringCast("/ip6/2001:db8:1:2::1/tcp/4001")}
		b.ReportAllocs()
		for b.Loop() {
			g.InterceptAccept(v6)
		}
	})
	b.Run("rate_allow_parallel", func(b *testing.B) {
		g := &gater{rate: newConnRate(1 << 30)}
		b.ReportAllocs()
		b.RunParallel(func(pb *testing.PB) {
			for pb.Next() {
				g.InterceptAccept(remote)
			}
		})
	})
}
