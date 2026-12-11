package runs

import (
	"errors"
	"fmt"
)

// State is where a run is.
type State string

// The states of a run. Finished, Failed, Lost and Cancelled are final.
const (
	Queued   State = "queued"   // waiting for a peer
	Assigned State = "assigned" // handed to a peer, which has not started it
	Running  State = "running"  // the peer runs it
	Finished State = "finished" // it ended well
	Failed   State = "failed"   // it ended with an error
	Lost     State = "lost"     // its lease ran out, or its peer no longer runs it
	// Cancelled is a run stopped on request (agent.CancelRun). It keeps what the run had:
	// the answer so far and the partial patch.
	Cancelled State = "cancelled"
)

// States are every state, in the order a run moves through them.
var States = []State{Queued, Assigned, Running, Finished, Failed, Lost, Cancelled}

// transitions is the one table of the moves a run may make. Every other move is
// refused, and nothing leaves a final state.
var transitions = []struct{ From, To State }{
	{Queued, Assigned},  // a peer takes it
	{Queued, Failed},    // it could not be assigned
	{Assigned, Queued},  // the peer refuses it
	{Assigned, Running}, // the peer starts it
	{Assigned, Lost},    // the lease ran out before it started
	{Assigned, Failed},  // the peer could not start it
	{Running, Finished}, // it ended well
	{Running, Failed},   // it ended with an error
	{Running, Lost},     // the lease ran out, or the peer does not run it
	// A stop on request ends a run wherever it is before it ends by itself.
	{Queued, Cancelled},
	{Assigned, Cancelled},
	{Running, Cancelled},
}

// Allowed says whether a run may move from one state to another.
func Allowed(from, to State) bool {
	for _, t := range transitions {
		if t.From == from && t.To == to {
			return true
		}
	}
	return false
}

// Final says whether s is a state a run never leaves.
func (s State) Final() bool { return s == Finished || s == Failed || s == Lost || s == Cancelled }

// Live says whether s holds a lease: assigned or running.
func (s State) Live() bool { return s == Assigned || s == Running }

// Valid says whether s is one of States.
func (s State) Valid() bool {
	for _, v := range States {
		if s == v {
			return true
		}
	}
	return false
}

// ErrNotFound is a run id the store does not have.
var ErrNotFound = errors.New("runs: no such run")

// ErrRefused matches every *TransitionError with errors.Is.
var ErrRefused = errors.New("runs: transition refused")

// TransitionError is a refused transition, or a refused lease renewal (then To is
// From). The row is unchanged.
type TransitionError struct {
	ID string
	// From is the state the row is in; To the state asked for.
	From, To State
	// Reason says why: the table does not allow the move, the row is not in the state
	// the caller expected (another writer moved it first), or another peer holds it.
	Reason string
}

func (e *TransitionError) Error() string {
	if e.From == e.To {
		return fmt.Sprintf("runs: run %s (%s): %s", e.ID, e.From, e.Reason)
	}
	return fmt.Sprintf("runs: run %s: no move from %s to %s: %s", e.ID, e.From, e.To, e.Reason)
}

// Is makes errors.Is(err, ErrRefused) true.
func (e *TransitionError) Is(target error) bool { return target == ErrRefused }

// The reasons of a TransitionError.
const (
	ReasonNotAllowed = "the transition table does not allow it"
	ReasonStale      = "the run is not in the expected state"
	ReasonOtherPeer  = "the run is assigned to another peer"
	ReasonExpired    = "the lease has expired"
	ReasonNoLease    = "the run holds no lease"
)
