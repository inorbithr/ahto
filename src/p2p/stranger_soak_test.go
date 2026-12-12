package p2p

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"os"
	"os/exec"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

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
		pc, err := (&net.ListenConfig{}).ListenPacket(context.Background(), "udp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		mc := &mutable{PacketConn: pc}
		tr := &quic.Transport{Conn: mc}
		ua, _ := net.ResolveUDPAddr("udp", addr)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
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
				if c, err := tr.Dial(ctx, ua, cfg, &quic.Config{HandshakeIdleTimeout: time.Minute}); err == nil {
					ok.Add(1)
					_ = c.CloseWithError(0, "")
				}
			})
		}
		time.Sleep(1500 * time.Millisecond) // every Initial has arrived and the server's flight is out
		mc.muted.Store(true)
		println("muted")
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
// AHTO_STRANGER_HOST=<ip> listens on and dials that address instead of 127.0.0.1
// (go-libp2p does not apply its per-IP limit to loopback). Study 0091 holds the numbers.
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
