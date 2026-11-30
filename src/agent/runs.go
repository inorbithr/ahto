package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
)

// Runs is the run table the service records its runs in (RFC 0024): every Run and Ask is
// a row that moves queued, assigned, running, then finished or failed, with its events.
type Runs struct {
	// Store is the open run table. When it is nil, Down says why, and Run and Ask answer
	// UNAVAILABLE rather than run an agent the table does not record.
	Store *runs.Store
	Down  error
	// Peer is the peer id runs are assigned to: this server.
	Peer string
	// Lease is how long a run is held without a renewal; it is renewed every third of it
	// while the agent runs.
	Lease time.Duration
	// Log hears the table writes that failed while a run went on; nil drops them.
	Log func(runID string, err error)
}

// SetRuns records every run in the run table from now on. Call it before serving.
func (s *Server) SetRuns(r Runs) {
	if r.Lease <= 0 {
		r.Lease = runs.DefaultLease
	}
	s.runs = &r
}

// The kinds of event the service adds to a run's log, beside the state changes and the
// agent's own EventToolCall, EventToolResult and EventUsage (the last one, at the end).
const (
	RunEventPrompt = "prompt" // what the agent was asked
	RunEventAnswer = "answer" // the final answer
	// RunEventLateFinish is how a run ended after it was marked lost: its lease ran out
	// while it still ran (the machine slept, or the clock jumped). Lost is final, so the
	// row stays lost, and this event keeps the outcome.
	RunEventLateFinish = "late_finish"
)

// table is the open run table, or UNAVAILABLE.
func (s *Server) table() (*runs.Store, error) {
	switch {
	case s.runs == nil:
		return nil, status.Error(codes.Unavailable, "this server keeps no run table; ahto serve opens it")
	case s.runs.Store == nil:
		return nil, status.Errorf(codes.Unavailable, "the run table is not open: %v", s.runs.Down)
	}
	return s.runs.Store, nil
}

// recorder writes one run to the run table. A nil recorder writes nothing: the server
// has no run table (a library user or a test).
type recorder struct {
	st    *runs.Store
	cfg   *Runs
	id    string
	model string
}

// begin makes the run's row and assigns it to this peer. With no table it returns nil.
func (s *Server) begin(ctx context.Context, agent string, req task) (*recorder, error) {
	if s.runs == nil {
		return nil, nil
	}
	st, err := s.table()
	if err != nil {
		return nil, err
	}
	ctx = context.WithoutCancel(ctx)
	r, err := st.Create(ctx, runs.New{Agent: agent})
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "run table: %v", err)
	}
	rec := &recorder{st: st, cfg: s.runs, id: r.ID, model: req.GetModel()}
	if _, err := st.Assign(ctx, r.ID, s.runs.Peer, s.runs.Lease); err != nil {
		// No peer will take it later: end the row rather than leave it queued for ever.
		_, ferr := st.Transition(ctx, r.ID, runs.Change{
			From: runs.Queued, To: runs.Failed, ExitCode: runs.NoExitCode, Error: "not assigned: " + err.Error(),
		})
		rec.log(ferr)
		return nil, status.Errorf(codes.Unavailable, "run table: %v", err)
	}
	return rec, nil
}

func (r *recorder) ID() string {
	if r == nil {
		return ""
	}
	return r.id
}

func (r *recorder) log(err error) {
	if err != nil && r.cfg.Log != nil {
		r.cfg.Log(r.id, err)
	}
}

// refused ends a run the agent did not start.
func (r *recorder) refused(err error) {
	if r == nil {
		return
	}
	_, err = r.st.Transition(context.Background(), r.id, runs.Change{
		From: runs.Assigned, To: runs.Failed, Peer: r.cfg.Peer, ExitCode: runs.NoExitCode, Error: err.Error(),
	})
	r.log(err)
}

// follow marks the run running, then passes the agent's events on while it writes the
// ones worth keeping, renews the lease, and ends the row before it closes the channel
// it returns: a caller that has read to the end sees the run final. It reads ch to its
// end even after ctx ends, so the agent is never blocked on a reader that left.
func (r *recorder) follow(ctx context.Context, t Task, agent string, ch <-chan Event) <-chan Event {
	if r == nil {
		return ch
	}
	bg := context.WithoutCancel(ctx)
	peer := r.cfg.Peer
	_, err := r.st.Transition(bg, r.id, runs.Change{
		From: runs.Assigned, To: runs.Running, Peer: peer, Lease: r.cfg.Lease, Reason: started(agent, t),
	})
	r.log(err)
	r.add(bg, RunEventPrompt, t.Prompt)

	stop := make(chan struct{})
	var renew sync.WaitGroup
	renew.Go(func() {
		tick := time.NewTicker(r.cfg.Lease / 3)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				_, err := r.st.Renew(bg, r.id, peer, r.cfg.Lease)
				r.log(err)
			}
		}
	})

	out := make(chan Event, cap(ch))
	go func() {
		defer close(out)
		var (
			usage   *Usage
			errText string
			answer  string
			code    *int
		)
		for e := range ch {
			switch e.Kind {
			case EventToolCall:
				if e.Tool != nil {
					r.add(bg, EventToolCall, strings.TrimSpace(e.Tool.Name+" "+string(e.Tool.Input)))
				}
			case EventToolResult:
				if e.Tool != nil {
					text := e.Tool.Name + ": " + e.Tool.Output
					if e.Tool.IsError {
						text = e.Tool.Name + " failed: " + e.Tool.Output
					}
					r.add(bg, EventToolResult, text)
				}
			case EventUsage:
				usage = e.Usage
			case EventError:
				errText = e.Text
			case EventDone:
				answer, code = e.Text, e.ExitCode
			}
			select {
			case out <- e:
			case <-ctx.Done():
			}
		}
		close(stop)
		renew.Wait()
		if usage != nil {
			r.add(bg, EventUsage, usageText(usage))
		}
		if answer != "" {
			r.add(bg, RunEventAnswer, answer)
		}
		c := runs.Change{From: runs.Running, To: runs.Finished, Peer: peer}
		switch {
		case errText != "":
			c.To, c.Error, c.ExitCode = runs.Failed, errText, runs.NoExitCode
			if code != nil {
				c.ExitCode = *code
			}
		case code != nil:
			c.ExitCode = *code
		}
		_, err := r.st.Transition(bg, r.id, c)
		var refused *runs.TransitionError
		if errors.As(err, &refused) && refused.From == runs.Lost {
			r.add(bg, RunEventLateFinish, lateFinish(c))
			return
		}
		r.log(err)
	}()
	return out
}

// lateFinish is the text of a RunEventLateFinish: the end the run would have moved to.
func lateFinish(c runs.Change) string {
	s := fmt.Sprintf("%s after it was marked lost", c.To)
	if c.ExitCode != runs.NoExitCode {
		s += fmt.Sprintf(", exit %d", c.ExitCode)
	}
	if c.Error != "" {
		s += ": " + c.Error
	}
	return s
}

func (r *recorder) add(ctx context.Context, kind, text string) {
	_, err := r.st.AddEvent(ctx, r.id, kind, text)
	r.log(err)
}

// started is the text of the event that marks a run running.
func started(agent string, t Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "agent %s", agent)
	if t.Model != "" {
		fmt.Fprintf(&b, ", model %s", t.Model)
	}
	if t.Dir != "" {
		fmt.Fprintf(&b, ", dir %s", t.Dir)
	}
	if t.MaxTurns > 0 {
		fmt.Fprintf(&b, ", max_turns %d", t.MaxTurns)
	}
	return b.String()
}

func usageText(u *Usage) string {
	s := fmt.Sprintf("input %d, output %d, cached %d tokens; %d turns", u.InputTokens, u.OutputTokens, u.CachedTokens, u.Turns)
	if u.CostUSD > 0 {
		s += fmt.Sprintf("; $%.4f", u.CostUSD)
	}
	return s
}

// The page sizes of ListRuns.
const (
	DefaultRunPage = 50
	MaxRunPage     = 200
)

func (s *Server) ListRuns(ctx context.Context, req *agentv1.ListRunsRequest) (*agentv1.ListRunsResponse, error) {
	if err := s.refuse(); err != nil {
		return nil, err
	}
	st, err := s.table()
	if err != nil {
		return nil, err
	}
	f := runs.Filter{Agent: req.GetAgent(), Newest: true, After: req.GetPageToken(), Limit: int(req.GetPageSize())}
	if f.Limit <= 0 {
		f.Limit = DefaultRunPage
	}
	f.Limit = min(f.Limit, MaxRunPage)
	for _, v := range req.GetStates() {
		state := runs.State(v)
		if !state.Valid() {
			return nil, status.Errorf(codes.InvalidArgument, "state %q is not one of %v", v, runs.States)
		}
		f.States = append(f.States, state)
	}
	// One more than the page tells whether there is a next one.
	f.Limit++
	list, err := st.List(ctx, f)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	resp := &agentv1.ListRunsResponse{}
	if len(list) == f.Limit {
		list = list[:len(list)-1]
		resp.NextPageToken = list[len(list)-1].ID
	}
	for _, r := range list {
		resp.Runs = append(resp.Runs, runPB(r))
	}
	return resp, nil
}

func (s *Server) GetRun(ctx context.Context, req *agentv1.GetRunRequest) (*agentv1.GetRunResponse, error) {
	if err := s.refuse(); err != nil {
		return nil, err
	}
	st, err := s.table()
	if err != nil {
		return nil, err
	}
	r, err := st.Get(ctx, req.GetId())
	if err != nil {
		return nil, runErr(req.GetId(), err)
	}
	return &agentv1.GetRunResponse{Run: runPB(r)}, nil
}

func (s *Server) ListRunEvents(ctx context.Context, req *agentv1.ListRunEventsRequest) (*agentv1.ListRunEventsResponse, error) {
	if err := s.refuse(); err != nil {
		return nil, err
	}
	st, err := s.table()
	if err != nil {
		return nil, err
	}
	if req.GetAfterSeq() < 0 || req.GetLimit() < 0 {
		return nil, status.Error(codes.InvalidArgument, "after_seq and limit are not negative")
	}
	evs, err := st.Events(ctx, req.GetId(), req.GetAfterSeq(), int(req.GetLimit()))
	if err != nil {
		return nil, runErr(req.GetId(), err)
	}
	resp := &agentv1.ListRunEventsResponse{}
	for _, e := range evs {
		resp.Events = append(resp.Events, &agentv1.RunEvent{
			RunId: e.RunID, Seq: e.Seq, Time: timestamppb.New(e.At), Kind: e.Kind,
			From: string(e.From), To: string(e.To), Peer: e.Peer, Text: e.Text,
		})
	}
	return resp, nil
}

func runErr(id string, err error) error {
	if errors.Is(err, runs.ErrNotFound) {
		return status.Errorf(codes.NotFound, "no run %q", id)
	}
	return status.Error(codes.Internal, err.Error())
}

func runPB(r runs.Run) *agentv1.Run {
	out := &agentv1.Run{
		Id: r.ID, Agent: r.Agent, Peer: r.Peer, State: string(r.State), Error: r.Error, Seq: r.Seq,
		TaskId: r.TaskID, BaseCommit: r.BaseCommit,
		CreatedAt: protocol.Stamp(r.CreatedAt), QueuedAt: protocol.Stamp(r.QueuedAt), AssignedAt: protocol.Stamp(r.AssignedAt),
		StartedAt: protocol.Stamp(r.StartedAt), EndedAt: protocol.Stamp(r.EndedAt), LeaseUntil: protocol.Stamp(r.LeaseUntil),
	}
	if r.ExitCode != nil {
		c := int32(*r.ExitCode)
		out.ExitCode = &c
	}
	return out
}
