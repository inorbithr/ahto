package p2p

import (
	"context"
	"slices"
	"sync"
	"time"

	"google.golang.org/grpc/codes"

	"github.com/inorbithr/ahto/src/protocol"
)

// The ErrorInfo reasons of a reload (RFC 0051 section 7), domain protocol.ErrorDomain.
const (
	// ReasonReloadFailed: the settings are saved, the running nodes are unchanged and
	// restart_required is true.
	ReasonReloadFailed = "reload_failed"
	// ReasonNodeRestarted ends a WatchPeers stream whose network's node was replaced or
	// removed (UNAVAILABLE); the client watches again.
	ReasonNodeRestarted = "node_restarted"
)

// DrainTimeout is how long Drain waits for the streams on a node it retires.
const DrainTimeout = 5 * time.Second

// reloader is what a reload shares: one mutex for Reload and the settings save of the
// calls that start a network, and the open streams per node.
type reloader struct {
	mu sync.Mutex // Reload, and read-change-write-Reload of a saving call
	fn func(context.Context) error

	wmu     sync.Mutex // watchers; taken at a stream's start and end only
	watched map[*Node]*watchers
}

// watchers are the streams open on one node.
type watchers struct {
	gone chan struct{} // closed when the node is retired
	wg   sync.WaitGroup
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
// with Drain then Close: a reader that loaded the old slice may still hold it.
func (s *Server) Swap(next []*Node) { s.nodes.Store(&next) }

// Reload runs the reload function under the mutex; its failure is FAILED_PRECONDITION
// reload_failed. Without one it does nothing.
func (s *Server) Reload(ctx context.Context) error {
	s.rl.mu.Lock()
	defer s.rl.mu.Unlock()
	return s.reloadLocked(ctx)
}

func (s *Server) reloadLocked(ctx context.Context) error {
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
// answers reload_failed.
func (s *Server) Reconfigure(ctx context.Context, change func() (id string, err error)) (running bool, err error) {
	s.rl.mu.Lock()
	defer s.rl.mu.Unlock()
	id, err := change()
	if err != nil {
		return false, err
	}
	if err := s.reloadLocked(ctx); err != nil {
		return false, err
	}
	return s.rl.fn != nil && s.running(id), nil
}

// watching registers a stream on nd. ok is false when nd is no longer a running node
// (it was swapped out): the stream must end with node_restarted. gone closes when Drain
// retires nd.
func (s *Server) watching(nd *Node) (gone <-chan struct{}, release func(), ok bool) {
	s.rl.wmu.Lock()
	defer s.rl.wmu.Unlock()
	if !slices.Contains(s.Nodes(), nd) {
		return nil, nil, false
	}
	if s.rl.watched == nil {
		s.rl.watched = map[*Node]*watchers{}
	}
	w := s.rl.watched[nd]
	if w == nil {
		w = &watchers{gone: make(chan struct{})}
		s.rl.watched[nd] = w
	}
	w.wg.Add(1)
	return w.gone, w.wg.Done, true
}

// Drain ends the streams on nd, which Swap took out, and waits up to max for them to
// return. Then nd may be closed.
func (s *Server) Drain(nd *Node, max time.Duration) {
	s.rl.wmu.Lock()
	w := s.rl.watched[nd]
	delete(s.rl.watched, nd)
	s.rl.wmu.Unlock()
	if w == nil {
		return
	}
	close(w.gone)
	done := make(chan struct{})
	go func() { w.wg.Wait(); close(done) }()
	t := time.NewTimer(max)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	}
}

// nodeRestarted is what a watch stream ends with when its node is replaced or removed.
func nodeRestarted() error {
	return protocol.ReasonStatus(codes.Unavailable, ReasonNodeRestarted, "the network's node restarted; watch again", nil)
}
