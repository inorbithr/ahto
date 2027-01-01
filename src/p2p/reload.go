package p2p

import (
	"context"
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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

// CanReload reports whether Reload does anything here.
func (s *Server) CanReload() bool { return s.rl.fn != nil }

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
		meta := map[string]string{"restart_required": "true"}
		var se *StartError
		if errors.As(err, &se) {
			meta[metaFailed] = se.Network
		}
		return protocol.ReasonStatus(codes.FailedPrecondition, ReasonReloadFailed, "p2p: reload: "+err.Error(), meta)
	}
	return nil
}

// Reconfigure runs change, which saves settings and names the network it saved, then
// Reload, all under the one mutex, so two calls cannot overwrite each other's settings and
// a reload never reads a half-written file. running is whether that network runs after
// the reload; false means restart_required. A change that does not start is undone (Ops.Begin)
// and answers network_not_started: saved, it would end the gateway at its next start. One that
// cannot be undone answers *savedNotReloaded (see reconfigured).
func (s *Server) Reconfigure(ctx context.Context, change func() (id string, err error)) (running bool, err error) {
	s.rl.mu.Lock()
	defer s.rl.mu.Unlock()
	if s.rl.closed {
		return false, errServerClosed()
	}
	undo := s.begin()
	id, err := change()
	if err != nil {
		return false, err
	}
	if err := s.reloadLocked(ctx); err != nil {
		return false, s.undone(ctx, id, err, undo)
	}
	return s.rl.fn != nil && s.running(id), nil
}

// metaFailed is the metadata key of the network that did not start, in reload_failed and
// network_not_started.
const metaFailed = "failed_network"

// StartError is a network that did not start, and why.
type StartError struct {
	Network string
	Err     error
}

func (e *StartError) Error() string {
	return "network " + e.Network + " did not start: " + e.Err.Error()
}
func (e *StartError) Unwrap() error { return e.Err }

// NotStarted is the answer of a call whose change was undone because the networks did not
// start with it; err is Reload's, more is metadata beside the network that failed.
func NotStarted(what string, err error, more map[string]string) error {
	meta := map[string]string{}
	maps.Copy(meta, more)
	if f := protocol.Meta(err, metaFailed); f != "" {
		meta[metaFailed] = f
	}
	return protocol.ReasonStatus(codes.FailedPrecondition, ReasonNotStarted, what+strings.TrimPrefix(status.Convert(err).Message(), "p2p: reload: "), meta)
}

// begin is Ops.Begin, or an undo that says there is none. Under rl.mu.
func (s *Server) begin() Undo {
	if s.ops.Begin == nil {
		return func(string, func() error) error { return errors.New("this gateway cannot undo a saved change") }
	}
	return s.ops.Begin()
}

// undone runs undo for network id after its change failed with err, and returns the answer. The
// networks are loaded again from the settings put back: a change that reached some of them (a
// moved announce restarts another network) must not stay in part. Under rl.mu.
func (s *Server) undone(ctx context.Context, id string, err error, undo Undo) error {
	if uerr := undo(id, func() error { return s.reloadLocked(ctx) }); uerr != nil {
		log.Error().Err(uerr).Str("network", id).Msg("p2p: a change that did not start could not be undone; the next start may fail on it")
		return &savedNotReloaded{err}
	}
	return NotStarted("p2p: nothing was changed for network "+id+": ", err, map[string]string{"network": id})
}

// savedNotReloaded is the error of a Reconfigure whose change was saved, whose Reload
// failed and which could not be undone: the saved result is still the caller's to return.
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
