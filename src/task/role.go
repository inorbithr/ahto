package task

// A role is the seat of a long-running agent session in a project, such as "the lead of
// project X": at most one session holds it, it keeps the seat with a lease, and what it
// writes for the next holder is a log (atlas/rfc/0056, the section of 2026-12-18).
//
// It is task-like and not a new store. A role has an id, project/name, in the place of a
// task id; its events are comment ops in the same op log (body.role), so they sync, export
// and import as every op does and read back through ListHistory and WatchTasks. The role
// is not a row of the tasks table, so no work list, rollup or plan counts it. What the
// ops cannot hold is the lease's renewals, which would be one op each half minute: the
// holder, epoch and last renewal are one row of schema_info per role, written in the same
// transaction as the op that changes them, and worked out again from the ops when the row
// is not there (after an import).
//
// Field names follow Ahto Term's lead record (its RFC 0026, handoff/journal.rs and
// lease.rs) so a client shows either without a second mapping.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/protobuf/types/known/timestamppb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/secscan"
)

const (
	// RoleLease is how long a claim or a renewal holds.
	RoleLease = 120 * time.Second
	// RoleRenew is how often a holder should renew; the lease survives three misses.
	RoleRenew = 30 * time.Second

	roleTextMax    = 400
	roleRefsMax    = 8
	roleNameMax    = 120
	roleEntriesMax = 20000
	keyRolePrefix  = "role:"
)

// Entry kinds, reference kinds and pending states: Term's lists, so a record moves as it is.
var (
	roleKinds    = []string{"objective", "decision", "done", "pending", "constraint", "note", "link", "monitor", "worker", "drop"}
	roleRefKinds = []string{"commit", "pr", "task", "ask", "artifact", "rfc", "adr", "test", "worktree"}
	roleStates   = []string{"ready", "doing", "blocked", "done"}
	roleEvents   = []string{"claim", "takeover", "release", "note"}
)

// roleHolder is the session that holds a role.
type roleHolder struct {
	Session string    `json:"session"`
	Name    string    `json:"name,omitempty"`
	Node    string    `json:"node,omitempty"`
	Pane    string    `json:"pane,omitempty"`
	Since   time.Time `json:"since"`
}

// roleState is the lease of a role: the one row of schema_info it keeps.
type roleState struct {
	Holder *roleHolder `json:"holder,omitempty"` // nil: free
	Epoch  int64       `json:"epoch"`            // +1 at every change of holder
	Seen   time.Time   `json:"seen"`             // the holder's last claim, renewal or note
	Notes  int         `json:"notes"`            // handoff-log lines so far, for new keys
}

func (rs *roleState) until() time.Time { return rs.Seen.Add(RoleLease) }

func (rs *roleState) live(now time.Time) bool { return rs.Holder != nil && now.Before(rs.until()) }

// hop is the number of handoffs so far: the changes of holder after the first.
func (rs *roleState) hop() int32 { return int32(max(rs.Epoch-1, 0)) }

// roleEvent is body.role of a comment op. event is claim, takeover, release or note; the
// fields from kind on are a note, the way Term's journal entry has them (its op kind is
// kind here, because an ahto op's kind is fixed).
type roleEvent struct {
	Event  string `json:"event"`
	By     string `json:"by"`
	Name   string `json:"name,omitempty"`
	Node   string `json:"node,omitempty"`
	Pane   string `json:"pane,omitempty"`
	Epoch  int64  `json:"epoch"`
	From   string `json:"from,omitempty"`   // the session that lost the role
	Reason string `json:"reason,omitempty"` // why: a takeover's, or "lease expired"
	// Person is who made the call at the gateway: for a takeover, who forced it.
	Person string `json:"person,omitempty"`

	Kind      string    `json:"kind,omitempty"`
	Key       string    `json:"key,omitempty"`
	Text      string    `json:"text,omitempty"`
	Why       string    `json:"why,omitempty"`
	Refs      []roleRef `json:"refs,omitempty"`
	State     string    `json:"state,omitempty"`
	BlockedOn string    `json:"blocked_on,omitempty"`
	TaskID    string    `json:"task_id,omitempty"`
}

type roleRef struct {
	Kind  string `json:"kind"`
	Ref   string `json:"ref"`
	Title string `json:"title,omitempty"`
}

// roleID is the id of a role in the place of a task id. Neither part holds a slash, so it
// cannot meet a task's id, and Term's "term/lead" is the same string.
func roleID(project, name string) (string, error) {
	project, name = strings.TrimSpace(project), strings.TrimSpace(name)
	for field, v := range map[string]string{"project": project, "name": name} {
		switch {
		case v == "":
			return "", invalid("%s is empty", field)
		case utf8.RuneCountInString(v) > roleNameMax:
			return "", invalid("%s is longer than %d characters", field, roleNameMax)
		case strings.ContainsFunc(v, func(r rune) bool { return r == '/' || unicode.IsControl(r) }):
			return "", invalid("%s %q holds a slash or a control character", field, v)
		}
	}
	return project + "/" + name, nil
}

func (st *Store) wall() time.Time {
	if st.clock.nowFunc != nil {
		return st.clock.nowFunc()
	}
	return time.Now()
}

// roleState reads the role's lease inside the write: its row, or, with none, the ops folded.
func (w *writer) roleState(id string) (*roleState, error) {
	var raw string
	err := w.tx.QueryRowContext(w.ctx, `SELECT value FROM schema_info WHERE key = ?`, keyRolePrefix+id).Scan(&raw)
	switch {
	case err == nil:
		var rs roleState
		if err := json.Unmarshal([]byte(raw), &rs); err != nil {
			return nil, fmt.Errorf("task: role %s lease: %w", id, err)
		}
		return &rs, nil
	case !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	ops, err := opsOf(w.ctx, w.tx, roleOpsQuery, id)
	if err != nil {
		return nil, err
	}
	return foldRole(ops).state, nil
}

func (w *writer) saveRole(id string, rs *roleState) error {
	raw, err := json.Marshal(rs)
	if err != nil {
		return err
	}
	w.keep = true
	return w.st.setInfo(w.ctx, w.tx, keyRolePrefix+id, string(raw))
}

const roleOpsQuery = `SELECT ` + opColumns + ` FROM task_ops WHERE task_id = ? AND kind = 'comment' AND CAST(body AS VARCHAR) LIKE '%"role":{%' ORDER BY hlc, peer_id, seq`

// roleFold is what a role's ops add up to.
type roleFold struct {
	state   *roleState
	entries map[string]*taskv1.RoleEntry // "kind/key"
	order   map[string]int               // the position in the log of the op each entry is from
	ops     int
}

// foldRole applies the role's events in log order: the latest entry of each kind and key
// stays, a drop removes a key, and finished work closes the pending item of its key.
func foldRole(ops []*op) *roleFold {
	f := &roleFold{state: &roleState{}, entries: map[string]*taskv1.RoleEntry{}, order: map[string]int{}}
	for i, o := range ops {
		var b body
		if json.Unmarshal([]byte(o.Body), &b) != nil || b.Role == nil {
			continue
		}
		ev, at := b.Role, hlcTime(o.HLC)
		f.ops++
		switch ev.Event {
		case "claim", "takeover":
			f.state.Holder = &roleHolder{Session: ev.By, Name: ev.Name, Node: ev.Node, Pane: ev.Pane, Since: at}
			f.state.Epoch, f.state.Seen = ev.Epoch, at
		case "release":
			f.state.Holder = nil
		case "note":
			f.state.Notes++
			if f.state.Holder != nil && f.state.Holder.Session == ev.By {
				f.state.Seen = at
			}
			switch ev.Kind {
			case "drop":
				for k, e := range f.entries {
					if e.GetKey() == ev.Key {
						delete(f.entries, k)
					}
				}
				continue
			case "done":
				delete(f.entries, "pending/"+ev.Key)
			}
			k := ev.Kind + "/" + ev.Key
			f.entries[k], f.order[k] = ev.entry(o, at), i
		}
	}
	return f
}

func (ev *roleEvent) entry(o *op, at time.Time) *taskv1.RoleEntry {
	e := &taskv1.RoleEntry{Kind: ev.Kind, Key: ev.Key, Text: ev.Text, Why: ev.Why, State: ev.State, BlockedOn: ev.BlockedOn,
		TaskId: ev.TaskID, By: ev.By, Name: ev.Name, Epoch: ev.Epoch, At: timestamppb.New(at), OpId: o.ID}
	for _, r := range ev.Refs {
		e.Refs = append(e.Refs, &taskv1.RoleRef{Kind: r.Kind, Ref: r.Ref, Title: r.Title})
	}
	return e
}

// clean is text as the log may keep it: one trimmed run, cut at max characters, with every
// secret the secret rules find masked. masked says one was.
func clean(s string, limit int) (out string, masked bool) {
	s = strings.TrimSpace(s)
	out = secscan.Redact(s)
	masked = out != s
	if utf8.RuneCountInString(out) > limit {
		out = string([]rune(out)[:limit])
	}
	return out, masked
}

func who(ctx context.Context) string {
	if p := protocol.FromGateway(ctx, protocol.MDPerson); p != "" {
		return p
	}
	return "local"
}

// holderOf reads the claiming session of a request, with the text a person reads masked.
func holderOf(c *taskv1.ClaimRoleRequest, at time.Time) (*roleHolder, error) {
	h := &roleHolder{Session: strings.TrimSpace(c.GetSession()), Since: at}
	if h.Session == "" {
		return nil, invalid("session is empty")
	}
	if utf8.RuneCountInString(h.Session) > roleNameMax {
		return nil, invalid("session is longer than %d characters", roleNameMax)
	}
	h.Name, _ = clean(c.GetHolderName(), roleNameMax)
	h.Node, _ = clean(c.GetNode(), roleNameMax)
	h.Pane, _ = clean(c.GetPane(), roleNameMax)
	return h, nil
}

// ago says how long ago t was, the way a person reads it.
func ago(now, t time.Time) string {
	d := max(now.Sub(t), 0).Round(time.Second)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh ago", int(d.Hours()))
}

// heldBy is "held by <name> (session abcd), alive 40s ago".
func (rs *roleState) heldBy(now time.Time) string {
	h := rs.Holder
	short := h.Session
	if len(short) > 8 {
		short = short[:8]
	}
	name := h.Name
	if name == "" {
		name = "session " + short
	} else {
		name += " (session " + short + ")"
	}
	return fmt.Sprintf("held by %s, alive %s", name, ago(now, rs.Seen))
}

// takeSeat makes h the holder in a write: epoch + 1, one claim or takeover op.
func (w *writer) takeSeat(id string, rs *roleState, h *roleHolder, event, reason, person string, now time.Time) error {
	ev := &roleEvent{Event: event, By: h.Session, Name: h.Name, Node: h.Node, Pane: h.Pane, Epoch: rs.Epoch + 1, Reason: reason, Person: person}
	if rs.Holder != nil {
		ev.From = rs.Holder.Session
	}
	line := fmt.Sprintf("%s by %s, epoch %d", map[string]string{"claim": "claimed", "takeover": "taken over"}[event], h.Session, ev.Epoch)
	if reason != "" {
		line += ": " + reason
	}
	if _, err := w.append(id, "comment", &body{Text: line, Role: ev}); err != nil {
		return err
	}
	rs.Holder, rs.Epoch, rs.Seen = h, ev.Epoch, now
	return w.saveRole(id, rs)
}

// ClaimRole takes the role, renews the lease of its holder, or refuses.
func (st *Store) ClaimRole(ctx context.Context, req *taskv1.ClaimRoleRequest) (*taskv1.ClaimRoleResponse, error) {
	id, err := roleID(req.GetProject(), req.GetName())
	if err != nil {
		return nil, err
	}
	resp := &taskv1.ClaimRoleResponse{}
	var renewed *taskv1.Role
	err = st.write(ctx, func(w *writer) error {
		now := st.wall()
		h, err := holderOf(req, now)
		if err != nil {
			return err
		}
		rs, err := w.roleState(id)
		if err != nil {
			return err
		}
		switch {
		case rs.Holder != nil && rs.Holder.Session == h.Session:
			// Only the lease moves: a renewal is a row, never an op.
			rs.Seen, resp.Renewed = now, true
			renewed = roleView(id, rs, now)
			return w.saveRole(id, rs)
		case rs.live(now):
			return refusal(ruleRoleHeld, rs.heldBy(now))
		}
		reason := ""
		if rs.Holder != nil {
			reason, resp.TookOver = "lease expired", true
		}
		return w.takeSeat(id, rs, h, "claim", reason, who(ctx), now)
	})
	if err != nil {
		return nil, err
	}
	if resp.Role = renewed; renewed == nil {
		// A renewal answers the holder and the lease; a new holder reads the log too.
		if resp.Role, err = st.role(ctx, id, nil); err != nil {
			return nil, err
		}
	}
	return resp, nil
}

// TakeOverRole takes the role from a holder whose lease is live. The admin grant is the
// gateway's check; the reason and who did it are in the op.
func (st *Store) TakeOverRole(ctx context.Context, req *taskv1.TakeOverRoleRequest) (*taskv1.TakeOverRoleResponse, error) {
	c := req.GetClaim()
	id, err := roleID(c.GetProject(), c.GetName())
	if err != nil {
		return nil, err
	}
	reason, _ := clean(req.GetReason(), roleTextMax)
	if reason == "" {
		return nil, invalid("reason is empty: say why the role is taken")
	}
	resp := &taskv1.TakeOverRoleResponse{}
	err = st.write(ctx, func(w *writer) error {
		now := st.wall()
		h, err := holderOf(c, now)
		if err != nil {
			return err
		}
		rs, err := w.roleState(id)
		if err != nil {
			return err
		}
		if rs.Holder != nil {
			resp.FromSession = rs.Holder.Session
		}
		return w.takeSeat(id, rs, h, "takeover", reason, who(ctx), now)
	})
	if err != nil {
		return nil, err
	}
	if resp.Role, err = st.role(ctx, id, nil); err != nil {
		return nil, err
	}
	return resp, nil
}

// ReleaseRole gives the seat up; only its holder may.
func (st *Store) ReleaseRole(ctx context.Context, req *taskv1.ReleaseRoleRequest) (*taskv1.ReleaseRoleResponse, error) {
	id, err := roleID(req.GetProject(), req.GetName())
	if err != nil {
		return nil, err
	}
	session := strings.TrimSpace(req.GetSession())
	if session == "" {
		return nil, invalid("session is empty")
	}
	err = st.write(ctx, func(w *writer) error {
		now := st.wall()
		rs, err := w.roleState(id)
		if err != nil || rs.Holder == nil {
			return err
		}
		if rs.Holder.Session != session {
			return refusal(ruleRoleNotHolder, "only the holder may release: "+rs.heldBy(now))
		}
		ev := &roleEvent{Event: "release", By: session, Epoch: rs.Epoch, Person: who(ctx)}
		if _, err := w.append(id, "comment", &body{Text: "released by " + session, Role: ev}); err != nil {
			return err
		}
		rs.Holder = nil
		return w.saveRole(id, rs)
	})
	if err != nil {
		return nil, err
	}
	r, err := st.role(ctx, id, nil)
	return &taskv1.ReleaseRoleResponse{Role: r}, err
}

// NoteRole appends a line of the handoff log for the holder.
func (st *Store) NoteRole(ctx context.Context, req *taskv1.NoteRoleRequest) (*taskv1.NoteRoleResponse, error) {
	id, err := roleID(req.GetProject(), req.GetName())
	if err != nil {
		return nil, err
	}
	ev, masked, err := noteOf(req)
	if err != nil {
		return nil, err
	}
	resp := &taskv1.NoteRoleResponse{Masked: masked}
	var written *op
	err = st.write(ctx, func(w *writer) error {
		now := st.wall()
		rs, err := w.roleState(id)
		if err != nil {
			return err
		}
		switch {
		case rs.Holder == nil:
			return refusal(ruleRoleNotHolder, "nobody holds "+id+": claim it first")
		case rs.Holder.Session != ev.By:
			return refusal(ruleRoleNotHolder, rs.heldBy(now))
		case req.GetEpoch() != 0 && req.GetEpoch() != rs.Epoch:
			return refusal(ruleRoleStale, fmt.Sprintf("epoch %d is not the role's, %d: %s", req.GetEpoch(), rs.Epoch, rs.heldBy(now)))
		case rs.Notes >= roleEntriesMax:
			return invalid("the log of %s holds %d lines: hand the role over", id, rs.Notes)
		}
		ev.Epoch = rs.Epoch
		if ev.Key == "" && ev.Kind != "drop" {
			ev.Key = fmt.Sprintf("%s-%d", ev.Kind, rs.Notes+1)
		}
		ev.Person = who(ctx)
		line := ev.Kind + " " + ev.Key
		if ev.Text != "" {
			line += ": " + ev.Text
		}
		if written, err = w.append(id, "comment", &body{Text: line, Role: ev}); err != nil {
			return err
		}
		rs.Notes++
		rs.Seen = now
		return w.saveRole(id, rs)
	})
	if err != nil {
		return nil, err
	}
	resp.Entry = ev.entry(written, hlcTime(written.HLC))
	return resp, nil
}

// noteOf checks and cleans a note: the kinds and states Term's journal has, text cut and
// masked, at most eight references.
func noteOf(req *taskv1.NoteRoleRequest) (*roleEvent, bool, error) {
	ev := &roleEvent{Event: "note", By: strings.TrimSpace(req.GetSession()), Kind: req.GetKind(), State: req.GetState()}
	switch {
	case ev.By == "":
		return nil, false, invalid("session is empty")
	case !slices.Contains(roleKinds, ev.Kind):
		return nil, false, invalid("kind %q is not one of %s", ev.Kind, strings.Join(roleKinds, ", "))
	case ev.State != "" && !slices.Contains(roleStates, ev.State):
		return nil, false, invalid("state %q is not one of %s", ev.State, strings.Join(roleStates, ", "))
	case len(req.GetRefs()) > roleRefsMax:
		return nil, false, invalid("%d references: at most %d", len(req.GetRefs()), roleRefsMax)
	}
	var hit bool
	field := func(dst *string, s string, limit int) {
		var m bool
		*dst, m = clean(s, limit)
		hit = hit || m
	}
	key := strings.TrimSpace(req.GetKey())
	if utf8.RuneCountInString(key) > 64 || strings.ContainsFunc(key, unicode.IsSpace) {
		return nil, false, invalid("key %q is not a short word", key)
	}
	ev.Key = key
	field(&ev.Text, req.GetText(), roleTextMax)
	field(&ev.Why, req.GetWhy(), roleTextMax)
	field(&ev.BlockedOn, req.GetBlockedOn(), 120)
	field(&ev.TaskID, req.GetTaskId(), 120)
	switch {
	case ev.Kind == "drop" && ev.Key == "":
		return nil, false, invalid("drop names the key to remove")
	case ev.Kind != "drop" && ev.Text == "" && ev.Why == "" && len(req.GetRefs()) == 0:
		return nil, false, invalid("a %s line needs text", ev.Kind)
	}
	for _, r := range req.GetRefs() {
		if !slices.Contains(roleRefKinds, r.GetKind()) {
			return nil, false, invalid("reference kind %q is not one of %s", r.GetKind(), strings.Join(roleRefKinds, ", "))
		}
		out := roleRef{Kind: r.GetKind()}
		field(&out.Ref, r.GetRef(), 200)
		field(&out.Title, r.GetTitle(), 200)
		ev.Refs = append(ev.Refs, out)
	}
	return ev, hit, nil
}

// GetRole reads the role: who holds it and the log folded.
func (st *Store) GetRole(ctx context.Context, req *taskv1.GetRoleRequest) (*taskv1.GetRoleResponse, error) {
	id, err := roleID(req.GetProject(), req.GetName())
	if err != nil {
		return nil, err
	}
	var sum string
	r, err := st.role(ctx, id, &sum)
	if err != nil {
		return nil, err
	}
	return &taskv1.GetRoleResponse{Role: r, Summary: sum}, nil
}

// role reads a role outside a write; summary, when not nil, gets a sentence for a person.
func (st *Store) role(ctx context.Context, id string, summary *string) (*taskv1.Role, error) {
	ops, err := st.ops(ctx, roleOpsQuery, id)
	if err != nil {
		return nil, err
	}
	f := foldRole(ops)
	rs := f.state
	if raw, err := st.info(ctx, keyRolePrefix+id); err != nil {
		return nil, err
	} else if raw != "" {
		var row roleState
		if err := json.Unmarshal([]byte(raw), &row); err == nil && row.Epoch >= rs.Epoch {
			rs = &row
		}
	}
	now := st.wall()
	out := roleView(id, rs, now)
	out.Ops = int32(f.ops)
	for _, k := range slices.SortedFunc(maps.Keys(f.entries), func(a, b string) int { return f.order[a] - f.order[b] }) {
		out.Entries = append(out.Entries, f.entries[k])
	}
	if summary != nil {
		switch {
		case rs.Holder == nil && rs.Epoch == 0:
			*summary = id + " has never been claimed"
		case rs.Holder == nil:
			*summary = id + " is free (released), epoch " + fmt.Sprint(rs.Epoch)
		case rs.live(now):
			*summary = id + " is " + rs.heldBy(now) + fmt.Sprintf(", epoch %d, hop %d", rs.Epoch, rs.hop())
		default:
			*summary = id + " has a lapsed lease: " + rs.heldBy(now) + "; a claim takes it"
		}
	}
	return out, nil
}

// roleView is the role as its lease says, with no log: what a renewal answers.
func roleView(id string, rs *roleState, now time.Time) *taskv1.Role {
	project, name, _ := strings.Cut(id, "/")
	out := &taskv1.Role{Project: project, Name: name, Role: id, Hop: rs.hop(), Live: rs.live(now), Lease: &taskv1.RoleLease{Epoch: rs.Epoch}}
	if h := rs.Holder; h != nil {
		out.Holder = &taskv1.RoleHolder{Session: h.Session, Name: h.Name, Node: h.Node, Pane: h.Pane, Since: timestamppb.New(h.Since)}
		out.Lease.Until, out.Lease.SeenAt = timestamppb.New(rs.until()), timestamppb.New(rs.Seen)
	}
	return out
}

// checkRoleEvent is what checkOp asks of an imported role event.
func checkRoleEvent(ev *roleEvent) error {
	switch {
	case !slices.Contains(roleEvents, ev.Event):
		return fmt.Errorf("role event %q is not one of %s", ev.Event, strings.Join(roleEvents, ", "))
	case ev.By == "" || ev.Epoch < 0:
		return errors.New("a role event names its session and a count of epochs")
	case ev.Event == "note" && !slices.Contains(roleKinds, ev.Kind):
		return fmt.Errorf("role note kind %q is not one of %s", ev.Kind, strings.Join(roleKinds, ", "))
	}
	return nil
}
