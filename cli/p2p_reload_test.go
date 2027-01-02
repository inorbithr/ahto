package cli

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	ucli "github.com/urfave/cli/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/config"
	"github.com/inorbithr/ahto/src/p2p"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/testwait"
)

// serveWith runs fn with the P2PService serveP2P makes over the config at cfgPath, as
// `ahto serve` does, and stops it after.
func serveWith(t *testing.T, cfgPath string, fn func(ctx context.Context, svc *p2p.Server)) {
	t.Helper()
	serveWithStop(t, cfgPath, func(ctx context.Context, svc *p2p.Server, _ func()) { fn(ctx, svc) })
}

// serveWithStop is serveWith that also hands fn the stop func (safe to call twice).
func serveWithStop(t *testing.T, cfgPath string, fn func(ctx context.Context, svc *p2p.Server, stop func())) {
	t.Helper()
	o := Options{EnvPrefix: EnvPrefix}
	cmd := &ucli.Command{
		Name: "ahto", Flags: append(Flags(o), &ucli.StringFlag{Name: "listen"}), Before: Before[Settings](o),
		Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
		Action: func(ctx context.Context, _ *ucli.Command) error {
			_, svc, stop, err := serveP2P(ctx)
			if err != nil {
				return err
			}
			defer stop()
			fn(ctx, svc.WithOps(p2pOps(ctx, nil)), stop)
			return nil
		},
	}
	if err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error", "--lake", filepath.Join(t.TempDir(), "lake")}); err != nil {
		t.Fatal(err)
	}
}

// reloadConfig is a config of loopback networks, each on a free port: id[:psk] entries.
func reloadConfig(t *testing.T, dir string, ids ...string) string {
	t.Helper()
	var b bytes.Buffer
	fmt.Fprintf(&b, "p2p:\n  enabled: true\n  dir: %s\n  nat: {port_map: false, autonat: false, hole_punching: false}\n  networks:\n", dir)
	for _, id := range ids {
		fmt.Fprintf(&b, "    - {id: %s, listen: [/ip4/127.0.0.1/tcp/0]}\n", id)
	}
	return b.String()
}

func nodeOf(svc *p2p.Server, id string) *p2p.Node {
	for _, nd := range svc.Nodes() {
		if nd.Self().Network == id {
			return nd
		}
	}
	return nil
}

// watchStream is a WatchPeers stream with no transport.
type watchStream struct {
	grpc.ServerStream
	ctx  context.Context
	sent *atomic.Bool // set by the first Send: the watch is registered on its node
}

func (w watchStream) Context() context.Context             { return w.ctx }
func (w watchStream) Send(*p2pv1.WatchPeersResponse) error { w.sent.Store(true); return nil }

// Reload starts a network the settings gained, with no restart and no change to the nodes
// that ran; a key-file change restarts only that node and ends its WatchPeers with
// node_restarted; a start that fails leaves every node running and answers reload_failed.
func TestReloadStartsRestartsAndFails(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	for _, id := range []string{"acme", "beta", "gamma", "delta"} {
		if _, _, err := p2p.LoadKey(filepath.Join(keys, id+".key"), true); err != nil {
			t.Fatal(err)
		}
	}
	psk := filepath.Join(keys, "delta.psk")
	writePSK := func(b byte) {
		key := bytes.Repeat([]byte{b}, 32)
		if err := os.Remove(psk); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := writePSKFile(psk, key); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(t, cfgPath, reloadConfig(t, keys, "acme", "beta"))

	serveWith(t, cfgPath, func(ctx context.Context, svc *p2p.Server) {
		acme, beta := nodeOf(svc, "acme"), nodeOf(svc, "beta")
		if acme == nil || beta == nil || len(svc.Nodes()) != 2 {
			t.Fatalf("nodes at start: %v", svc.Nodes())
		}

		// A new network starts with no restart.
		writeConfig(t, cfgPath, reloadConfig(t, keys, "acme", "beta", "gamma"))
		if err := svc.Reload(ctx); err != nil {
			t.Fatal(err)
		}
		res, err := svc.ListNetworks(ctx, &p2pv1.ListNetworksRequest{})
		if err != nil || len(res.GetNetworks()) != 3 {
			t.Fatalf("list: %v %v", res, err)
		}
		for _, n := range res.GetNetworks() {
			if n.GetRestartRequired() {
				t.Errorf("%s asks for a restart", n.GetId())
			}
		}
		if nodeOf(svc, "acme") != acme || nodeOf(svc, "beta") != beta || nodeOf(svc, "gamma") == nil {
			t.Fatal("the reload changed a node that did not change, or did not start gamma")
		}

		// A psk network waits for its file, then starts; a rewritten file restarts it alone.
		writeConfig(t, cfgPath, reloadConfig(t, keys, "acme", "beta", "gamma")+"    - {id: delta, psk_file: delta.psk, listen: [/ip4/127.0.0.1/tcp/0]}\n")
		if err := svc.Reload(ctx); err != nil || nodeOf(svc, "delta") != nil {
			t.Fatalf("a psk network with no file: %v, running %v", err, nodeOf(svc, "delta"))
		}
		writePSK(1)
		if err := svc.Reload(ctx); err != nil || nodeOf(svc, "delta") == nil {
			t.Fatalf("delta did not start once its file was there: %v", err)
		}
		delta, gamma := nodeOf(svc, "delta"), nodeOf(svc, "gamma")

		wctx, cancel := context.WithCancel(ctx)
		defer cancel()
		ended := make(chan error, 1)
		var deltaUp, gammaUp atomic.Bool
		go func() {
			ended <- svc.WatchPeers(&p2pv1.WatchPeersRequest{Network: "delta"}, watchStream{ctx: wctx, sent: &deltaUp})
		}()
		var other sync.WaitGroup
		other.Add(1)
		go func() { // gamma's stream must not end
			defer other.Done()
			_ = svc.WatchPeers(&p2pv1.WatchPeersRequest{Network: "gamma"}, watchStream{ctx: wctx, sent: &gammaUp})
		}()
		// A watch sends its first list once it is registered on its node; a restart before
		// that would find no node to watch (NotFound) instead of ending the watch.
		testwait.Eventually(t, "the watches did not register", func() bool { return deltaUp.Load() && gammaUp.Load() })

		writePSK(2)
		if err := svc.Reload(ctx); err != nil {
			t.Fatal(err)
		}
		err = <-ended
		if status.Code(err) != codes.Unavailable || protocol.Reason(err) != p2p.ReasonNodeRestarted {
			t.Fatalf("the watch of the restarted network ended with %v", err)
		}
		if nodeOf(svc, "delta") == nil || nodeOf(svc, "delta") == delta {
			t.Fatal("delta was not restarted")
		}
		if nodeOf(svc, "acme") != acme || nodeOf(svc, "beta") != beta || nodeOf(svc, "gamma") != gamma {
			t.Fatal("the restart of delta touched another node")
		}

		// A network that cannot start (its address is taken) fails the reload and leaves the nodes.
		l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = l.Close() }()
		if _, _, err := p2p.LoadKey(filepath.Join(keys, "bad.key"), true); err != nil {
			t.Fatal(err)
		}
		before := svc.Nodes()
		writeConfig(t, cfgPath, reloadConfig(t, keys, "acme", "beta", "gamma")+
			"    - {id: delta, psk_file: delta.psk, listen: [/ip4/127.0.0.1/tcp/0]}\n"+
			fmt.Sprintf("    - {id: bad, listen: [/ip4/127.0.0.1/tcp/%d]}\n", l.Addr().(*net.TCPAddr).Port))
		err = svc.Reload(ctx)
		if status.Code(err) != codes.FailedPrecondition || protocol.Reason(err) != p2p.ReasonReloadFailed {
			t.Fatalf("a failed start: %v", err)
		}
		after := svc.Nodes()
		if len(after) != len(before) {
			t.Fatalf("nodes after a failed reload: %d, want %d", len(after), len(before))
		}
		for i := range before {
			if after[i] != before[i] {
				t.Errorf("node %d changed by a failed reload", i)
			}
		}
		cancel()
		other.Wait()
	})
}

// A join, a create and a SIGHUP-style reload at once do not lose a settings write: every
// network saved by a call runs afterwards (run with -race).
func TestReloadConcurrentWithSaves(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	saved := filepath.Join(dir, "saved.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	// The config file sets p2p.networks, which saveNetwork refuses to hide: the networks
	// live in the saved file only.
	writeConfig(t, cfgPath, "p2p:\n  enabled: true\n  dir: "+keys+"\n  nat: {port_map: false, autonat: false, hole_punching: false}\n")
	writeConfig(t, saved, "protocol:\n  listen: 127.0.0.1:18099\np2p:\n  networks:\n    - {id: acme, listen: [/ip4/127.0.0.1/tcp/0]}\n")
	if _, _, err := p2p.LoadKey(filepath.Join(keys, "acme.key"), true); err != nil {
		t.Fatal(err)
	}
	serveWith(t, cfgPath, func(ctx context.Context, svc *p2p.Server) {
		const n = 6
		var wg sync.WaitGroup
		for i := range n {
			wg.Add(2)
			go func() {
				defer wg.Done()
				id := fmt.Sprintf("net%d", i)
				res, err := svc.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: id, Listen: []string{"/ip4/127.0.0.1/tcp/0"}})
				if err != nil || res.GetRestartRequired() {
					t.Errorf("CreateNetwork %s: %v %v", id, res, err)
				}
			}()
			go func() {
				defer wg.Done()
				if err := svc.Reload(ctx); err != nil {
					t.Errorf("Reload: %v", err)
				}
			}()
		}
		wg.Wait()
		if err := svc.Reload(ctx); err != nil {
			t.Fatal(err)
		}
		if got := len(svc.Nodes()); got != n+1 {
			t.Errorf("running networks: %d, want %d (a settings write was lost)", got, n+1)
		}
	})
}

// A soak: Reload adds and removes a network 40 times while readers hit the node list and
// WatchPeers streams come and go. Afterwards the goroutines are back to where they were and
// the heap is flat after a GC. With AHTO_SOAK_PROFILE=<dir> it writes heap and CPU profiles
// there (run with -race for the data-race check).
func TestReloadSoak(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	for _, id := range []string{"acme", "beta"} {
		if _, _, err := p2p.LoadKey(filepath.Join(keys, id+".key"), true); err != nil {
			t.Fatal(err)
		}
	}
	two, three := reloadConfig(t, keys, "acme"), reloadConfig(t, keys, "acme", "beta")
	writeConfig(t, cfgPath, two)
	heap := func() uint64 {
		var m runtime.MemStats
		for range 3 {
			runtime.GC()
		}
		runtime.ReadMemStats(&m)
		return m.HeapAlloc
	}
	serveWith(t, cfgPath, func(ctx context.Context, svc *p2p.Server) {
		svc.WatchEvery = 5 * time.Millisecond
		cycle := func(n int) {
			var reads atomic.Int64
			rctx, stopReaders := context.WithCancel(ctx)
			var wg sync.WaitGroup
			for range 8 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for rctx.Err() == nil {
						_, _ = svc.GetSelf(rctx, &p2pv1.GetSelfRequest{Network: "acme"})
						_, _ = svc.GetSelf(rctx, &p2pv1.GetSelfRequest{Network: "beta"})
						reads.Add(2)
					}
				}()
			}
			wg.Add(1)
			go func() { // a watcher that comes back each time its node restarts
				defer wg.Done()
				for rctx.Err() == nil {
					_ = svc.WatchPeers(&p2pv1.WatchPeersRequest{Network: "beta"}, watchStream{ctx: rctx, sent: new(atomic.Bool)})
				}
			}()
			for i := range n {
				cfg := three
				if i%2 == 1 {
					cfg = two
				}
				writeConfig(t, cfgPath, cfg)
				if err := svc.Reload(ctx); err != nil {
					t.Errorf("Reload %d: %v", i, err)
				}
			}
			stopReaders()
			wg.Wait()
			t.Logf("%d reloads, %d reads of the node list", n, reads.Load())
		}
		cycle(4) // warm up: pools, the first node's lazily made state
		base, baseHeap := runtime.NumGoroutine(), heap()
		if dir := os.Getenv("AHTO_SOAK_PROFILE"); dir != "" {
			f, err := os.Create(filepath.Join(dir, "cpu.pprof"))
			if err != nil {
				t.Fatal(err)
			}
			_ = pprof.StartCPUProfile(f)
			defer func() { pprof.StopCPUProfile(); _ = f.Close() }()
		}
		cycle(40)
		writeConfig(t, cfgPath, two)
		if err := svc.Reload(ctx); err != nil {
			t.Fatal(err)
		}
		testwait.Eventually(t, "goroutines did not return to the baseline", func() bool { return runtime.NumGoroutine() <= base+2 })
		end := heap()
		t.Logf("goroutines %d -> %d, heap %d -> %d bytes", base, runtime.NumGoroutine(), baseHeap, end)
		if end > baseHeap+baseHeap/4+4<<20 {
			t.Errorf("the heap grew from %d to %d bytes", baseHeap, end)
		}
		if dir := os.Getenv("AHTO_SOAK_PROFILE"); dir != "" {
			for _, p := range []string{"heap", "allocs"} {
				f, err := os.Create(filepath.Join(dir, p+".pprof"))
				if err != nil {
					t.Fatal(err)
				}
				_ = pprof.Lookup(p).WriteTo(f, 0)
				_ = f.Close()
			}
		}
	})
}

// LeaveNetwork end to end: two networks in the saved file, one runs with a key, a log and a
// psk file. A wrong confirm changes nothing; the right one saves the settings without the
// network, stops its node, deletes its files and leaves the other network and its files.
func TestLeaveNetworkEndToEnd(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	saved := filepath.Join(dir, "saved.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	writeConfig(t, cfgPath, "p2p:\n  enabled: true\n  dir: "+keys+"\n  nat: {port_map: false, autonat: false, hole_punching: false}\n")
	writeConfig(t, saved, "p2p:\n  networks:\n    - {id: acme, listen: [/ip4/127.0.0.1/tcp/0]}\n    - {id: beta, listen: [/ip4/127.0.0.1/tcp/0]}\n")
	pids := map[string]string{}
	for _, id := range []string{"acme", "beta"} {
		_, pid, err := p2p.LoadKey(filepath.Join(keys, id+".key"), true)
		if err != nil {
			t.Fatal(err)
		}
		pids[id] = pid.String()
		if err := os.WriteFile(filepath.Join(keys, id+".members"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	serveWith(t, cfgPath, func(ctx context.Context, svc *p2p.Server) {
		if len(svc.Nodes()) != 2 {
			t.Fatalf("nodes at start: %d", len(svc.Nodes()))
		}
		_, err := svc.LeaveNetwork(ctx, &p2pv1.LeaveNetworkRequest{Network: "acme", ConfirmPeerId: pids["beta"]})
		if protocol.Reason(err) != p2p.ReasonConfirmMismatch || len(svc.Nodes()) != 2 {
			t.Fatalf("a wrong confirm: %v", err)
		}
		if _, err := os.Stat(filepath.Join(keys, "acme.key")); err != nil {
			t.Fatal("a wrong confirm deleted the key")
		}
		res, err := svc.LeaveNetwork(ctx, &p2pv1.LeaveNetworkRequest{Network: "acme", ConfirmPeerId: pids["acme"]})
		if err != nil || res.GetRestartRequired() || res.GetFilesRemoved() != 2 {
			t.Fatalf("leave: %v %v", res, err)
		}
		if nodeOf(svc, "acme") != nil || nodeOf(svc, "beta") == nil {
			t.Fatal("the wrong node was stopped")
		}
		for _, f := range []string{"acme.key", "acme.members"} {
			if _, err := os.Lstat(filepath.Join(keys, f)); !os.IsNotExist(err) {
				t.Errorf("%s remains: %v", f, err)
			}
		}
		for _, f := range []string{"beta.key", "beta.members"} {
			if _, err := os.Lstat(filepath.Join(keys, f)); err != nil {
				t.Errorf("%s of the other network is gone: %v", f, err)
			}
		}
		b, _ := os.ReadFile(saved)
		if bytes.Contains(b, []byte("acme")) || !bytes.Contains(b, []byte("beta")) {
			t.Fatalf("the saved settings: %s", b)
		}
	})
}

// A restarted node whose listen address is still held for a moment starts once it is free,
// and one whose address stays held fails with an error that is its own.
func TestNewWithRetryWaitsForAddress(t *testing.T) {
	p2pEnv(t)
	f := false
	dir := t.TempDir()
	if _, _, err := p2p.LoadKey(filepath.Join(dir, "acme.key"), true); err != nil {
		t.Fatal(err)
	}
	hold, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Close() }()
	s := p2p.Settings{Enabled: true, Mode: p2p.ModeServer, Dir: dir, NAT: p2p.NAT{PortMap: &f, AutoNAT: &f, HolePunching: &f}}
	n := p2p.Network{ID: "acme", KeyFile: "acme.key", Listen: []string{"/ip4/127.0.0.1/tcp/" + fmt.Sprint(hold.Addr().(*net.TCPAddr).Port)}}
	s.Networks = []p2p.Network{n}
	s.SetDefaults()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(150*time.Millisecond, func() { _ = hold.Close() })
	nd, err := newWithRetry(s, s.Networks[0])
	if err != nil {
		t.Fatalf("the node did not start after the address was freed: %v", err)
	}
	_ = nd.Close()
	// Held for good: the retries end and the error comes back.
	hold2, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold2.Close() }()
	s.Networks[0].Listen = []string{"/ip4/127.0.0.1/tcp/" + fmt.Sprint(hold2.Addr().(*net.TCPAddr).Port)}
	start := time.Now()
	if nd, err := newWithRetry(s, s.Networks[0]); err == nil {
		_ = nd.Close()
		t.Fatal("a node started on a held address")
	}
	if d := time.Since(start); d < 600*time.Millisecond {
		t.Errorf("gave up after %v, want the three waits (700ms)", d)
	}
}

// A Reload that races stop() either runs before it (and stop closes what it started) or
// fails after it: no node is left running, and a Reload after stop starts nothing.
func TestReloadRacingStopLeavesNoNode(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	ids := []string{"acme", "beta", "gamma"}
	for _, id := range ids {
		if _, _, err := p2p.LoadKey(filepath.Join(keys, id+".key"), true); err != nil {
			t.Fatal(err)
		}
	}
	one, all := reloadConfig(t, keys, "acme"), reloadConfig(t, keys, ids...)
	writeConfig(t, cfgPath, one)
	serveWithStop(t, cfgPath, func(ctx context.Context, svc *p2p.Server, stop func()) {
		base := runtime.NumGoroutine()
		writeConfig(t, cfgPath, all)
		var wg sync.WaitGroup
		for range 6 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = svc.Reload(ctx) // the SIGHUP body; an error after stop is the point
			}()
		}
		stop()
		wg.Wait()
		if n := svc.Nodes(); len(n) != 0 {
			t.Fatalf("%d nodes left running after stop", len(n))
		}
		if err := svc.Reload(ctx); err == nil {
			t.Error("Reload after stop succeeded")
		}
		if n := svc.Nodes(); len(n) != 0 {
			t.Fatalf("a Reload after stop started %d nodes", len(n))
		}
		testwait.Eventually(t, "goroutines did not return to the baseline after stop", func() bool { return runtime.NumGoroutine() <= base+2 })
	})
}

// Restarting a psk network through Reload leaves no goroutine behind: Node.Close ends the
// node's Start goroutine, so the count after a short settle is the count before.
func TestReloadRestartGoroutines(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	if _, _, err := p2p.LoadKey(filepath.Join(keys, "delta.key"), true); err != nil {
		t.Fatal(err)
	}
	psk := filepath.Join(keys, "delta.psk")
	writePSK := func(b byte) {
		if err := os.Remove(psk); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if err := writePSKFile(psk, bytes.Repeat([]byte{b}, 32)); err != nil {
			t.Fatal(err)
		}
	}
	writePSK(1)
	writeConfig(t, cfgPath, "p2p:\n  enabled: true\n  dir: "+keys+"\n  nat: {port_map: false, autonat: false, hole_punching: false}\n  networks:\n    - {id: delta, psk_file: delta.psk, listen: [/ip4/127.0.0.1/tcp/0]}\n")
	serveWith(t, cfgPath, func(ctx context.Context, svc *p2p.Server) {
		restart := func(b byte) {
			writePSK(b)
			if err := svc.Reload(ctx); err != nil {
				t.Fatal(err)
			}
		}
		restart(2) // warm up
		time.Sleep(200 * time.Millisecond)
		before := runtime.NumGoroutine()
		for i := range 10 {
			restart(byte(3 + i))
		}
		right := runtime.NumGoroutine()
		time.Sleep(500 * time.Millisecond)
		settled := runtime.NumGoroutine()
		t.Logf("goroutines: before %d, right after 10 restarts %d, after settle %d", before, right, settled)
		testwait.Eventually(t, "goroutines did not return to the baseline after restarts", func() bool { return runtime.NumGoroutine() <= before+1 })
	})
}

// SetNetworkBootstrap end to end: add, a duplicate, remove, and every refusal; the other
// network and the unrelated keys of the saved file are untouched, and no node is restarted.
func TestSetNetworkBootstrapEndToEnd(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	keys := filepath.Join(dir, "keys")
	cfgPath := filepath.Join(dir, "ahto.yaml")
	saved := filepath.Join(dir, "saved.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	writeConfig(t, cfgPath, "p2p:\n  enabled: true\n  dir: "+keys+"\n  nat: {port_map: false, autonat: false, hole_punching: false}\n")
	pidA := mustPeer(t, filepath.Join(dir, "a.key"))
	pidB := mustPeer(t, filepath.Join(dir, "b.key"))
	a1 := "/ip4/192.0.2.7/tcp/4100/p2p/" + pidA
	a2 := "/ip4/192.0.2.7/udp/4100/quic-v1/p2p/" + pidA
	b1 := "/ip4/192.0.2.9/tcp/4100/p2p/" + pidB
	const tail = "public: false\n"
	before := "p2p:\n  networks:\n    - {id: acme, listen: [/ip4/127.0.0.1/tcp/0]}\n    - {id: beta, listen: [/ip4/127.0.0.1/tcp/0], bootstrap: [" + b1 + "]}\n" + tail
	writeConfig(t, saved, before)
	acmeSelf := ""
	for _, id := range []string{"acme", "beta"} {
		pid := mustPeer(t, filepath.Join(keys, id+".key"))
		if id == "acme" {
			acmeSelf = pid
		}
		if err := os.WriteFile(filepath.Join(keys, id+".members"), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	serveWith(t, cfgPath, func(ctx context.Context, svc *p2p.Server) {
		nodes := svc.Nodes()
		set := func(add, remove []string) (*p2pv1.SetNetworkBootstrapResponse, error) {
			return svc.SetNetworkBootstrap(ctx, &p2pv1.SetNetworkBootstrapRequest{Network: "acme", Add: add, Remove: remove})
		}
		res, err := set([]string{a1, a2}, nil)
		if err != nil || !res.GetRestartRequired() || len(res.GetBootstrap()) != 2 {
			t.Fatalf("add: %v %v", res, err)
		}
		res, err = set([]string{a1}, nil) // a duplicate is a no-op
		if err != nil || len(res.GetBootstrap()) != 2 {
			t.Fatalf("duplicate: %v %v", res, err)
		}
		if got := loadSavedNetworks(t, saved); len(got["acme"].Bootstrap) != 2 || len(got["beta"].Bootstrap) != 1 || got["beta"].Bootstrap[0] != b1 {
			t.Fatalf("saved after add: %+v", got)
		}
		afterAdd, _ := os.ReadFile(saved)
		if !bytes.Contains(afterAdd, []byte(tail)) {
			t.Errorf("an unrelated key changed:\n%s", afterAdd)
		}
		for _, c := range []struct {
			name        string
			net         string
			add, remove []string
			code        codes.Code
			reason      string
		}{
			{"own id", "acme", []string{"/ip4/192.0.2.7/tcp/4100/p2p/" + acmeSelf}, nil, codes.InvalidArgument, p2p.ReasonBootstrapInvalid},
			{"malformed", "acme", []string{"/ip4/192.0.2.7/tcp/4100"}, nil, codes.InvalidArgument, p2p.ReasonBootstrapInvalid},
			{"not an address", "acme", []string{"nonsense"}, nil, codes.InvalidArgument, p2p.ReasonBootstrapInvalid},
			{"absent removal", "acme", nil, []string{b1}, codes.NotFound, p2p.ReasonBootstrapNotFound},
			{"unknown network", "gamma", []string{a1}, nil, codes.NotFound, ""},
			{"empty", "acme", nil, nil, codes.InvalidArgument, ""},
		} {
			_, err := svc.SetNetworkBootstrap(ctx, &p2pv1.SetNetworkBootstrapRequest{Network: c.net, Add: c.add, Remove: c.remove})
			if status.Code(err) != c.code || protocol.Reason(err) != c.reason {
				t.Errorf("%s: %v, want %v %q", c.name, err, c.code, c.reason)
			}
		}
		if now, _ := os.ReadFile(saved); !bytes.Equal(now, afterAdd) {
			t.Errorf("a refusal changed the file:\n%s", now)
		}
		res, err = set(nil, []string{a1})
		if err != nil || len(res.GetBootstrap()) != 1 || res.GetBootstrap()[0] != a2 {
			t.Fatalf("remove: %v %v", res, err)
		}
		if got := loadSavedNetworks(t, saved); got["beta"].Bootstrap[0] != b1 || len(got["beta"].Bootstrap) != 1 {
			t.Fatalf("the other network changed: %+v", got)
		}
		if len(svc.Nodes()) != len(nodes) || svc.Nodes()[0] != nodes[0] {
			t.Error("a node was restarted")
		}
	})
}

func mustPeer(t *testing.T, path string) string {
	t.Helper()
	_, pid, err := p2p.LoadKey(path, true)
	if err != nil {
		t.Fatal(err)
	}
	return pid.String()
}

func loadSavedNetworks(t *testing.T, path string) map[string]p2p.Network {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		P2P struct {
			Networks []p2p.Network `yaml:"networks"`
		} `yaml:"p2p"`
	}
	if err := config.LoadDocument(b, &doc); err != nil {
		t.Fatal(err)
	}
	out := map[string]p2p.Network{}
	for _, n := range doc.P2P.Networks {
		out[n.ID] = n
	}
	return out
}

// `ahto p2p bootstrap add|remove` edits the saved file through the same function the call uses.
func TestP2PBootstrapCommand(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ahto.yaml")
	saved := filepath.Join(dir, "saved.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", saved)
	writeConfig(t, cfgPath, "p2p:\n  enabled: true\n  dir: "+filepath.Join(dir, "keys")+"\n")
	writeConfig(t, saved, "p2p:\n  networks:\n    - {id: studio, listen: [/ip4/127.0.0.1/tcp/0]}\n")
	addr := "/ip4/192.0.2.7/tcp/4100/p2p/" + mustPeer(t, filepath.Join(dir, "srv.key"))
	if out, err := ahtoAt(t, cfgPath, "bootstrap", "add", "--network", "studio", addr); err != nil || !strings.Contains(out, addr) {
		t.Fatalf("add: %q %v", out, err)
	}
	if got := loadSavedNetworks(t, saved)["studio"].Bootstrap; len(got) != 1 || got[0] != addr {
		t.Fatalf("saved: %v", got)
	}
	if _, err := ahtoAt(t, cfgPath, "bootstrap", "remove", "--network", "studio", addr); err != nil {
		t.Fatal(err)
	}
	if got := loadSavedNetworks(t, saved)["studio"].Bootstrap; len(got) != 0 {
		t.Fatalf("saved after remove: %v", got)
	}
	if _, err := ahtoAt(t, cfgPath, "bootstrap", "remove", "--network", "studio", addr); err == nil {
		t.Fatal("removing an absent address succeeded")
	}
}

// When a config file sets p2p.networks, ahto leaves the edit to the person: the error names
// the edit they asked for, not always "add the network".
func TestEditNetworksSaysWhatToDoByHand(t *testing.T) {
	p2pEnv(t)
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "ahto.yaml")
	t.Setenv(EnvPrefix+"SETTINGS_FILE", filepath.Join(dir, "saved.yaml"))
	writeConfig(t, cfgPath, "p2p:\n  enabled: true\n  dir: "+filepath.Join(dir, "keys")+"\n  networks:\n    - {id: studio, listen: [/ip4/127.0.0.1/tcp/0]}\n")
	const a, b = "/ip4/192.0.2.7/tcp/4100", "/ip4/192.0.2.9/tcp/4100"
	entry := map[string]any{"id": "studio"}
	bootstrap := func(add, remove []string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := setBootstrap(ctx, "studio", add, remove)
			return err
		}
	}
	for name, tc := range map[string]struct {
		edit func(context.Context) error
		want []string
	}{
		"create or join": {func(ctx context.Context) error { _, err := saveNetwork(ctx, entry, false, nil); return err }, []string{"; add the network there by hand"}},
		"leave":          {func(ctx context.Context) error { return forgetNetwork(ctx, "studio") }, []string{"; remove the network there by hand"}},
		"pin": {func(ctx context.Context) error {
			_, err := pinNetworkFingerprint(ctx, "studio", "ca", "fp")
			return err
		}, []string{"; set the network's fingerprint there by hand", "fingerprint: fp"}},
		"bootstrap add":    {bootstrap([]string{a}, nil), []string{"; add these to the network's bootstrap there by hand", a}},
		"bootstrap remove": {bootstrap(nil, []string{b}), []string{"; remove these from the network's bootstrap there by hand", b}},
		"bootstrap both":   {bootstrap([]string{a}, []string{b}), []string{"; remove " + b + " from the network's bootstrap and add these there by hand", a}},
	} {
		t.Run(name, func(t *testing.T) {
			o := Options{EnvPrefix: EnvPrefix}
			cmd := &ucli.Command{
				Name: "ahto", Flags: Flags(o), Before: Before[Settings](o), Writer: &bytes.Buffer{}, ErrWriter: &bytes.Buffer{},
				Action: func(ctx context.Context, _ *ucli.Command) error { return tc.edit(ctx) },
			}
			err := cmd.Run(t.Context(), []string{"ahto", "--config", cfgPath, "--log-level", "error"})
			if err == nil {
				t.Fatal("edited a list a config file sets")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%q does not say %q", err, w)
				}
			}
		})
	}
}
