package p2p

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/core/protocol"
	circuitv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
)

const (
	pingProto protocol.ID = "/ahto/test/ping" // answers each byte with a byte
	sinkProto protocol.ID = "/ahto/test/sink" // reads to EOF, then answers one byte
)

func rssKiB() int {
	out, _ := exec.CommandContext(context.Background(), "ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

func perfHandlers(n *Node) {
	echo(n)
	n.h.SetStreamHandler(pingProto, func(s network.Stream) {
		defer func() { _ = s.Close() }()
		b := make([]byte, 1)
		for {
			if _, err := io.ReadFull(s, b); err != nil {
				return
			}
			if _, err := s.Write(b); err != nil {
				return
			}
		}
	})
	n.h.SetStreamHandler(sinkProto, func(s network.Stream) {
		defer func() { _ = s.Close() }()
		_, _ = io.Copy(io.Discard, s)
		_, _ = s.Write([]byte{1})
	})
}

func pct(d []time.Duration, p float64) time.Duration {
	slices.Sort(d)
	return d[min(len(d)-1, int(float64(len(d))*p))]
}

// push sends total bytes to the sink on a stream opened by from and waits for its answer.
func push(ctx context.Context, from, to *Node, total int) error {
	s, err := from.h.NewStream(from.streamCtx(ctx, "members"), to.ID(), sinkProto)
	if err != nil {
		return err
	}
	buf := make([]byte, 32<<10)
	for sent := 0; sent < total; sent += len(buf) {
		if _, err := s.Write(buf); err != nil {
			return err
		}
	}
	_ = s.CloseWrite()
	_, err = io.ReadFull(s, make([]byte, 1))
	_ = s.Close()
	return err
}

// TestRelayPerf prints the numbers of the PR's Proof section. It runs only with
// AHTO_RELAY_PERF=1 (it takes about a minute); AHTO_RELAY_PROF=<dir> writes the CPU and heap
// profiles of the run. Every host is in this process, on loopback TCP: "direct" is the
// relay's own connection to nat (one hop), "relayed" is mem to nat through the relay.
func TestRelayPerf(t *testing.T) {
	if os.Getenv("AHTO_RELAY_PERF") == "" {
		t.Skip("set AHTO_RELAY_PERF=1")
	}
	m := newRelayMeshN(t, func(s *Settings) {
		s.NAT.RelayLimits = RelayLimits{MemberSession: true, Reservations: 64, CircuitsPerPeer: 64, Bytes: 1 << 40, Duration: time.Hour}
	}, 32)
	perfHandlers(m.nat)
	waitReserved := func() {
		for i := 0; i < 100 && !m.reserved(); i++ {
			time.Sleep(50 * time.Millisecond)
		}
	}
	waitReserved()
	if err := m.mem.h.Connect(t.Context(), m.circuit(t)); err != nil {
		t.Fatal(err)
	}
	if err := m.relay.h.Connect(t.Context(), m.nat.h.Peerstore().PeerInfo(m.nat.ID())); err != nil && len(m.relay.h.Network().ConnsToPeer(m.nat.ID())) == 0 {
		t.Fatal(err)
	}
	ctx := t.Context()
	open := func(from *Node, p protocol.ID) network.Stream {
		s, err := from.h.NewStream(from.streamCtx(ctx, "members"), m.nat.ID(), p)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	// Latency of a 1-byte round trip on an open stream, and the time to the first byte of a
	// new stream (open, write, read).
	for _, c := range []struct {
		name string
		from *Node
	}{{"direct (relay-nat)", m.relay}, {"relayed (mem-relay-nat)", m.mem}} {
		s := open(c.from, pingProto)
		b := make([]byte, 1)
		var rtt []time.Duration
		for i := 0; i < 3000; i++ {
			t0 := time.Now()
			_, _ = s.Write(b)
			_, _ = io.ReadFull(s, b)
			rtt = append(rtt, time.Since(t0))
		}
		_ = s.Close()
		var ttfb []time.Duration
		for i := 0; i < 300; i++ {
			t0 := time.Now()
			s := open(c.from, pingProto)
			_, _ = s.Write(b)
			_, _ = io.ReadFull(s, b)
			ttfb = append(ttfb, time.Since(t0))
			_ = s.Close()
		}
		t.Logf("PERF latency %-24s rtt p50 %v p99 %v | first byte of a new stream p50 %v p99 %v", c.name, pct(rtt, .5), pct(rtt, .99), pct(ttfb, .5), pct(ttfb, .99))
	}

	// Throughput: one stream direct, one relayed, then N member circuits at once (each member
	// is a source peer with its own connection through the relay).
	const mib = 64
	mbps := func(from []*Node, n int) float64 {
		var wg sync.WaitGroup
		t0 := time.Now()
		for i := range n {
			wg.Go(func() {
				if err := push(ctx, from[i%len(from)], m.nat, mib<<20); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		return float64(n*mib) / time.Since(t0).Seconds()
	}
	t.Logf("PERF throughput direct 1 stream %.0f MB/s; relayed 1 circuit %.0f MB/s", mbps([]*Node{m.relay}, 1), mbps([]*Node{m.mem}, 1))
	// Goroutines and RSS per idle reservation: every crowd member reserves once.
	runtime.GC()
	rg0, rr0 := runtime.NumGoroutine(), rssKiB()
	for _, c := range m.crowd {
		if _, err := circuitv2.Reserve(ctx, c.h, peer.AddrInfo{ID: m.relay.ID(), Addrs: m.relay.h.Addrs()}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(time.Second)
	runtime.GC()
	rg1, rr1 := runtime.NumGoroutine(), rssKiB()
	t.Logf("PERF per idle reservation (%d, whole process): %.1f goroutines, %.0f KiB RSS; counters %+v", len(m.crowd), float64(rg1-rg0)/float64(len(m.crowd)), float64(rr1-rr0)/float64(len(m.crowd)), m.relay.RelayStats())

	// Goroutines and RSS per active circuit: each member opens one and leaves a stream idle on it.
	runtime.GC()
	g0, r0 := runtime.NumGoroutine(), rssKiB()
	var held []network.Stream
	for _, c := range m.crowd {
		if err := c.h.Connect(ctx, m.circuit(t)); err != nil {
			t.Fatal(err)
		}
		held = append(held, open(c, pingProto))
	}
	time.Sleep(time.Second)
	runtime.GC()
	g1, r1 := runtime.NumGoroutine(), rssKiB()
	n := len(m.crowd)
	t.Logf("PERF per idle circuit (%d circuits with an open stream, whole process, both ends included): %.1f goroutines, %.0f KiB RSS; counters %+v", n, float64(g1-g0)/float64(n), float64(r1-r0)/float64(n), m.relay.RelayStats())
	for _, s := range held {
		_ = s.Close()
	}
	for _, n := range []int{4, 16, 32} {
		tot := mbps(m.crowd, n)
		t.Logf("PERF throughput relayed %d circuits: total %.0f MB/s (%.0f per circuit); relay counters %+v", n, tot, tot/float64(n), m.relay.RelayStats())
	}

	// A sustained run for the profiles: 16 member circuits each moving data for 15 s.
	dir := os.Getenv("AHTO_RELAY_PROF")
	if dir != "" {
		f, _ := os.Create(filepath.Join(dir, "cpu.pprof"))
		_ = pprof.StartCPUProfile(f)
		defer func() {
			pprof.StopCPUProfile()
			_ = f.Close()
		}()
	}
	runtime.MemProfileRate = 4096
	stop := time.Now().Add(15 * time.Second)
	var total int64
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Go(func() {
			for time.Now().Before(stop) {
				if err := push(ctx, m.crowd[i], m.nat, 16<<20); err != nil {
					t.Error(err)
					return
				}
				mu.Lock()
				total += 16
				mu.Unlock()
			}
		})
	}
	time.Sleep(10 * time.Second)
	if dir != "" {
		f, _ := os.Create(filepath.Join(dir, "heap-live.pprof")) // while the circuits are busy
		_ = pprof.Lookup("heap").WriteTo(f, 0)
		_ = f.Close()
	}
	wg.Wait()
	t.Logf("PERF sustained 16 circuits for 15 s: %.0f MB/s total", float64(total)/15)
	if dir != "" {
		f, _ := os.Create(filepath.Join(dir, "heap-end.pprof"))
		_ = pprof.Lookup("heap").WriteTo(f, 0)
		_ = f.Close()
	}
}
