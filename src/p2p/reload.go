package p2p

import (
	"context"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"

	"github.com/inorbithr/ahto/src/protocol"
)

// The ErrorInfo reasons of a reload (RFC 0051 section 7), domain protocol.ErrorDomain.
const (
	// ReasonReloadFailed: the settings are saved and restart_required is true. A reload
	// that fails before it swaps leaves the running nodes unchanged; one whose restarted
	// node did not start names that network, which is down until the next reload.
	ReasonReloadFailed = "reload_failed"
	// ReasonNodeRestarted ends a WatchPeers stream whose network's node was replaced or
	// removed (UNAVAILABLE); the client watches again.
	ReasonNodeRestarted = "node_restarted"
)

// inflight is the holds on a node: stripes, one cache line each, so requests on many cores
// do not contend on one counter. A hold adds to a random stripe and leaves the same one, so
// every stripe is never negative and the sum is zero only when nothing is held.
type inflight [256]struct {
	n atomic.Int64
	_ [120]byte
}

// held is a node a call holds: use it as the *Node and defer leave.
type held struct {
	*Node
	i uint32
}

func (h held) leave() { h.inflight[h.i].n.Add(-1) }

func (f *inflight) add() uint32 {
	i := rand.Uint32() % uint32(len(f)) //nolint:gosec // a stripe pick, not a secret; per-thread generator: no lock, no allocation
	f[i].n.Add(1)
	return i
}

func (f *inflight) held() bool {
	for i := range f {
		if f[i].n.Load() > 0 {
			return true
		}
	}
	return false
}

// DrainTimeout is how long Drain waits for the calls and streams on a node it retires.
const DrainTimeout = 5 * time.Second

// reloader is what a reload shares: one mutex for Reload and the settings save of the
// calls that start a network, and the stream signal per node.
type reloader struct {
	mu     sync.Mutex // Reload, and read-change-write-Reload of a saving call
	fn     func(context.Context) error
	closed bool // set by Close under mu: a later Reload or Reconfigure starts nothing

	wmu     sync.Mutex // watchers; taken at a stream's start and end only
	watched map[*Node]*watchers
}

// watchers are the streams open on one node; they end when gone closes. Drain counts them
// with the calls in flight (Node.inflight), not here.
type watchers struct {
	gone chan struct{} // closed when the node is retired
}

// WithReload sets the function that makes the running nodes match the saved settings, and
// returns the server. Unset (p2p off), a saving call answers restart_required=true.
func (s *Server) WithReload(fn func(context.Context) error) *Server { s.rl.fn = fn; return s }

// Nodes is the running nodes in config order: an immutable slice, one atomic load. Do not
// change it.
func (s *Server) Nodes() []*Node {
	if p := s.nodes.Load(); p != nil {
		return *p
	}
	return nil
}

// Swap makes next the running nodes, in one step. The caller closes a node it took out
// with Drain then Close: a call that found the node before the swap holds it (s.node) and
// Drain waits for it to return.
func (s *Server) Swap(next []*Node) {
	s.nodes.Store(&next)
	if s.phone != nil {
		s.phone.Follow(next) // a network a hot Reload starts gets its phone hub and handler
	}
}

// Reload runs the reload function under the mutex; its failure is FAILED_PRECONDITION
// reload_failed. Without one it does nothing.
func (s *Server) Reload(ctx context.Context) error {
	s.rl.mu.Lock()
	defer s.rl.mu.Unlock()
	return s.reloadLocked(ctx)
}

// Close retires every node the way a reload does: under the reload mutex it sets the
// closed flag (a Reload or Reconfigure after it fails and starts nothing), swaps in an
// empty list, and drains the nodes in parallel, up to max. It returns them for the caller
// to Close. A second Close returns nil.
func (s *Server) Close(max time.Duration) []*Node {
	s.rl.mu.Lock()
	defer s.rl.mu.Unlock()
	if s.rl.closed {
		return nil
	}
	s.rl.closed = true
	nodes := s.Nodes()
	s.Swap(nil)
	var wg sync.WaitGroup
	for _, nd := range nodes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Drain(nd, max)
		}()
	}
	wg.Wait()
	return nodes
}

func errServerClosed() error {
	return protocol.ReasonStatus(codes.FailedPrecondition, ReasonReloadFailed, "p2p: reload: the server is stopped", nil)
}

func (s *Server) reloadLocked(ctx context.Context) error {
	if s.rl.closed {
		return errServerClosed()
	}
	if s.rl.fn == nil {
		return nil
	}
	if err := s.rl.fn(ctx); err != nil {
		return protocol.ReasonStatus(codes.FailedPrecondition, ReasonReloadFailed, "p2p: reload: "+err.Error(), map[string]string{"restart_required": "true"})
	}
	return nil
}

// Reconfigure runs change, which saves settings and names the network it saved, then
// Reload, all under the one mutex, so two calls cannot overwrite each other's settings and
// a reload never reads a half-written file. running is whether that network runs after
// the reload; false means restart_required. A failed Reload leaves the settings saved and
// answers *savedNotReloaded (see reconfigured).
func (s *Server) Reconfigure(ctx context.Context, change func() (id string, err error)) (running bool, err error) {
	s.rl.mu.Lock()
	defer s.rl.mu.Unlock()
	if s.rl.closed {
		return false, errServerClosed()
	}
	id, err := change()
	if err != nil {
		return false, err
	}
	if err := s.reloadLocked(ctx); err != nil {
		return false, &savedNotReloaded{err}
	}
	return s.rl.fn != nil && s.running(id), nil
}

// savedNotReloaded is the error of a Reconfigure whose change was saved and whose Reload
// failed: the saved result is still the caller's to return.
type savedNotReloaded struct{ err error }

func (e *savedNotReloaded) Error() string { return e.err.Error() }
func (e *savedNotReloaded) Unwrap() error { return e.err }

// reconfigured turns the result of Reconfigure into the answer of a call that saved a
// network. A change that was saved but not reloaded is not an error: the caller still
// holds the result (a join's grant key, peer ID and invite ID are not made again, and a
// retry would answer AlreadyExists), so it answers with restart_required and the reload
// error goes to the log.
func reconfigured(op string, running bool, err error) (restartRequired bool, outErr error) {
	var sn *savedNotReloaded
	if errors.As(err, &sn) {
		log.Error().Err(sn.err).Str("op", op).Msg("p2p: the settings were saved but the reload failed; restart_required")
		return true, nil
	}
	if err != nil {
		return false, opError(err)
	}
	return !running, nil
}

// watching registers a stream on nd. ok is false when nd is no longer a running node
// (it was swapped out): the stream must end with node_restarted. gone closes when Drain
// retires nd.
func (s *Server) watching(nd *Node) (gone <-chan struct{}, ok bool) {
	s.rl.wmu.Lock()
	defer s.rl.wmu.Unlock()
	if !slices.Contains(s.Nodes(), nd) {
		return nil, false
	}
	if s.rl.watched == nil {
		s.rl.watched = map[*Node]*watchers{}
	}
	w := s.rl.watched[nd]
	if w == nil {
		w = &watchers{gone: make(chan struct{})}
		s.rl.watched[nd] = w
	}
	return w.gone, true
}

// Drain ends the streams on nd, which Swap took out, and waits up to max for every call
// and stream that holds it (s.node) to return. Then nd may be closed.
func (s *Server) Drain(nd *Node, max time.Duration) {
	s.rl.wmu.Lock()
	w := s.rl.watched[nd]
	delete(s.rl.watched, nd)
	s.rl.wmu.Unlock()
	if w != nil {
		close(w.gone)
	}
	if !nd.inflight.held() {
		return
	}
	t := time.NewTimer(max)
	defer t.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for nd.inflight.held() {
		select {
		case <-t.C:
			return
		case <-poll.C:
		}
	}
}

// nodeRestarted is what a watch stream ends with when its node is replaced or removed.
func nodeRestarted() error {
	return protocol.ReasonStatus(codes.Unavailable, ReasonNodeRestarted, "the network's node restarted; watch again", nil)
}
