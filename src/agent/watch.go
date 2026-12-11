package agent

import (
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
)

// The pace of WatchRun: a read of the table at least every watchPoll (a floor under the
// wake-up the recorder's write gives), and a recheck of the caller's rights every
// watchBeat. Variables so a test shortens them.
var (
	watchPoll = time.Second
	watchBeat = 15 * time.Second
)

// WatchRun streams the events of a run from the run table: those after after_seq, then
// each new one, until the run is final and its last event is sent (RFC 0030). The table
// is what is read, never the wake-up, so no event is skipped; a client that passes the
// last seq it has gets every later one. Rows are cut to 8 KiB and say so (truncated,
// full_bytes): a reattach may see cut text where the first connection saw it whole.
func (s *Server) WatchRun(req *agentv1.WatchRunRequest, stream grpc.ServerStreamingServer[agentv1.WatchRunResponse]) error {
	ctx := stream.Context()
	if err := s.Refuse(ctx); err != nil {
		return err
	}
	if req.GetAfterSeq() < 0 {
		return protocol.ReasonStatus(codes.InvalidArgument, ReasonAfterSeqNegative, "after_seq is not negative", nil)
	}
	st, err := s.table()
	if err != nil {
		return err
	}
	id := req.GetId()
	// The same rights as GetRun, read again at each beat: a person whose standing was
	// taken back stops receiving rows.
	check := func() (runs.Run, error) {
		own, err := s.ownerOnly(ctx)
		if err != nil {
			return runs.Run{}, err
		}
		r, err := st.Get(ctx, id)
		if err != nil {
			return r, runErr(id, err)
		}
		return r, readable(own, id, r)
	}
	if _, err := check(); err != nil {
		return err
	}
	poll, beat := time.NewTicker(watchPoll), time.NewTicker(watchBeat)
	defer poll.Stop()
	defer beat.Stop()
	after := req.GetAfterSeq()
	for {
		changed := st.Changed() // taken before the read, so a write after it wakes the next turn
		// The state is read before the events: a run seen final here has every event of
		// its end in the read below.
		r, err := st.Get(ctx, id)
		if err != nil {
			return runErr(id, err)
		}
		evs, err := st.Events(ctx, id, after, runs.MaxEvents)
		if err != nil {
			return runErr(id, err)
		}
		for _, e := range evs {
			if err := stream.Send(&agentv1.WatchRunResponse{Event: rowEventPB(e), RunId: id, Seq: e.Seq}); err != nil {
				return err
			}
			after = e.Seq
		}
		if len(evs) == runs.MaxEvents {
			continue
		}
		if r.State.Final() {
			return nil
		}
		for waiting := true; waiting; {
			select {
			case <-changed:
				waiting = false
			case <-poll.C:
				waiting = false
			case <-beat.C:
				if _, err := check(); err != nil {
					return err
				}
			case <-ctx.Done():
				return nil
			}
		}
	}
}

// rowEventPB is a row of the run table as the event a watcher gets: the row's kind and
// text (a state row's state and peer), and whether the text was cut.
func rowEventPB(e runs.Event) *agentv1.Event {
	out := &agentv1.Event{Kind: e.Kind, Text: e.Text, Time: timestamppb.New(e.At), Truncated: e.Truncated, FullBytes: e.FullBytes}
	if e.Kind == runs.KindState {
		out.State = &agentv1.State{State: string(e.To), Peer: e.Peer}
	}
	return out
}
