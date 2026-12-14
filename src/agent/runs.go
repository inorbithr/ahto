package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	agentv1 "github.com/inorbithr/ahto/sdk/go/ahto/agent/v1"
	"github.com/inorbithr/ahto/src/internal/paging"
	"github.com/inorbithr/ahto/src/internal/tick"
	"github.com/inorbithr/ahto/src/internal/words"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/runs"
	"github.com/inorbithr/ahto/src/workspace"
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
	// Keep is runs.keep, how long a run stays in the table: kept_until reads it. 0 is
	// runs.DefaultKeep.
	Keep time.Duration
	// MaxDiff is the most bytes of one run's diff the table keeps, DiffBudget the most of
	// all diffs, MaxAnswer the most of a final answer its row keeps (runs.max_diff_mib,
	// runs.diff_budget_mib, runs.max_answer_kib); 0 keeps none of it.
	MaxDiff, DiffBudget int64
	MaxAnswer           int
}

// RunsFrom is Runs for a table opened with s, the peer id and the log of the node.
func RunsFrom(st *runs.Store, s runs.Settings, peer string, log func(runID string, err error)) Runs {
	return Runs{
		Store: st, Peer: peer, Lease: s.Lease, Log: log, Keep: s.Keep,
		MaxDiff: int64(s.MaxDiffMiB) << 20, DiffBudget: int64(s.DiffBudgetMiB) << 20, MaxAnswer: s.MaxAnswerKiB << 10,
	}
}

// SetRuns records every run in the run table from now on. Call it before serving.
func (s *Server) SetRuns(r Runs) {
	if r.Lease <= 0 {
		r.Lease = runs.DefaultLease
	}
	s.runs = &r
}

// The kinds of event the service adds to a run's log, beside the state changes and the
// agent's own EventText, EventToolCall, EventToolResult, EventUsage, EventError and
// EventPatch (after the answer).
const (
	RunEventPrompt = "prompt" // what the agent was asked
	RunEventAnswer = "answer" // the final answer
	// RunEventDispatched names who dispatched a run here (RFC 0030): the caller's person
	// and the run's id in the caller's run table.
	RunEventDispatched = "dispatched"
	// RunEventLateFinish is how a run ended after it was marked lost or cancelled: its
	// lease ran out while it still ran (the machine slept, or the clock jumped), or the stop
	// was recorded first. Both are final, so the row stays as it is, and this event keeps
	// the outcome.
	RunEventLateFinish = "late_finish"
	// RunEventRefusedPaths lists the paths a run's patch changed outside the edit paths
	// the run declared (Task.EditPaths); the patch event still carries every file.
	RunEventRefusedPaths = "refused_paths"
)

// peer is the peer id this server's runs are assigned to; "" with no run table.
func (s *Server) peer() string {
	if s.runs == nil {
		return ""
	}
	return s.runs.Peer
}

// table is the open run table, or UNAVAILABLE.
func (s *Server) table() (*runs.Store, error) {
	switch {
	case s.runs == nil:
		return nil, protocol.ReasonStatus(codes.Unavailable, ReasonNoRunTable, "this server keeps no run table; ahto serve opens it", nil)
	case s.runs.Store == nil:
		return nil, protocol.ReasonStatus(codes.Unavailable, ReasonNoRunTable, fmt.Sprintf("the run table is not open: %v", s.runs.Down), nil)
	}
	return s.runs.Store, nil
}

// recorder writes one run to the run table. A nil recorder writes nothing: the server
// has no run table (a library user or a test).
type recorder struct {
	st  *runs.Store
	cfg *Runs
	id  string
	// peer holds the run: this server, or the peer a dispatched run went to.
	peer string
	// held, when set, says whether peer still holds the run: the lease is renewed only
	// while it does, and a run it stopped holding is not ended here, so the table marks
	// it lost once its lease runs out (runs.Store.ExpireEvery).
	held func() bool
	// model is set when the run's model is learned after begin (a dispatched run); the
	// move to running records it.
	model string
	// reader is the caller's context, which decides whether follow still sends it events;
	// nil sends to whoever reads. onEnd runs once the row ended, before the channel closes.
	reader context.Context
	onEnd  func()
	// life, when not 0, is how long follow waits for the agent's channel to close.
	life time.Duration
	// noDiff keeps the run's diff out of the table: a peer's own row of a dispatched run
	// holds none, the caller's row does.
	noDiff bool
	// live is the run's entry in the registry CancelRun reads (hold); nil for a run no one
	// can cancel here (a dispatched run's row on its peer).
	live   *liveRun
	person string
	active *activeRuns
}

// hold ties the recorder to the caller it serves (h from start).
func (r *recorder) hold(h *hold) {
	if r != nil && h != nil {
		r.reader, r.onEnd, r.life = h.reader, h.release, h.life
		if h.cancel != nil {
			r.live = &liveRun{id: r.id, person: r.person, cancel: h.cancel}
			h.live = r.live
			r.active.add(r.live)
		}
	}
}

// The reasons of a run refused for the task or the parent run it names (RFC 0056).
const (
	ReasonTaskNotFound       = "task_not_found"
	ReasonParentRunNotFound  = "parent_run_not_found"
	ReasonParentRunOtherTask = "parent_run_other_task"
	maxRunLabel              = 128
)

// label is the part of a new run's row a request carries: its task, parent run and the
// plain labels of the run record. With agents.task_runs off it is empty, so a request
// that names a task runs as before. It checks nothing: the caller's own tie does.
func (s *Server) label(req task) runs.New {
	if !s.reg.TaskRuns() {
		return runs.New{}
	}
	return runs.New{TaskID: req.GetTaskId(), ParentRunID: req.GetParentRunId(), Harness: req.GetHarness(), Host: req.GetHost()}
}

// tie is label after the checks a run started here needs: the task is one of this node's
// that the caller may write (else it is as missing as an unknown one, so no answer tells
// that it exists), the parent run is one the caller may read and on the same task (a parent with no task_id given
// hands its task to the child), and the labels are short. A refusal names its reason.
func (s *Server) tie(ctx context.Context, req task) (runs.New, error) {
	n := s.label(req)
	if n == (runs.New{}) {
		return n, nil
	}
	if len(n.Harness) > maxRunLabel || len(n.Host) > maxRunLabel {
		return n, status.Errorf(codes.InvalidArgument, "harness and host are at most %d bytes each", maxRunLabel)
	}
	if n.ParentRunID != "" && s.runs != nil {
		st, err := s.table()
		if err != nil {
			return n, err
		}
		own, err := s.ownerOnly(ctx)
		if err != nil {
			return n, err
		}
		p, err := st.Get(ctx, n.ParentRunID)
		if err == nil && readable(own, n.ParentRunID, p) != nil {
			err = runs.ErrNotFound // a run the caller may not read is as missing as one that is not there
		}
		switch {
		case errors.Is(err, runs.ErrNotFound):
			return n, protocol.ReasonStatus(codes.NotFound, ReasonParentRunNotFound, "parent_run_id "+n.ParentRunID+" is not a run of this server", nil)
		case err != nil:
			return n, status.Errorf(codes.Unavailable, "run table: %v", err)
		case n.TaskID == "":
			n.TaskID = p.TaskID
		case p.TaskID != n.TaskID:
			return n, protocol.ReasonStatus(codes.InvalidArgument, ReasonParentRunOtherTask, "parent run "+n.ParentRunID+" serves another task; a child run serves its parent's task", nil)
		}
	}
	if n.TaskID == "" {
		return n, nil
	}
	if s.hasTask == nil {
		return n, status.Error(codes.FailedPrecondition, "task_id needs the task store, which this server does not have open")
	}
	ok, err := s.hasTask(ctx, n.TaskID)
	switch {
	case err != nil:
		return n, status.Errorf(codes.Unavailable, "task store: %v", err)
	case !ok:
		return n, protocol.ReasonStatus(codes.NotFound, ReasonTaskNotFound, "task_id "+n.TaskID+" is not a task here; create the task first", nil)
	}
	return n, nil
}

// begin makes the run's row and assigns it to peer. With no table it returns nil.
func (s *Server) begin(ctx context.Context, n runs.New, peer, model string) (*recorder, error) {
	if s.runs == nil {
		return nil, nil
	}
	st, err := s.table()
	if err != nil {
		return nil, err
	}
	ctx = context.WithoutCancel(ctx)
	n.Model, n.StartedBy = model, protocol.FromGateway(ctx, protocol.MDPerson)
	r, err := st.Create(ctx, n)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "run table: %v", err)
	}
	rec := &recorder{st: st, cfg: s.runs, id: r.ID, peer: peer, person: n.StartedBy, active: &s.active}
	if _, err := st.Assign(ctx, r.ID, peer, s.runs.Lease); err != nil {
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
		From: runs.Assigned, To: r.endedBy(), Peer: r.peer, ExitCode: runs.NoExitCode, Error: err.Error(),
	})
	r.log(err)
}

// endedBy is the state a run that never started ends in: cancelled when a cancel was asked
// for, else failed.
func (r *recorder) endedBy() runs.State {
	if r.live.settle() {
		return runs.Cancelled
	}
	return runs.Failed
}

// declined ends a run the peer it was assigned to refused: the refusal puts it back in
// the queue with the peer's reason, and as no other peer takes it, it fails there.
func (r *recorder) declined(err error) {
	if r == nil {
		return
	}
	bg := context.Background()
	_, rerr := r.st.Refuse(bg, r.id, r.peer, err.Error())
	r.log(rerr)
	_, ferr := r.st.Transition(bg, r.id, runs.Change{
		From: runs.Queued, To: r.endedBy(), ExitCode: runs.NoExitCode, Error: err.Error(),
	})
	r.log(ferr)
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
	reader := cmp.Or(r.reader, ctx)
	peer := r.peer
	_, err := r.st.Transition(bg, r.id, runs.Change{
		From: runs.Assigned, To: runs.Running, Peer: peer, Lease: r.cfg.Lease, Model: r.model, Reason: started(agent, t),
	})
	r.log(err)
	r.add(bg, RunEventPrompt, t.Prompt)

	stop := make(chan struct{})
	var renew sync.WaitGroup
	renew.Go(func() {
		tick.Until(context.Background(), r.cfg.Lease/3, stop, func(context.Context) bool {
			if r.held == nil || r.held() {
				_, err := r.st.Renew(bg, r.id, peer, r.cfg.Lease)
				r.log(err)
			}
			return true
		})
	})

	out := make(chan Event, cap(ch))
	go func() {
		defer close(out)
		defer func() {
			if r.onEnd != nil {
				r.onEnd()
			}
		}()
		var (
			usage   *Usage
			errText string
			answer  string
			code    *int
			patch   *Patch
			tools   runs.Usage // the tool calls, counted from the events as they pass
			// cancelText is why the run was stopped, from the cancelled event the peer or
			// this loop made; cancelSent is whether a client has had that event.
			cancelText string
			cancelSeen bool
		)
		// cancelled says whether the run was stopped on request: CancelRun took it, or the
		// peer ended it with a cancelled event.
		// settle makes the cancel final, so a stop that hears "ended first" later cannot take it
		// back after this run recorded it (liveRun.settle).
		cancelled := func() bool { return r.live.settle() || cancelSeen }
		// sendCancelled lets the client have the cancelled event once, before done.
		sendCancelled := func() {
			if cancelSeen {
				return
			}
			cancelSeen, cancelText = true, cmp.Or(cancelText, "the run was stopped on request")
			select {
			case out <- Event{Kind: EventCancelled, Text: cancelText, Time: time.Now()}:
			case <-reader.Done():
			}
		}
		var expire <-chan time.Time
		if r.life > 0 {
			tm := time.NewTimer(r.life)
			defer tm.Stop()
			expire = tm.C
		}
	events:
		for {
			var e Event
			select {
			case ev, ok := <-ch:
				if !ok {
					break events
				}
				e = ev
			case <-expire:
				// The backend outlived the run's time limit without closing its channel: end
				// the row, stop the backend (onEnd cancels the run's context) and read what is
				// left so it is never blocked on us.
				errText = "the agent did not end within " + r.life.String() + ", the run's time limit; the run was stopped"
				r.add(bg, EventError, errText)
				go func() {
					for range ch {
					}
				}()
				break events
			}
			switch e.Kind {
			case EventText:
				e.Seq = r.add(bg, EventText, e.Text)
			case EventToolCall:
				if e.Tool != nil {
					tools.ToolCalls++
					e.Seq = r.add(bg, EventToolCall, strings.TrimSpace(e.Tool.Name+" "+string(e.Tool.Input)))
				}
			case EventToolResult:
				if e.Tool != nil {
					if e.Tool.IsError {
						tools.FailedToolCalls++
					}
					text := e.Tool.Name + ": " + e.Tool.Output
					if e.Tool.IsError {
						text = e.Tool.Name + " failed: " + e.Tool.Output
					}
					e.Seq = r.add(bg, EventToolResult, text)
				}
			case EventUsage:
				usage = e.Usage
				if u := e.Usage; u != nil {
					e.Seq = r.add(bg, EventUsage, usageRow(u))
				}
			case EventPatch:
				patch = e.Patch
			case EventError:
				errText = e.Text
				e.Seq = r.add(bg, EventError, e.Text)
			case EventCancelled:
				cancelSeen, cancelText = true, e.Text
				e.Seq = r.add(bg, EventCancelled, e.Text)
			case EventDone:
				answer, code = e.Text, e.ExitCode
				if r.live.settle() {
					sendCancelled() // the client has the cancel before the end
				}
			}
			select {
			case out <- e:
			case <-reader.Done():
			}
		}
		close(stop)
		renew.Wait()
		if r.live.settle() {
			sendCancelled()
		}
		if note := r.live.noteText(); note != "" {
			r.add(bg, EventCancelled, note)
		}
		if answer != "" {
			r.add(bg, RunEventAnswer, answer)
			r.log(r.st.SetAnswer(bg, r.id, answer, r.cfg.MaxAnswer))
		}
		if patch != nil {
			// The event and the run_changes row land together (runs.Store.AddPatch).
			_, err := r.st.AddPatch(bg, r.id, PatchText(patch), patch.Patch)
			r.log(err)
			if !r.noDiff && !patch.Truncated {
				_, err := r.st.KeepDiff(bg, r.id, patch.Diff, r.cfg.MaxDiff, r.cfg.DiffBudget)
				r.log(err)
			}
			r.refusePaths(bg, t, patch)
		}
		if r.held != nil && !r.held() {
			// The peer stopped answering: it may still run the agent, so the run is not
			// over here. Its lease runs out and the table marks it lost.
			return
		}
		c := runs.Change{From: runs.Running, To: runs.Finished, Peer: peer}
		if usage != nil || tools.ToolCalls > 0 { // the row keeps what the run used, in columns a query can sum
			c.Usage = &tools
			if usage != nil {
				c.Usage.InputTokens, c.Usage.OutputTokens, c.Usage.CachedTokens = usage.InputTokens, usage.OutputTokens, usage.CachedTokens
				c.Usage.CostUSD, c.Usage.CostKnown, c.Usage.Turns = usage.CostUSD, usage.CostKnown, usage.Turns
			}
		}
		switch {
		case cancelled():
			// Stopped on request: the row keeps the usage, the answer and the patch so far.
			c.To, c.Reason, c.ExitCode = runs.Cancelled, cmp.Or(cancelText, "the run was stopped on request"), runs.NoExitCode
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
		if errors.As(err, &refused) && (refused.From == runs.Lost || refused.From == runs.Cancelled) {
			r.add(bg, RunEventLateFinish, lateFinish(c))
			return
		}
		r.log(err)
	}()
	return out
}

// refusePaths records, as a refused_paths event, the files of patch outside the edit
// paths t declared. A patch is held to them again when it is applied (workspace.ApplyIn).
func (r *recorder) refusePaths(ctx context.Context, t Task, patch *Patch) {
	scope, err := workspace.ParseScope(t.EditPaths)
	if err != nil || scope.Empty() {
		r.log(err)
		return
	}
	if out := scope.Outside(slices.Values(patch.Files)); len(out) > 0 {
		r.add(ctx, RunEventRefusedPaths, strings.Join(out, ", "))
	} else if patch.ListsCut {
		r.add(ctx, RunEventRefusedPaths, "not checked: the list of files is cut at its cap")
	}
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

// Printable is text from an agent or a peer made safe for a terminal (words.Printable): no
// escape sequences or other control characters but newline and tab, no bidi overrides.
func Printable(s string) string { return words.Printable(s) }

// PatchText is the text of a patch event: what the run changed, without the diff.
func PatchText(p *Patch) string {
	var b strings.Builder
	list := func(name string, items []string, sep string) {
		if len(items) == 0 {
			fmt.Fprintf(&b, "%s: none\n", name)
			return
		}
		fmt.Fprintf(&b, "%s: %s\n", name, strings.Join(items, sep))
	}
	list("files", p.Files, ", ")
	list("commands", p.Commands, "; ")
	list("hosts", p.Hosts, ", ")
	if len(p.RefusedHosts) > 0 {
		list("refused hosts", p.RefusedHosts, ", ")
	}
	fmt.Fprintf(&b, "base: %s\ndiff sha256: %s", p.BaseCommit, p.DiffSHA256)
	if p.Truncated {
		b.WriteString(" (too large to send)")
	}
	if p.ListsCut {
		b.WriteString("\nsome lists are cut at their cap")
	}
	if p.Partial {
		b.WriteString("\npartial: the run was stopped, so a file may be half written")
	}
	return b.String()
}

// add writes one event of the run and gives its seq, 0 when the write failed.
func (r *recorder) add(ctx context.Context, kind, text string) int64 {
	e, err := r.st.AddEvent(ctx, r.id, kind, text)
	r.log(err)
	return e.Seq
}

// started is the text of the event that marks a run running.
func started(agent string, t Task) string {
	var b strings.Builder
	fmt.Fprintf(&b, "agent %s", agent)
	if t.Dir != "" {
		fmt.Fprintf(&b, ", dir %s", t.Dir)
	}
	if t.MaxTurns > 0 {
		fmt.Fprintf(&b, ", max_turns %d", t.MaxTurns)
	}
	return b.String()
}

// The page sizes of ListRuns.
const (
	DefaultRunPage = 50
	MaxRunPage     = 200
)

// ownerOnly is the person whose runs the caller of ctx may read: "" for an admin, or with no
// standing function (identity off), who read every run; else the caller's own person. A
// caller whose standing cannot be read gets the error, never every run. Run rows hold the
// prompts, tool calls and answers of whoever started them.
func (s *Server) ownerOnly(ctx context.Context) (string, error) {
	if s.standing == nil {
		return "", nil
	}
	person, admin, err := s.standing(ctx)
	switch {
	case err != nil:
		return "", err
	case admin:
		return "", nil
	case person == "":
		return "", status.Error(codes.PermissionDenied, "reading runs needs a signed-in person or admin")
	}
	return person, nil
}

// readable is r as the caller may read it: a run another person started is NotFound for a
// caller that is not an admin, so the answer does not tell that the run exists; so is a
// run that records no starter, which no one but an admin may read.
func readable(own string, id string, r runs.Run) error {
	if own != "" && r.StartedBy != own {
		return runErr(id, runs.ErrNotFound)
	}
	return nil
}

func (s *Server) ListRuns(ctx context.Context, req *agentv1.ListRunsRequest) (*agentv1.ListRunsResponse, error) {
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
	size, err := paging.Size("page_size", req.GetPageSize(), DefaultRunPage, MaxRunPage)
	if err != nil {
		return nil, err
	}
	scope := paging.Scope(req)
	after, err := paging.Decode(paging.KindAfter, scope, req.GetPageToken())
	if err != nil {
		return nil, err
	}
	f := runs.Filter{StartedBy: own, Agent: req.GetAgent(), Peer: req.GetPeer(), TaskID: req.GetTaskId(), ParentRunID: req.GetParentRunId(), Newest: true, After: after, Limit: size}
	for _, v := range req.GetStates() {
		if v == StateLive {
			// Every state a run has not left for good, so a client does not list them one
			// by one and break when a state is added.
			for _, state := range runs.States {
				if !state.Final() {
					f.States = append(f.States, state)
				}
			}
			continue
		}
		state := runs.State(v)
		if !state.Valid() {
			return nil, status.Errorf(codes.InvalidArgument, "state %q is not one of %v or %s", v, runs.States, StateLive)
		}
		f.States = append(f.States, state)
	}
	// One more than the page tells whether there is a next one.
	f.Limit++
	list, err := st.List(ctx, f)
	if err != nil {
		return nil, status.Error(codes.Internal, err.Error())
	}
	resp := &agentv1.ListRunsResponse{Detached: s.detachedPB(ctx)}
	if len(list) == f.Limit {
		list = list[:len(list)-1]
		resp.NextPageToken = paging.Encode(paging.KindAfter, scope, list[len(list)-1].ID)
	}
	for _, r := range list {
		resp.Runs = append(resp.Runs, s.runPB(r))
	}
	return resp, nil
}

func (s *Server) GetRun(ctx context.Context, req *agentv1.GetRunRequest) (*agentv1.GetRunResponse, error) {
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
	r, err := st.Get(ctx, req.GetId())
	if err != nil {
		return nil, runErr(req.GetId(), err)
	}
	if err := readable(own, req.GetId(), r); err != nil {
		return nil, err
	}
	out := s.runPB(r)
	// The whole answer and the diff are read here, not in a list.
	if out.Answer, out.AnswerTruncated, out.AnswerBytes, err = st.Answer(ctx, r.ID); err != nil {
		return nil, runErr(r.ID, err)
	}
	if out.PatchDiff, out.PatchDiffDropped, err = st.Diff(ctx, r.ID); err != nil {
		return nil, runErr(r.ID, err)
	}
	return &agentv1.GetRunResponse{Run: out}, nil
}

func (s *Server) ListRunEvents(ctx context.Context, req *agentv1.ListRunEventsRequest) (*agentv1.ListRunEventsResponse, error) {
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
	if req.GetAfterSeq() < 0 {
		return nil, protocol.ReasonStatus(codes.InvalidArgument, ReasonAfterSeqNegative, "after_seq is not negative", nil)
	}
	if req.GetLimit() < 0 {
		return nil, status.Error(codes.InvalidArgument, "limit is not negative")
	}
	if own != "" {
		r, err := st.Get(ctx, req.GetId())
		if err != nil {
			return nil, runErr(req.GetId(), err)
		}
		if err := readable(own, req.GetId(), r); err != nil {
			return nil, err
		}
	}
	evs, err := st.Events(ctx, req.GetId(), req.GetAfterSeq(), int(req.GetLimit()))
	if err != nil {
		return nil, runErr(req.GetId(), err)
	}
	resp := &agentv1.ListRunEventsResponse{}
	for _, e := range evs {
		resp.Events = append(resp.Events, &agentv1.RunEvent{
			RunId: e.RunID, Seq: e.Seq, Time: timestamppb.New(e.At), Kind: e.Kind,
			From: string(e.From), To: string(e.To), Peer: e.Peer, Text: e.Text, Truncated: e.Truncated, FullBytes: e.FullBytes,
		})
	}
	return resp, nil
}

// The ErrorInfo reasons of the run calls, lower snake case (RFC 0030).
const (
	ReasonRunNotFound      = "run_not_found"      // unknown, another person's, or pruned: one answer for all three
	ReasonNoRunTable       = "no_run_table"       // the server keeps no run table, or has not opened it
	ReasonAfterSeqNegative = "after_seq_negative" // after_seq below 0
)

// StateLive is the name ListRuns takes for every state that is not final.
const StateLive = "live"

func runErr(id string, err error) error {
	if errors.Is(err, runs.ErrNotFound) {
		return protocol.ReasonStatus(codes.NotFound, ReasonRunNotFound, fmt.Sprintf("no run %q", id), nil)
	}
	return status.Error(codes.Internal, err.Error())
}

// keep is how long the table keeps a run.
func (s *Server) keep() time.Duration {
	if s.runs != nil && s.runs.Keep > 0 {
		return s.runs.Keep
	}
	return runs.DefaultKeep
}

// runPB is r as the API shows it; keep is runs.keep, for kept_until.
func (s *Server) runPB(r runs.Run) *agentv1.Run {
	out := runPB(r)
	out.KeptUntil = protocol.Stamp(r.KeptUntil(s.keep()))
	return out
}

func runPB(r runs.Run) *agentv1.Run {
	out := &agentv1.Run{
		Id: r.ID, Agent: r.Agent, Peer: r.Peer, State: string(r.State), Error: r.Error, Seq: r.Seq,
		TaskId: r.TaskID, ParentRunId: r.ParentRunID, Harness: r.Harness, Host: r.Host, WaitingOn: r.WaitingOn, BaseCommit: r.BaseCommit, Model: r.Model, InputTokens: r.Usage.InputTokens,
		OutputTokens: r.Usage.OutputTokens, CachedTokens: r.Usage.CachedTokens, CostUsd: r.Usage.CostUSD, CostKnown: r.Usage.CostKnown, Turns: int32(r.Usage.Turns),
		ToolCalls: int32(r.Usage.ToolCalls), FailedToolCalls: int32(r.Usage.FailedToolCalls),
		CreatedAt: protocol.Stamp(r.CreatedAt), QueuedAt: protocol.Stamp(r.QueuedAt), AssignedAt: protocol.Stamp(r.AssignedAt),
		StartedAt: protocol.Stamp(r.StartedAt), EndedAt: protocol.Stamp(r.EndedAt), LeaseUntil: protocol.Stamp(r.LeaseUntil),
	}
	if r.ExitCode != nil {
		c := int32(*r.ExitCode)
		out.ExitCode = &c
	}
	return out
}

// The phases of a state event (State.Phase).
const (
	PhaseStarting = "starting" // the run's row exists; nothing has run yet
	PhaseAccepted = "accepted" // the peer took the run
)

// stateEvent is a state event for rec's run: st with the run's state, which is empty
// when the server keeps no table (rec is nil).
func stateEvent(rec *recorder, state runs.State, st *State) Event {
	if rec != nil {
		st.State = string(state)
	}
	return Event{Kind: EventState, State: st, Time: time.Now()}
}

// detachedPB is the caps on detached runs and how many are used: the caller's own count and
// the gateway's as a bare number.
func (s *Server) detachedPB(ctx context.Context) *agentv1.Detached {
	person, gateway := s.reg.DetachLimits()
	mine, all := s.kept.count(protocol.FromGateway(ctx, protocol.MDPerson))
	return &agentv1.Detached{Mine: int32(mine), PerPersonLimit: int32(person), Gateway: int32(all), GatewayLimit: int32(gateway)} //nolint:gosec // G115: counts
}

// usageRow is the text of a usage row: a running total says so, and a price that is
// not known is "unknown", not $0.
func usageRow(u *Usage) string {
	cost := "unknown"
	if u.CostKnown {
		cost = fmt.Sprintf("$%.4f", u.CostUSD)
	}
	state := "running"
	if u.Final {
		state = "final"
	}
	return fmt.Sprintf("%s: input %d, output %d, cached %d, cost %s, turns %d", state, u.InputTokens, u.OutputTokens, u.CachedTokens, cost, u.Turns)
}
