package agent

import (
	"context"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
)

// ReasonDispatchNotFound is the ErrorInfo reason of CancelDispatch for a run this peer does
// not hold for that caller: it ended already, or another person dispatched it.
const ReasonDispatchNotFound = "dispatch_not_found"

// RunEventCancel is the run-table event of a CancelRun request. It is a log row, not a
// state: the run stays running until the stop is done, then moves to cancelled.
const RunEventCancel = "cancel"

// cancelBound is how long CancelRun waits for the peer to take a cancel before it closes
// the call to the peer instead, which stops the run there without a patch (RFC 0030, C).
var cancelBound = 15 * time.Second

// liveRun is a run this gateway holds the row of while its call or its detached context
// lives: the handle CancelRun stops it by. Every run is in the registry, kept or not.
type liveRun struct {
	id     string
	person string
	// cancel ends the run's own context: a local agent stops, and for a run on a peer the
	// call to the peer closes, which stops the run there and destroys its sandbox.
	cancel context.CancelFunc

	mu sync.Mutex
	// taken is that a cancel was asked for; the row then ends cancelled. settled is that the
	// run's recorder has read it for good (settle): from then on stop does not take the
	// cancel back, so what the recorder read is what the row ends as. Both change only under mu.
	taken, settled bool
	note           string
	// peerStop asks the peer to stop the run and send its partial patch; nil for a local run.
	peerStop func(ctx context.Context) error
}

// settle reads whether a cancel was asked for and makes that final: a stop that learns
// later that the peer ended the run first (dispatch_not_found) can no longer take the
// cancel back, so a run is never recorded cancelled in one place and finished in another.
// The recorder calls it once the run's end is under way, before it picks the state.
func (l *liveRun) settle() bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.settled = true
	return l.taken
}

// request takes the cancel: true for the first caller only, so a second request while the
// stop is under way stops nothing twice.
func (l *liveRun) request() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.settled && !l.taken {
		return false // the run's end was settled as not cancelled: too late, it ends by itself
	}
	first := !l.taken
	l.taken = true
	return first
}

// setPeerStop is how a run on a peer is stopped there, set once the peer took it.
func (l *liveRun) setPeerStop(f func(ctx context.Context) error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.peerStop = f
}

// noteText is what the cancel lost, "" when it lost nothing.
func (l *liveRun) noteText() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.note
}

// stop stops the run: a local one by ending its context, one on a peer through the peer, so
// the peer sends the partial patch before it destroys the sandbox. A peer that does not
// answer within bound is cut off: ending the context closes the call, which stops the run
// there as it always did, and the row ends cancelled with a note that the patch was lost. A
// peer that no longer holds the run says it ended first: the cancel is taken back.
func (l *liveRun) stop(bound time.Duration) {
	l.mu.Lock()
	ps := l.peerStop
	l.mu.Unlock()
	if ps != nil {
		ctx, cancel := context.WithTimeout(context.Background(), bound)
		defer cancel()
		err := ps(ctx)
		if err == nil {
			return
		}
		if protocol.Reason(err) == ReasonDispatchNotFound {
			// The run ended first: the cancel is taken back, unless the recorder already
			// settled the row as cancelled (then the cancel came while the run was ending).
			l.mu.Lock()
			if !l.settled {
				l.taken = false
			}
			l.mu.Unlock()
			return
		}
		l.mu.Lock()
		l.note = "the partial patch was not kept: the peer did not answer the cancel (" + Printable(status.Convert(err).Message()) + ")"
		l.mu.Unlock()
	}
	l.cancel()
}

// activeRuns is the live runs of this gateway by run id.
type activeRuns struct {
	mu   sync.Mutex
	byID map[string]*liveRun
}

func (a *activeRuns) add(l *liveRun) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.byID == nil {
		a.byID = map[string]*liveRun{}
	}
	a.byID[l.id] = l
}

func (a *activeRuns) get(id string) *liveRun {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.byID[id]
}

func (a *activeRuns) remove(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.byID, id)
}

// CancelRun stops a run and ends it cancelled, keeping its answer so far and, for a run on
// a peer, its partial patch (RFC 0030, C). It answers at once: stopping is true while the
// stop is under way. Rights are those of GetRun.
func (s *Server) CancelRun(ctx context.Context, req *agentv1.CancelRunRequest) (*agentv1.CancelRunResponse, error) {
	if err := s.Refuse(ctx); err != nil {
		return nil, err
	}
	own, err := s.ownerOnly(ctx)
	if err != nil {
		return nil, err
	}
	st, err := s.table()
	if err != nil {
		return nil, err
	}
	id := req.GetId()
	r, err := st.Get(ctx, id)
	if err != nil {
		return nil, runErr(id, err)
	}
	if err := readable(own, id, r); err != nil {
		return nil, err
	}
	if r.State.Final() {
		return &agentv1.CancelRunResponse{Run: s.runPB(r)}, nil
	}
	l := s.active.get(id)
	if l == nil {
		// The run may have ended between the read above and the lookup (its end writes the
		// row, then leaves the registry): read the row again, and answer a final one as
		// the first read would have.
		if r, err = st.Get(ctx, id); err != nil {
			return nil, runErr(id, err)
		}
		if r.State.Final() {
			return &agentv1.CancelRunResponse{Run: s.runPB(r)}, nil
		}
		// Not final and not run by this gateway: its row is marked lost when its lease runs out.
		return nil, runErr(id, runs.ErrNotFound)
	}
	if l.request() {
		bg := context.WithoutCancel(ctx)
		who := cmpPerson(protocol.FromGateway(ctx, protocol.MDPerson))
		if _, err := st.AddEvent(bg, id, RunEventCancel, "cancel asked by "+who); err != nil && s.runs.Log != nil {
			s.runs.Log(id, err)
		}
		l.stop(cancelBound)
	}
	if r, err = st.Get(ctx, id); err != nil {
		return nil, runErr(id, err)
	}
	return &agentv1.CancelRunResponse{Run: s.runPB(r), Stopping: !r.State.Final()}, nil
}

func cmpPerson(p string) string {
	if p == "" {
		return "the local caller"
	}
	return p
}

// CancelDispatch is the peer's side of CancelRun: it stops the dispatched run this peer
// holds for the caller (found by the caller's person and run id), which sends its partial
// patch, a cancelled event and done on its Dispatch stream.
func (s *Server) CancelDispatch(ctx context.Context, req *agentv1.CancelDispatchRequest) (*agentv1.CancelDispatchResponse, error) {
	if s.public.Load() {
		return nil, status.Error(codes.PermissionDenied, "this gateway is public and runs no agents")
	}
	person := protocol.FromGateway(ctx, protocol.MDPerson)
	if person == "" {
		return nil, status.Error(codes.PermissionDenied, "CancelDispatch needs a signed-in admin of the network; turn identity on")
	}
	if !s.stopDispatch(person, req.GetCallerRunId(), req.GetRunId()) {
		return nil, protocol.ReasonStatus(codes.NotFound, ReasonDispatchNotFound, "this peer holds no live run for that caller and run", nil)
	}
	return &agentv1.CancelDispatchResponse{}, nil
}
