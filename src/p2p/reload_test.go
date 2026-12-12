package p2p

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	p2pv1 "github.com/inorbithr/ahto/sdk/go/ahto/p2p/v1"
	"github.com/inorbithr/ahto/src/protocol"
)

// A stream on a node ends with node_restarted when Swap takes the node out and Drain
// retires it, Drain returns once the stream has, and a stream that loaded the old node
// and registers after the swap is refused: no stream runs on a node when it is closed.
func TestServerDrainEndsWatchers(t *testing.T) {
	s := testSettings(t, ModeServer)
	keyFor(t, s)
	a := start(t, s, Network{ID: "acme"})
	srv := NewServer([]*Node{a}, nil)
	srv.WatchEvery = 10 * time.Millisecond

	var wg sync.WaitGroup
	var running atomic.Int32
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			running.Add(1)
			errs <- srv.WatchPeers(&p2pv1.WatchPeersRequest{Network: "acme"}, &watchStream{ctx: t.Context(), out: make(chan *p2pv1.WatchPeersResponse, 64)})
			running.Add(-1)
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		srv.rl.wmu.Lock()
		w := srv.rl.watched[a]
		srv.rl.wmu.Unlock()
		if w != nil && running.Load() == 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the streams did not register")
		}
		time.Sleep(5 * time.Millisecond)
	}
	srv.Swap(nil)
	srv.Drain(a, DrainTimeout)
	wg.Wait()
	close(errs)
	for err := range errs {
		if status.Code(err) != codes.Unavailable || protocol.Reason(err) != ReasonNodeRestarted {
			t.Errorf("a stream on the retired node ended with %v", err)
		}
	}
	if _, ok := srv.watching(a); ok {
		t.Error("a stream registered on a node that is no longer in the list")
	}
	if _, err := srv.node("acme"); status.Code(err) != codes.NotFound {
		t.Errorf("the swapped-out network: %v", err)
	}
}

// Swaps under concurrent reads: every reader sees a whole list (old or new), never a mix.
func TestServerSwapIsWhole(t *testing.T) {
	s := testSettings(t, ModeServer)
	keyFor(t, s)
	a := start(t, s, Network{ID: "acme"})
	_, _, err := LoadKey(s.KeyPath(Network{ID: "beta"}), true)
	if err != nil {
		t.Fatal(err)
	}
	b := start(t, s, Network{ID: "beta"})
	srv := NewServer([]*Node{a}, nil)
	var stop atomic.Bool
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				l := srv.Nodes()
				if len(l) != 1 && (len(l) != 2 || l[0] != a || l[1] != b) {
					t.Errorf("a torn list: %v", l)
					return
				}
			}
		}()
	}
	for range 2000 {
		srv.Swap([]*Node{a, b})
		srv.Swap([]*Node{a})
	}
	stop.Store(true)
	wg.Wait()
}

// BenchmarkServerNode is the read every request makes: find a network's node by id. Four
// networks, in parallel, so a lock would show.
func BenchmarkServerNode(b *testing.B) {
	nodes := make([]*Node, 4)
	for i, id := range []string{"acme", "beta", "gamma", "delta"} {
		nodes[i] = &Node{n: Network{ID: id}}
	}
	srv := NewServer(nodes, nil)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			nd, err := srv.node("delta")
			if err != nil {
				b.Fatal(err)
			}
			nd.leave()
		}
	})
}

// A unary call that found its node before Reload retired it finishes against an open node:
// Drain waits for it, and only then may the node be closed.
func TestDrainWaitsForCallInFlight(t *testing.T) {
	a := &Node{n: Network{ID: "acme"}}
	srv := NewServer([]*Node{a}, nil)
	nd, err := srv.node("acme") // the call holds the old list's node
	if err != nil {
		t.Fatal(err)
	}
	srv.Swap(nil)
	drained := make(chan struct{})
	go func() { srv.Drain(a, DrainTimeout); close(drained) }()
	select {
	case <-drained:
		t.Fatal("Drain returned while a call was still using the node")
	case <-time.After(50 * time.Millisecond):
	}
	nd.leave() // the call returns
	select {
	case <-drained:
	case <-time.After(time.Second):
		t.Fatal("Drain did not return after the call did")
	}
	if a.inflight.held() {
		t.Error("the node is still held after every call returned")
	}
	if _, err := srv.node("acme"); status.Code(err) != codes.NotFound {
		t.Errorf("the retired node was found: %v", err)
	}
}

// A call that never returns holds Reload back no longer than DrainTimeout.
func TestDrainGivesUpOnHungCall(t *testing.T) {
	a := &Node{n: Network{ID: "acme"}}
	srv := NewServer([]*Node{a}, nil)
	if _, err := srv.node("acme"); err != nil { // never leaves
		t.Fatal(err)
	}
	srv.Swap(nil)
	start := time.Now()
	srv.Drain(a, 200*time.Millisecond)
	if d := time.Since(start); d < 150*time.Millisecond || d > time.Second {
		t.Errorf("Drain took %v, want about 200ms", d)
	}
}

// Calls racing Swap and Drain: a call that got a node holds it until it returns, so a node
// is never retired while held (run with -race).
func TestNodeHeldNeverRetired(t *testing.T) {
	a, b := &Node{n: Network{ID: "acme"}}, &Node{n: Network{ID: "beta"}}
	srv := NewServer([]*Node{a, b}, nil)
	var closed atomic.Bool
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if nd, err := srv.node("beta"); err == nil {
					runtime.Gosched() // the call is in flight while Drain and the "close" run
					time.Sleep(20 * time.Microsecond)
					if closed.Load() {
						t.Error("a call holds a closed node")
						return
					}
					nd.leave()
				} else {
					runtime.Gosched() // not found while swapped out: let the loop below run
				}
			}
		}()
	}
	for range 300 {
		srv.Swap([]*Node{a})
		srv.Drain(b, DrainTimeout)
		closed.Store(true)
		time.Sleep(50 * time.Microsecond) // the node is "closed" here
		closed.Store(false)
		srv.Swap([]*Node{a, b})
	}
	close(stop)
	wg.Wait()
}

// Settings saved and Reload failed: Create, Join and FinishJoin still return what they
// made, with restart_required, so the client keeps the grant key, peer ID and invite ID it
// needs (a retry would answer AlreadyExists). The reload error is logged, not returned.
func TestSavedButReloadFailedKeepsResult(t *testing.T) {
	failing := func(context.Context) error {
		return protocol.ReasonStatus(codes.FailedPrecondition, ReasonReloadFailed, "p2p: reload: the node did not start", nil)
	}
	srv := NewServer(nil, nil).WithReload(failing).WithOps(Ops{
		Create: func(context.Context, *p2pv1.CreateNetworkRequest) (*p2pv1.CreateNetworkResponse, error) {
			return &p2pv1.CreateNetworkResponse{Network: "acme"}, nil
		},
		Join: func(context.Context, *p2pv1.JoinNetworkRequest) (*p2pv1.JoinNetworkResponse, error) {
			return &p2pv1.JoinNetworkResponse{Network: "acme", PeerId: "peer-1", InviteId: "inv-1"}, nil
		},
		Finish: func(context.Context, *p2pv1.FinishJoinRequest) (*p2pv1.FinishJoinResponse, error) {
			return &p2pv1.FinishJoinResponse{Network: "acme"}, nil
		},
	})
	ctx := t.Context()
	c, err := srv.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "acme"})
	if err != nil || !c.GetRestartRequired() || c.GetNetwork() != "acme" {
		t.Errorf("CreateNetwork = %v, %v", c, err)
	}
	j, err := srv.JoinNetwork(ctx, &p2pv1.JoinNetworkRequest{Invite: "i", Fingerprint: "f"})
	if err != nil || !j.GetRestartRequired() || j.GetPeerId() != "peer-1" || j.GetInviteId() != "inv-1" {
		t.Errorf("JoinNetwork = %v, %v", j, err)
	}
	f, err := srv.FinishJoin(ctx, &p2pv1.FinishJoinRequest{Grant: "g"})
	if err != nil || !f.GetRestartRequired() {
		t.Errorf("FinishJoin = %v, %v", f, err)
	}
	// A change that is not saved still fails as itself.
	bad := NewServer(nil, nil).WithReload(failing).WithOps(Ops{
		Create: func(context.Context, *p2pv1.CreateNetworkRequest) (*p2pv1.CreateNetworkResponse, error) {
			return nil, Coded(codes.AlreadyExists, errors.New("exists"))
		},
	})
	if _, err := bad.CreateNetwork(ctx, &p2pv1.CreateNetworkRequest{Network: "acme"}); status.Code(err) != codes.AlreadyExists {
		t.Errorf("an unsaved change = %v, want AlreadyExists", err)
	}
}

// Close sets the closed flag, empties the list and returns the nodes; a Reload or
// Reconfigure after it fails before it runs anything.
func TestServerCloseBlocksLaterReload(t *testing.T) {
	var ran int
	s := NewServer(nil, NewShares(nil)).WithReload(func(context.Context) error { ran++; return nil })
	if err := s.Reload(t.Context()); err != nil || ran != 1 {
		t.Fatalf("Reload before Close: %v, ran %d", err, ran)
	}
	if got := s.Close(time.Second); len(got) != 0 {
		t.Fatalf("Close returned %d nodes from an empty server", len(got))
	}
	if err := s.Reload(t.Context()); err == nil || ran != 1 {
		t.Fatalf("Reload after Close: %v, ran %d", err, ran)
	}
	changed := false
	if _, err := s.Reconfigure(t.Context(), func() (string, error) { changed = true; return "x", nil }); err == nil || changed {
		t.Fatalf("Reconfigure after Close: %v, changed %v", err, changed)
	}
	if s.Close(time.Second) != nil {
		t.Fatal("a second Close returned nodes")
	}
}
