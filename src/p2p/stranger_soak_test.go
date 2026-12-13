package p2p

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"runtime/pprof"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/host"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/libp2p/go-libp2p/p2p/net/swarm"
	circuitv2 "github.com/libp2p/go-libp2p/p2p/protocol/circuitv2/client"
	"github.com/quic-go/quic-go"

	"github.com/inorbithr/ahto/src/testwait"

	ma "github.com/multiformats/go-multiaddr"
)

// mutable is a UDP socket a stranger can silence: after mute() nothing it sends leaves, so the
// server sees a client that vanished mid-handshake (no CONNECTION_CLOSE, no reset).
type mutable struct {
	net.PacketConn
	muted atomic.Bool
}

func (m *mutable) WriteTo(b []byte, a net.Addr) (int, error) {
	if m.muted.Load() {
		return len(b), nil
	}
	return m.PacketConn.WriteTo(b, a)
}

// TestStrangerChild is the stranger side of TestStrangerLoad, run in its own process so the
// gateway's numbers (goroutines, heap, CPU) are not mixed with the load generator's. It does
// nothing unless AHTO_STRANGER_KIND is set.
func TestStrangerChild(t *testing.T) {
	kind := os.Getenv("AHTO_STRANGER_KIND")
	if kind == "" {
		t.Skip("child of TestStrangerLoad")
	}
	n, _ := strconv.Atoi(os.Getenv("AHTO_STRANGER_N"))
	addr := os.Getenv("AHTO_STRANGER_ADDR")
	var wg sync.WaitGroup
	var ok atomic.Int64
	switch kind {
	case "quic":
		// Rounds of n strangers: each round is a fresh socket that goes silent 1.5 s in, so the
		// next round starts while the last one's handshakes are still timing out on the server.
		// One round (AHTO_STRANGER_ROUNDS unset or 1) ends with the child idle; with more, the
		// child keeps the load up until it is killed.
		rounds, _ := strconv.Atoi(os.Getenv("AHTO_STRANGER_ROUNDS"))
		for r := 0; r < max(rounds, 1); r++ {
			quicStrangers(t, &wg, &ok, addr, n)
			if r == 0 {
				println("muted")
			}
			if rounds > 1 {
				time.Sleep(500 * time.Millisecond)
			}
		}
		time.Sleep(10 * time.Minute)
	case "tcphold", "tcpclose":
		var conns []net.Conn
		var mu sync.Mutex
		for range n {
			wg.Go(func() {
				c, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(context.Background(), "tcp", addr)
				if err != nil {
					return
				}
				ok.Add(1)
				if kind == "tcpclose" {
					_ = c.Close()
					return
				}
				mu.Lock()
				conns = append(conns, c)
				mu.Unlock()
			})
		}
		wg.Wait()
		println("held", ok.Load())
		time.Sleep(10 * time.Minute)
		_ = conns
	}
}

// strangerSource is the address the strangers' sockets bind to, so it is their source address:
// AHTO_STRANGER_HOST when set, else loopback. go-libp2p's per-IP limits do not apply to loopback.
func strangerSource() string {
	if h := os.Getenv("AHTO_STRANGER_HOST"); h != "" {
		return h
	}
	return "127.0.0.1"
}

// quicStrangers dials n QUIC handshakes at addr from one socket that never sends the client
// certificate and goes silent 1.5 s later.
func quicStrangers(t *testing.T, wg *sync.WaitGroup, ok *atomic.Int64, addr string, n int) {
	pc, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp", strangerSource()+":0")
	if err != nil {
		t.Fatal(err)
	}
	mc := &mutable{PacketConn: pc}
	tr := &quic.Transport{Conn: mc}
	ua, _ := net.ResolveUDPAddr("udp", addr)
	ctx, cancel := context.WithCancel(context.Background())
	// The client certificate never comes: the handshake stops where the server waits for it.
	cfg := &tls.Config{
		InsecureSkipVerify: true, NextProtos: []string{"libp2p"}, MinVersion: tls.VersionTLS13,
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	for range n {
		wg.Go(func() {
			if c, err := tr.Dial(ctx, ua, cfg, &quic.Config{HandshakeIdleTimeout: 30 * time.Second}); err == nil {
				ok.Add(1)
				_ = c.CloseWithError(0, "")
			}
		})
	}
	time.Sleep(1500 * time.Millisecond) // every Initial has arrived and the server's flight is out
	mc.muted.Store(true)
	cancel()
	wg.Wait()
	_ = tr.Close()
}

type soakSample struct {
	g, half int
	heap    uint64
}

// halfOpen counts the QUIC handshakes in progress on the listening side (quic-go's handleNewConn). The debug=1 goroutine
// profile groups equal stacks ("N @ addresses"), so each group counts by its N.
func halfOpen() int {
	var sb strings.Builder
	_ = pprof.Lookup("goroutine").WriteTo(&sb, 1)
	n := 0
	for g := range strings.SplitSeq(sb.String(), "\n\n") {
		if c, _, ok := strings.Cut(g, " @ "); ok && strings.Contains(g, "baseServer).handleNewConn") {
			v, _ := strconv.Atoi(strings.TrimSpace(c))
			n += v
		}
	}
	return n
}

func cpuSeconds() float64 {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return float64(ru.Utime.Sec+ru.Stime.Sec) + float64(ru.Utime.Usec+ru.Stime.Usec)/1e6
}

// TestStrangerLoad measures what strangers who start a handshake and stop cost a gateway, for
// QUIC (the client never sends its certificate, then goes silent), TCP held open and TCP
// closed at once, with the connection-rate gater off and on. The strangers are a child process
// of this test, so the numbers are the gateway's alone. It runs only with AHTO_STRANGER_SOAK=1
// (about two minutes); AHTO_STRANGER_N sets how many strangers per case (default 500).
// AHTO_STRANGER_HOST=<ip> listens on, dials and (QUIC) sends from that address instead of 127.0.0.1
// (go-libp2p does not apply its per-IP limit to loopback). Study 0096 holds the numbers.
func TestStrangerLoad(t *testing.T) {
	if os.Getenv("AHTO_STRANGER_SOAK") == "" {
		t.Skip("set AHTO_STRANGER_SOAK=1")
	}
	n := 500
	if v, err := strconv.Atoi(os.Getenv("AHTO_STRANGER_N")); err == nil && v > 0 {
		n = v
	}
	for _, c := range []struct {
		kind string
		rate int
	}{{"quic", 0}, {"quic", 20}, {"tcpclose", 0}, {"tcphold", 0}, {"tcphold", 20}} {
		t.Run(c.kind+"/rate"+strconv.Itoa(c.rate), func(t *testing.T) { strangerCase(t, c.kind, c.rate, n) })
	}
}

func strangerCase(t *testing.T, kind string, rate, n int) {
	key, ca, l := testMeshCA(t)
	_ = key
	s := testSettings(t, ModeServer)
	host := "127.0.0.1"
	if h := os.Getenv("AHTO_STRANGER_HOST"); h != "" {
		host = h
	}
	s.Listen = []string{"/ip4/" + host + "/udp/0/quic-v1", "/ip4/" + host + "/tcp/0"}
	s.Limits.MaxConnRate = rate
	keyFor(t, s)
	nw := Network{ID: "acme", CA: ca}
	if err := l.Save(s.LogPath(nw)); err != nil {
		t.Fatal(err)
	}
	gw := start(t, s, nw)
	var target string
	for _, m := range gw.Self().Listen {
		proto := ma.P_TCP
		if kind == "quic" {
			proto = ma.P_UDP
		}
		ip, err1 := m.ValueForProtocol(ma.P_IP4)
		port, err2 := m.ValueForProtocol(proto)
		if err1 == nil && err2 == nil {
			target = net.JoinHostPort(ip, port)
		}
	}
	if target == "" {
		t.Fatal("no listen address for " + kind)
	}

	runtime.GC()
	time.Sleep(200 * time.Millisecond)
	g0, h0, cpu0, rss0 := runtime.NumGoroutine(), heapAlloc(), cpuSeconds(), rssKiB()

	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run", "^TestStrangerChild$")
	child.Env = append(os.Environ(), "AHTO_STRANGER_KIND="+kind, "AHTO_STRANGER_N="+strconv.Itoa(n), "AHTO_STRANGER_ADDR="+target)
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, _ := child.StderrPipe()
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	ready := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr) // println writes to stderr
		for sc.Scan() {
			if f := sc.Text(); strings.HasPrefix(f, "muted") || strings.HasPrefix(f, "held") {
				ready <- f
			}
		}
	}()
	go func() { _, _ = io.Copy(io.Discard, out) }()

	var peak soakSample
	var peakIn int
	var ended time.Time
	var started = time.Now()
	var peakAt time.Duration
	var endLine string
	deadline := time.Now().Add(100 * time.Second)
	var quietSince time.Time
	for time.Now().Before(deadline) {
		select {
		case endLine = <-ready:
			ended = time.Now()
		default:
		}
		g, half, h := runtime.NumGoroutine()-g0, halfOpen(), int64(heapAlloc())-int64(h0)
		if g > peak.g {
			peak.g, peakAt = g, time.Since(started)
		}
		peak.half = max(peak.half, half)
		peakIn = max(peakIn, inboundConns(gw))
		peak.heap = max(peak.heap, uint64(max(h, 0)))
		// Over: the child has said its piece, and the gateway is back to its baseline for a second.
		if !ended.IsZero() && g <= 5 && half == 0 {
			if quietSince.IsZero() {
				quietSince = time.Now()
			}
			if time.Since(quietSince) > time.Second {
				break
			}
		} else {
			quietSince = time.Time{}
		}
		time.Sleep(50 * time.Millisecond)
	}
	var tail time.Duration
	if !ended.IsZero() && !quietSince.IsZero() {
		tail = quietSince.Sub(ended)
	}
	t.Logf("STRANGER %-8s rate %-2d n %d | child %q | inbound conns held at most %d | peak goroutines +%d at %v, half-open handshakes %d, heap +%d KiB, RSS +%d KiB | CPU %.2fs | back to baseline %v after the strangers stopped%s",
		kind, rate, n, endLine, peakIn, peak.g, peakAt.Round(100*time.Millisecond), peak.half, peak.heap>>10, rssKiB()-rss0, cpuSeconds()-cpu0, tail.Round(100*time.Millisecond), map[bool]string{true: " (NEVER within 100s)"}[quietSince.IsZero()])
	if quietSince.IsZero() {
		t.Errorf("goroutines never came back to the baseline (+%d)", runtime.NumGoroutine()-g0)
	}
}

func heapAlloc() uint64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return ms.HeapAlloc
}

// lanIP is a non-loopback IPv4 address of this machine, the source a member dials from while
// the strangers come from 127.0.0.1.
func lanIP(t *testing.T) string {
	as, _ := net.InterfaceAddrs()
	for _, a := range as {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && !ipn.IP.IsLoopback() && ipn.IP.IsPrivate() {
			return ipn.IP.String()
		}
	}
	t.Skip("no private LAN address to dial from")
	return ""
}

// memberCase is one thing a member does to the gateway, timed.
type memberCase struct {
	name string
	run  func(ctx context.Context) error
}

// trial runs c count times (a fresh connection each time) and returns the successes and the
// sorted latencies of the successful ones, and one line per failed try.
func trial(c memberCase, count int, perTry time.Duration, between func()) (ok int, lat []time.Duration, errs []string) {
	for i := range count {
		between()
		ctx, cancel := context.WithTimeout(context.Background(), perTry)
		t0 := time.Now()
		if err := c.run(ctx); err == nil {
			ok++
			lat = append(lat, time.Since(t0))
		} else {
			errs = append(errs, fmt.Sprintf("try %d after %v: %.1500v", i, time.Since(t0).Round(time.Millisecond), strings.ReplaceAll(err.Error(), "\n", ";")))
		}
		cancel()
	}
	slices.Sort(lat)
	return ok, lat, errs
}

// quant is relay_perf_test.go's pct, which does not take an empty list (every try may fail).
func quant(l []time.Duration, p float64) time.Duration {
	if len(l) == 0 {
		return 0
	}
	return pct(l, p).Round(time.Millisecond)
}

// TestStrangerMembers measures what a QUIC stranger load does to members of the network: a
// member's QUIC dial, its TCP fallback, a relay-client member reserving on the node, and a phone
// member dialing a circuit through it, each with and without 1000 strangers per round holding
// the node's inbound slots. Members dial over loopback (go-libp2p's per-IP limits skip it, so
// they are not the ones limited), the strangers come from the machine's LAN address. AHTO_STRANGER_SOAK=1; AHTO_STRANGER_TRIES (default 40) per case;
// AHTO_STRANGER_PROF=<dir> writes a CPU profile of the loaded phase and heap profiles.
func TestStrangerMembers(t *testing.T) {
	if os.Getenv("AHTO_STRANGER_SOAK") == "" {
		t.Skip("set AHTO_STRANGER_SOAK=1")
	}
	tries := 40
	if v, err := strconv.Atoi(os.Getenv("AHTO_STRANGER_TRIES")); err == nil && v > 0 {
		tries = v
	}
	lan := lanIP(t)
	m := newRelayMesh(t, func(s *Settings) {
		if v, err := strconv.Atoi(os.Getenv("AHTO_STRANGER_PERIP")); err == nil && v > 0 {
			s.Limits.MaxConnsPerIP = v // a stand-in for many source addresses: one source can fill the inbound slots
		}
		if os.Getenv("AHTO_STRANGER_LANE") == "off" {
			s.Limits.MemberLaneSources = -1 // the "before": no member lane
		}
		s.Listen = []string{"/ip4/127.0.0.1/tcp/0", "/ip4/" + lan + "/tcp/0", "/ip4/127.0.0.1/udp/0/quic-v1", "/ip4/" + lan + "/udp/0/quic-v1"}
	})
	testwait.Eventually(t, "nat holds a reservation on the relay", m.reserved)
	var qport, tport, loPort, lanTport string // loopback ports are the members' (go-libp2p does not limit loopback); the LAN UDP port is the strangers'
	for _, a := range m.relay.Self().Listen {
		ip, _ := a.ValueForProtocol(ma.P_IP4)
		if v, err := a.ValueForProtocol(ma.P_UDP); err == nil {
			if ip == lan {
				loPort = v
			} else {
				qport = v
			}
		}
		if v, err := a.ValueForProtocol(ma.P_TCP); err == nil {
			if ip == lan {
				lanTport = v
			} else {
				tport = v
			}
		}
	}
	quicAddr := "/ip4/127.0.0.1/udp/" + qport + "/quic-v1"
	tcpAddr := "/ip4/127.0.0.1/tcp/" + tport
	if os.Getenv("AHTO_STRANGER_MEMBERSRC") == "lan" { // members dial from the LAN address, so go-libp2p's per-source limits count them
		quicAddr, tcpAddr = "/ip4/"+lan+"/udp/"+loPort+"/quic-v1", "/ip4/"+lan+"/tcp/"+lanTport
	}
	rid := m.relay.ID()
	only := func(h host.Host, id peer.ID, as ...string) peer.AddrInfo {
		h.Peerstore().ClearAddrs(id)
		if sw, ok := h.Network().(*swarm.Swarm); ok {
			sw.Backoff().Clear(id) // each try stands alone: a refused one must not make the next fail by backoff
		}
		ai := peer.AddrInfo{ID: id}
		for _, a := range as {
			ai.Addrs = append(ai.Addrs, ma.StringCast(a))
		}
		h.Peerstore().AddAddrs(id, ai.Addrs, time.Minute)
		return ai
	}
	drop := func(n *Node) func() {
		return func() {
			for _, p := range n.h.Network().Peers() {
				_ = n.h.Network().ClosePeer(p)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	cases := []struct {
		memberCase
		between func()
	}{
		{memberCase{"member QUIC dial", func(ctx context.Context) error {
			return m.mem.h.Connect(ctx, only(m.mem.h, rid, quicAddr))
		}}, drop(m.mem)},
		{memberCase{"member TCP fallback dial", func(ctx context.Context) error {
			return m.mem.h.Connect(ctx, only(m.mem.h, rid, tcpAddr))
		}}, drop(m.mem)},
		{memberCase{"relay-client member reserves (QUIC)", func(ctx context.Context) error {
			_, err := circuitv2.Reserve(ctx, m.mem.h, only(m.mem.h, rid, quicAddr))
			return err
		}}, drop(m.mem)},
		{memberCase{"phone member dials a circuit (QUIC to the relay)", func(ctx context.Context) error {
			only(m.kid.h, m.nat.ID())
			rc := ma.StringCast(quicAddr + "/p2p/" + rid.String() + "/p2p-circuit")
			only(m.kid.h, rid, quicAddr)
			err := m.kid.h.Connect(ctx, peer.AddrInfo{ID: m.nat.ID(), Addrs: []ma.Multiaddr{rc}})
			if err != nil { // the relay opens the last hop only over a connection it already has to the NAT node
				err = fmt.Errorf("%w [relay to NAT node: %v, relay reservations %d, NAT node conns to phone %d, to relay %d, all %d]", err, m.relay.h.Network().Connectedness(m.nat.ID()), m.relay.RelayStats().Reservations, len(m.nat.h.Network().ConnsToPeer(m.kid.ID())), len(m.nat.h.Network().ConnsToPeer(rid)), len(m.nat.h.Network().Conns()))
			}
			return err
		}}, func() {
			drop(m.kid)()
			for range 200 { // the relay frees a dropped circuit a moment later (see TestRelaySoak)
				if m.relay.RelayStats().Circuits == 0 {
					return
				}
				time.Sleep(25 * time.Millisecond)
			}
		}},
	}
	pace, _ := time.ParseDuration(os.Getenv("AHTO_STRANGER_PACE")) // for members that dial from the LAN address
	run := func(label string) {
		for _, c := range cases {
			between := c.between
			if pace > 0 { // go-libp2p lets one source open 16 connections in a burst, then 1 every 5 s: pace to stay under it
				between = func() { c.between(); time.Sleep(pace) }
			}
			ok, lat, lerr := trial(c.memberCase, tries, 8*time.Second, between)
			t.Logf("MEMBER %-6s %-52s success %d/%d p50 %v p95 %v max %v", label, c.name, ok, tries, quant(lat, .5), quant(lat, .95), quant(lat, 1))
			for _, e := range lerr {
				t.Logf("  failed %s", e)
			}
		}
	}
	run("none")
	if l := m.relay.g.lane; l != nil {
		t.Logf("lane holds %d member sources", l.size())
	}

	// The strangers come from the LAN address, which go-libp2p limits per source. With
	// AHTO_STRANGER_SRC=loopback they come from 127.0.0.1, which it does not: the stand-in for
	// many sources, each under the per-source limit, that together fill the inbound slots.
	src, target := lan, lan+":"+loPort
	if os.Getenv("AHTO_STRANGER_SRC") == "loopback" {
		src, target = "127.0.0.1", "127.0.0.1:"+qport
	}
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run", "^TestStrangerChild$")
	child.Env = append(os.Environ(), "AHTO_STRANGER_KIND=quic", "AHTO_STRANGER_N=1000", "AHTO_STRANGER_ROUNDS=1000000", "AHTO_STRANGER_ADDR="+target, "AHTO_STRANGER_HOST="+src)
	stderr, _ := child.StderrPipe()
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	ready := make(chan struct{})
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			if strings.HasPrefix(sc.Text(), "muted") {
				close(ready)
			}
		}
	}()
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		t.Fatal("strangers never started")
	}
	g0 := runtime.NumGoroutine()
	var peakIn, peakHalf, peakG atomic.Int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			peakIn.Store(max(peakIn.Load(), int64(inboundConns(m.relay))))
			peakHalf.Store(max(peakHalf.Load(), int64(halfOpen())))
			peakG.Store(max(peakG.Load(), int64(runtime.NumGoroutine())))
		}
	})
	prof := os.Getenv("AHTO_STRANGER_PROF")
	var cpuf *os.File
	cpu0 := cpuSeconds()
	t0 := time.Now()
	if prof != "" {
		cpuf, _ = os.Create(prof + "/cpu.pprof")
		_ = pprof.StartCPUProfile(cpuf)
	}
	run("loaded")
	secs := time.Since(t0).Seconds()
	if prof != "" {
		pprof.StopCPUProfile()
		_ = cpuf.Close()
		runtime.GC()
		hf, _ := os.Create(prof + "/heap.pprof")
		_ = pprof.Lookup("heap").WriteTo(hf, 0)
		_ = hf.Close()
	}
	close(stop)
	wg.Wait()
	t.Logf("LOAD peak inbound conns %d, peak half-open handshakes %d, peak goroutines +%d, heap %d KiB, RSS %d KiB, CPU %.2fs over %.0fs (%.0f%% of a core)",
		peakIn.Load(), peakHalf.Load(), peakG.Load()-int64(g0), heapAlloc()>>10, rssKiB(), cpuSeconds()-cpu0, secs, 100*(cpuSeconds()-cpu0)/secs)
}
