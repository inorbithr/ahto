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
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/protocol"
	"github.com/inorbithr/ahto/src/secscan"
	"google.golang.org/grpc/status"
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
	roleKinds    = []string{"objective", "decision", "done", "pending", "constraint", "note", "link", "monitor", "worker", entryLesson, "drop"}
	roleRefKinds = []string{"commit", "pr", "task", "ask", "artifact", "rfc", "adr", "test", "worktree", "history"}
	roleStates   = []string{"ready", "doing", "blocked", "done"}
	roleEvents   = []string{"claim", "takeover", "release", "note", "parent", eventForget}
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
	// Lessons are the log's lessons so far, not in Notes: a log that came back without them
	// still counts Notes the same, so a new key never meets an old one.
	Lessons int `json:"lessons,omitempty"`
	// Auto is the highest number of a key this record made, such as 7 of decision-7: an import can
	// leave notes out, and then Notes is behind it. It fills no line of the log.
	Auto int `json:"auto,omitempty"`
	// Parent is the id of the role this one hangs under: set by the first claim that names
	// one, never moved. NoteAt is when the holder last wrote a note.
	Parent string    `json:"parent,omitempty"`
	NoteAt time.Time `json:"note_at,omitempty"`
	// Token is the hash of the holder's lease token. The token itself is in no op, row or
	// log: it is shown once to the session that took the role.
	Token string `json:"token,omitempty"`
}

// mintToken is a new lease token and its hash.
func mintToken() (token, hash string, err error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", err
	}
	token = hex.EncodeToString(b[:])
	return token, hashToken(token), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// tokenOK says whether token is the holder's: the hashes are compared in constant time.
func (rs *roleState) tokenOK(token string) bool {
	if rs.Holder == nil || rs.Token == "" || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(hashToken(token)), []byte(rs.Token)) == 1
}

func (rs *roleState) until() time.Time { return rs.Seen.Add(RoleLease) }

func (rs *roleState) live(now time.Time) bool { return rs.Holder != nil && now.Before(rs.until()) }

// count adds a written note to the log's lines.
func (rs *roleState) count(ev *roleEvent) {
	if ev.Kind == entryLesson {
		rs.Lessons++
	} else {
		rs.Notes++
		// A number far above all others is no made one, unless it is the next: so the numbers
		// never stand still at the end of what is counted.
		if n := autoNumber(ev); n <= autoFar || n == rs.Auto+1 {
			rs.Auto = max(rs.Auto, n)
		}
	}
}

const autoFar = 999_999_999

// autoNumber is the number in a note's key when the key has the form of a made one, else 0.
func autoNumber(ev *roleEvent) int {
	digits, ok := strings.CutPrefix(ev.Key, ev.Kind+"-")
	if !ok || len(digits) > 18 {
		return 0
	}
	n, err := strconv.Atoi(digits)
	if err != nil {
		return 0
	}
	return max(n, 0)
}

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
	// Parent is the parent role's id, on a claim or takeover of a role that has one.
	Parent string `json:"parent,omitempty"`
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

	// The fields of a lesson (lesson.go), empty on every other kind.
	Standing  string     `json:"standing,omitempty"`
	When      *roleWhen  `json:"when,omitempty"`
	Said      string     `json:"said,omitempty"`
	Scope     string     `json:"scope,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	Check     string     `json:"check,omitempty"`
	Salt      string     `json:"salt,omitempty"`

	// Forgets are the notes a forget event names (forget.go), empty on every other event.
	Forgets []forgotten `json:"forgets,omitempty"`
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
	return foldRole(ops, w.st.wall()).state, nil
}

func (w *writer) saveRole(id string, rs *roleState) error {
	raw, err := json.Marshal(rs)
	if err != nil {
		return err
	}
	w.keep = true
	return w.st.setInfo(w.ctx, w.tx, keyRolePrefix+id, string(raw))
}

const roleOpsQuery = `SELECT ` + opColumns + ` FROM task_ops WHERE task_id = ? AND kind = 'comment' AND (CAST(body AS VARCHAR) LIKE '%"role":{%' OR CAST(body AS VARCHAR) LIKE '{"forgotten":"%') ORDER BY hlc, peer_id, seq`

// roleFold is what a role's ops add up to.
type roleFold struct {
	state    *roleState
	entries  map[string]*taskv1.RoleEntry // "kind/key"
	order    map[string]int               // the position in the log of the op each entry is from
	ops      int
	conflict *taskv1.RoleConflict
}

// foldRole applies the role's events in log order by the rules a live write meets, so ops
// that arrive by import or sync cannot do what a call could not: a claim counts on a free
// or lapsed lease at epoch + 1, a takeover at epoch + 1, a release and a note from the
// holder at its epoch; anything else is ignored. An op's time counts no later than now, so
// a future time cannot stretch a lease. A second holder at the epoch the role has is a
// conflict, kept to be shown; the first in log order holds the role.
func foldRole(ops []*op, now time.Time) *roleFold {
	f := &roleFold{state: &roleState{}, entries: map[string]*taskv1.RoleEntry{}, order: map[string]int{}}
	st := f.state
	// A forget event stands later in the log than its markers, so read all of it first.
	evs := make([]*roleEvent, len(ops))
	var ns names
	for i, o := range ops {
		if evs[i] = o.roleEvent(); evs[i] != nil && evs[i].Event == eventForget {
			ns.add(o, evs[i])
		}
	}
	for i, o := range ops {
		ev, at := evs[i], hlcTime(o.HLC)
		gone := ns.marked(o)
		switch {
		case gone != nil: // counted as before, with no entry
			ev = gone.note()
		case ev == nil || ev.Event == eventForget: // a forget is no note and renews no lease
			continue
		}
		if at.After(now) {
			at = now
		}
		f.ops++
		switch ev.Event {
		case "claim", "takeover":
			switch {
			case ev.Epoch == st.Epoch+1 && (ev.Event == "takeover" || !st.live(at)):
				st.Holder = &roleHolder{Session: ev.By, Name: ev.Name, Node: ev.Node, Pane: ev.Pane, Since: at}
				st.Epoch, st.Seen = ev.Epoch, at
				if st.Parent == "" {
					st.Parent = ev.Parent
				}
			case st.Holder != nil && ev.Epoch == st.Epoch && ev.By != st.Holder.Session:
				if f.conflict == nil {
					f.conflict = &taskv1.RoleConflict{Epoch: st.Epoch, Sessions: []string{st.Holder.Session}}
				}
				if !slices.Contains(f.conflict.Sessions, ev.By) {
					f.conflict.Sessions = append(f.conflict.Sessions, ev.By)
				}
			}
		case "parent":
			// A holder names a parent on a role that has none: the first one in log order stays.
			if st.Holder != nil && ev.By == st.Holder.Session && ev.Epoch == st.Epoch && st.Parent == "" {
				st.Parent = ev.Parent
			}
		case "release":
			if st.Holder != nil && ev.By == st.Holder.Session && ev.Epoch == st.Epoch {
				st.Holder = nil
			}
		case "note":
			if st.Holder == nil || ev.By != st.Holder.Session || ev.Epoch != st.Epoch {
				continue
			}
			st.count(ev)
			if at.After(st.Seen) {
				st.Seen = at
			}
			if at.After(st.NoteAt) {
				st.NoteAt = at
			}
			if gone != nil {
				continue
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

// roleEvent is the event of a role that the op is, or nil.
func (o *op) roleEvent() *roleEvent {
	var b body
	if o.Kind != "comment" || json.Unmarshal([]byte(o.Body), &b) != nil {
		return nil
	}
	return b.Role
}

func (ev *roleEvent) entry(o *op, at time.Time) *taskv1.RoleEntry {
	e := &taskv1.RoleEntry{Kind: ev.Kind, Key: ev.Key, Text: ev.Text, Why: ev.Why, State: ev.State, BlockedOn: ev.BlockedOn,
		TaskId: ev.TaskID, By: ev.By, Name: ev.Name, Epoch: ev.Epoch, At: timestamppb.New(at), OpId: o.ID,
		Standing: ev.Standing, When: ev.When.proto(), Said: ev.Said, Scope: ev.Scope, ExpiresAt: expires(ev.ExpiresAt), Check: ev.Check}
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

// noControl refuses a control character, a newline included: a field is one printable run.
func noControl(field, s string) error {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return invalid("%s holds a control character", field)
	}
	return nil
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
	for field, v := range map[string]string{"session": h.Session, "holder_name": c.GetHolderName(), "node": c.GetNode(), "pane": c.GetPane()} {
		if err := noControl(field, v); err != nil {
			return nil, err
		}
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
func (rs *roleState) heldBy(now time.Time) string { return rs.heldByView(now, true) }

// heldByView is heldBy; without session it names the holder as its name only, for a caller
// that holds the read grant alone.
func (rs *roleState) heldByView(now time.Time, session bool) string {
	h := rs.Holder
	short := h.Session
	if len(short) > 8 {
		short = short[:8]
	}
	name := h.Name
	switch {
	case !session && name == "":
		name = "a session"
	case name == "":
		name = "session " + short
	case session:
		name += " (session " + short + ")"
	}
	return fmt.Sprintf("held by %s, alive %s", name, ago(now, rs.Seen))
}

// staleEpoch refuses a write whose epoch is not the role's. The epoch is required: it is the
// one the claim gave, in role.lease.epoch.
func staleEpoch(got int64, rs *roleState, now time.Time) error {
	return refusal(ruleRoleStale, fmt.Sprintf("epoch %d is not the role's, %d (send the epoch the claim returned): %s", got, rs.Epoch, rs.heldBy(now)))
}

// takeSeat makes h the holder in a write: epoch + 1, one claim or takeover op.
func (w *writer) takeSeat(id string, rs *roleState, h *roleHolder, event, reason, person, parent string, now time.Time) (token string, err error) {
	token, hash, err := mintToken()
	if err != nil {
		return "", err
	}
	if parent, err = w.resolveParent(id, rs, parent); err != nil {
		return "", err
	}
	ev := &roleEvent{Event: event, By: h.Session, Name: h.Name, Node: h.Node, Pane: h.Pane, Epoch: rs.Epoch + 1, Reason: reason, Person: person, Parent: parent}
	if rs.Holder != nil {
		ev.From = rs.Holder.Session
	}
	line := fmt.Sprintf("%s by %s, epoch %d", map[string]string{"claim": "claimed", "takeover": "taken over"}[event], h.Session, ev.Epoch)
	if reason != "" {
		line += ": " + reason
	}
	if _, err := w.append(id, "comment", &body{Text: line, Role: ev}); err != nil {
		return "", err
	}
	rs.Holder, rs.Epoch, rs.Seen, rs.Token, rs.Parent = h, ev.Epoch, now, hash, parent
	return token, w.saveRole(id, rs)
}

// roleParentDepth bounds the walk up a chain of parents, so a damaged log cannot loop it.
const roleParentDepth = 64

// parentOf reads the parent id of a request: empty, or a valid project/name.
func parentOf(req *taskv1.ClaimRoleRequest) (string, error) {
	p := strings.TrimSpace(req.GetParent())
	if p == "" {
		return "", nil
	}
	project, name, ok := strings.Cut(p, "/")
	if !ok {
		return "", invalid("parent %q is not a role id: write project/name", p)
	}
	return roleID(project, name)
}

// parentKept is the refusal to move a role. It names the parent the role has, which the request
// did not, so a detail names it too: the gateway judges an error by its details.
func parentKept(has, format string, a ...any) error {
	st := status.Convert(invalid(format, a...))
	if d, err := st.WithDetails(&taskv1.Refusal{TaskIds: []string{has}}); err == nil {
		st = d
	}
	return st.Err()
}

// resolveParent is the parent the role has after a claim that names parent (or none): the
// first parent given is kept and never moved, so a different one is refused; a new parent
// must be a role that exists and must not be this role or one below it.
func (w *writer) resolveParent(id string, rs *roleState, parent string) (string, error) {
	switch {
	case parent == "" || parent == rs.Parent:
		return rs.Parent, nil
	case rs.Parent != "":
		return "", parentKept(rs.Parent, "%s hangs under %s and is not moved: parent %s refused (a role keeps the parent of its first claim)", id, rs.Parent, parent)
	}
	for p, n := parent, 0; p != ""; n++ {
		if p == id {
			return "", invalid("parent %s of %s would make a cycle: %s is %s or below it", parent, id, parent, id)
		}
		if n >= roleParentDepth {
			return "", invalid("parent %s of %s is more than %d levels deep", parent, id, roleParentDepth)
		}
		up, err := w.roleState(p)
		if err != nil {
			return "", err
		}
		if up.Epoch == 0 {
			return "", invalid("parent %s does not exist: claim it before its children", p)
		}
		p = up.Parent
	}
	return parent, nil
}

// ClaimRole takes the role, renews the lease of its holder, or refuses.
func (st *Store) ClaimRole(ctx context.Context, req *taskv1.ClaimRoleRequest) (*taskv1.ClaimRoleResponse, error) {
	id, err := roleID(req.GetProject(), req.GetName())
	if err != nil {
		return nil, err
	}
	parent, err := parentOf(req)
	if err != nil {
		return nil, err
	}
	resp := &taskv1.ClaimRoleResponse{EntryKinds: slices.Clone(roleKinds)}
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
		case rs.tokenOK(req.GetToken()):
			if req.GetEpoch() != rs.Epoch {
				return staleEpoch(req.GetEpoch(), rs, now)
			}
			if parent != "" && parent != rs.Parent {
				if rs.Parent != "" {
					return parentKept(rs.Parent, "%s hangs under %s and is not moved: parent %s refused (a role keeps its first parent)", id, rs.Parent, parent)
				}
				// A role claimed with no parent may be given one by its holder at a renewal:
				// one op carries it, so it travels with the log.
				if _, err := w.resolveParent(id, rs, parent); err != nil {
					return err
				}
				ev := &roleEvent{Event: "parent", By: rs.Holder.Session, Epoch: rs.Epoch, Parent: parent, Person: who(ctx)}
				if _, err := w.append(id, "comment", &body{Text: "parent " + parent, Role: ev}); err != nil {
					return err
				}
				rs.Parent = parent
			}
			// Only the lease moves: a renewal is a row, never an op.
			rs.Seen, resp.Renewed = now, true
			renewed = roleView(id, rs, now)
			return w.saveRole(id, rs)
		case rs.live(now) && rs.Holder.Session == h.Session:
			return refusal(ruleRoleNotHolder, "the lease token is missing or wrong: "+rs.heldBy(now))
		case rs.live(now):
			return refusal(ruleRoleHeld, rs.heldBy(now))
		}
		reason := ""
		if rs.Holder != nil {
			reason, resp.TookOver = "lease expired", true
		}
		resp.Token, err = w.takeSeat(id, rs, h, "claim", reason, who(ctx), parent, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	if resp.Role = renewed; renewed == nil {
		// A renewal answers the holder and the lease; a new holder reads the log too.
		if resp.Role, err = st.role(ctx, id, nil, roleRead{full: true, token: resp.GetToken()}); err != nil {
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
	if err := noControl("reason", req.GetReason()); err != nil {
		return nil, err
	}
	parent, err := parentOf(c)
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
		resp.Token, err = w.takeSeat(id, rs, h, "takeover", reason, who(ctx), parent, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	if resp.Role, err = st.role(ctx, id, nil, roleRead{full: true, token: resp.GetToken()}); err != nil {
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
	if err := noControl("session", session); err != nil {
		return nil, err
	}
	err = st.write(ctx, func(w *writer) error {
		now := st.wall()
		rs, err := w.roleState(id)
		if err != nil || rs.Holder == nil {
			return err
		}
		if !rs.tokenOK(req.GetToken()) {
			return refusal(ruleRoleNotHolder, "only the holder may release, with its lease token: "+rs.heldBy(now))
		}
		if req.GetEpoch() != rs.Epoch {
			return staleEpoch(req.GetEpoch(), rs, now)
		}
		ev := &roleEvent{Event: "release", By: rs.Holder.Session, Epoch: rs.Epoch, Person: who(ctx)}
		if _, err := w.append(id, "comment", &body{Text: "released by " + rs.Holder.Session, Role: ev}); err != nil {
			return err
		}
		rs.Holder, rs.Token = nil, ""
		return w.saveRole(id, rs)
	})
	if err != nil {
		return nil, err
	}
	r, err := st.role(ctx, id, nil, roleRead{full: true}) // no lessons: the caller holds nothing now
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
		case !rs.tokenOK(req.GetToken()):
			return refusal(ruleRoleNotHolder, "the lease token is missing or wrong: "+rs.heldBy(now))
		case req.GetEpoch() != rs.Epoch:
			return staleEpoch(req.GetEpoch(), rs, now)
		case rs.Notes+rs.Lessons >= roleEntriesMax:
			// The counts only go up, so no claim or release makes room. InvalidArgument, unlike
			// the other role rules: a client that hands a role over leaves out a line refused
			// so and goes on to the release; on any other code it stops and tries again.
			return refused(codes.InvalidArgument, &taskv1.Refusal{Guard: ruleRoleFull,
				Message: fmt.Sprintf("the log of %s is full: it holds %d lines and takes at most %d", id, rs.Notes+rs.Lessons, roleEntriesMax)})
		}
		// The log names the holder as the role has it, whatever label the call carried.
		ev.By, ev.Name, ev.Epoch = rs.Holder.Session, rs.Holder.Name, rs.Epoch
		switch {
		case ev.Key != "" || ev.Kind == "drop":
		case ev.Kind == entryLesson:
			if ev.Key, err = lessonKey(); err != nil {
				return err
			}
		default:
			ev.Key = fmt.Sprintf("%s-%d", ev.Kind, max(rs.Notes, rs.Auto)+1)
		}
		ev.Person = who(ctx)
		line := ev.Kind + " " + ev.Key
		if ev.Text != "" && ev.Kind != entryLesson { // a lesson's words stand in one place
			line += ": " + ev.Text
		}
		if written, err = w.append(id, "comment", &body{Text: line, Role: ev}); err != nil {
			return err
		}
		rs.count(ev)
		rs.Seen, rs.NoteAt = now, now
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
	for field, v := range map[string]string{"session": ev.By, "kind": ev.Kind, "state": ev.State, "key": req.GetKey(), "text": req.GetText(), "why": req.GetWhy(),
		"blocked_on": req.GetBlockedOn(), "task_id": req.GetTaskId(), "standing": req.GetStanding(), "said": req.GetSaid(), "scope": req.GetScope(), "check": req.GetCheck()} {
		if err := noControl(field, v); err != nil {
			return nil, false, err
		}
	}
	for _, v := range slices.Concat(req.GetWhen().GetFiles(), req.GetWhen().GetCommands(), req.GetWhen().GetTools()) {
		if err := noControl("when", v); err != nil {
			return nil, false, err
		}
	}
	for _, r := range req.GetRefs() {
		for _, v := range []string{r.GetKind(), r.GetRef(), r.GetTitle()} {
			if err := noControl("a reference", v); err != nil {
				return nil, false, err
			}
		}
	}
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
	if n := utf8.RuneCountInString(strings.TrimSpace(req.GetText())); ev.Kind == entryLesson && n > lessonTextMax {
		return nil, false, invalid("a lesson's text is at most %d characters, this is %d", lessonTextMax, n)
	}
	textMax := roleTextMax
	if ev.Kind == entryLesson {
		textMax = lessonTextMax
	}
	field(&ev.Text, req.GetText(), textMax)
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
	m, err := lessonFields(ev, req)
	return ev, hit || m, err
}

// GetRole reads the role in full: who holds it and the log folded, with the lessons only for
// the holder's token or include_private.
func (st *Store) GetRole(ctx context.Context, req *taskv1.GetRoleRequest) (*taskv1.GetRoleResponse, error) {
	return st.getRole(ctx, req, true)
}

// getRole is GetRole; with full false it answers the restricted view of a caller that holds
// the read grant only: the holder's name, the epoch and the lease times.
func (st *Store) getRole(ctx context.Context, req *taskv1.GetRoleRequest, full bool) (*taskv1.GetRoleResponse, error) {
	id, err := roleID(req.GetProject(), req.GetName())
	if err != nil {
		return nil, err
	}
	var sum string
	r, err := st.role(ctx, id, &sum, roleRead{full: full, token: req.GetToken(), private: req.GetIncludePrivate()})
	if err != nil {
		return nil, err
	}
	if r.Children, err = st.roleChildren(ctx, id, req.GetSubtree()); err != nil {
		return nil, err
	}
	return &taskv1.GetRoleResponse{Role: r, Summary: sum}, nil
}

// roleChildren answers the roles under id: its direct children, or with subtree every
// descendant in tree order (siblings by id). It reads the lease rows, one scan of the few
// rows that name a parent, never the op log. A role imported with no row shows once it is
// next claimed.
func (st *Store) roleChildren(ctx context.Context, id string, subtree bool) ([]*taskv1.RoleChild, error) {
	rows, err := st.db.QueryContext(ctx, `SELECT key, value FROM schema_info WHERE key LIKE ? AND value LIKE '%"parent":"%' ORDER BY key`, keyRolePrefix+"%")
	if err != nil {
		return nil, err
	}
	byParent := map[string][]string{}
	states := map[string]*roleState{}
	for rows.Next() {
		var key, raw string
		if err := rows.Scan(&key, &raw); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		var rs roleState
		if json.Unmarshal([]byte(raw), &rs) != nil || rs.Parent == "" {
			continue
		}
		cid := strings.TrimPrefix(key, keyRolePrefix)
		byParent[rs.Parent], states[cid] = append(byParent[rs.Parent], cid), &rs
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(byParent[id]) == 0 {
		return nil, err
	}
	now := st.wall()
	var out []*taskv1.RoleChild
	var walk func(parent string, depth int32)
	walk = func(parent string, depth int32) {
		for _, cid := range byParent[parent] {
			out = append(out, childView(cid, states[cid], depth, now))
			if subtree && depth < roleParentDepth {
				walk(cid, depth+1)
			}
		}
	}
	walk(id, 1)
	return out, nil
}

func childView(id string, rs *roleState, depth int32, now time.Time) *taskv1.RoleChild {
	v := roleView(id, rs, now)
	c := &taskv1.RoleChild{Project: v.Project, Name: v.Name, Role: id, Parent: rs.Parent, HolderName: v.GetHolder().GetName(), Live: v.Live, Lease: v.Lease, Depth: depth}
	if !rs.NoteAt.IsZero() {
		c.LastNoteAt = timestamppb.New(rs.NoteAt)
	}
	return c
}

// role reads a role outside a write; summary, when not nil, gets a sentence for a person.
func (st *Store) role(ctx context.Context, id string, summary *string, read roleRead) (*taskv1.Role, error) {
	ops, err := st.ops(ctx, roleOpsQuery, id)
	if err != nil {
		return nil, err
	}
	now := st.wall()
	f := foldRole(ops, now)
	rs := f.state
	if raw, err := st.info(ctx, keyRolePrefix+id); err != nil {
		return nil, err
	} else if raw != "" {
		var row roleState
		if err := json.Unmarshal([]byte(raw), &row); err == nil && row.Epoch >= rs.Epoch {
			rs = &row
		}
	}
	out := roleView(id, rs, now)
	out.Ops, out.Conflict = int32(f.ops), f.conflict
	if read.full {
		out.ForgottenInFileSince = st.owedSince()
	}
	lessons := read.full && (read.private || rs.tokenOK(read.token))
	for _, k := range slices.SortedFunc(maps.Keys(f.entries), func(a, b string) int { return f.order[a] - f.order[b] }) {
		switch e := f.entries[k]; {
		case e.GetKind() == entryLesson && !lessons:
			out.LessonsWithheld++
		case read.full:
			out.Entries = append(out.Entries, e)
		}
	}
	if !read.full {
		out.Restricted = true
		if h := out.Holder; h != nil {
			out.Holder = &taskv1.RoleHolder{Name: h.GetName(), Since: h.GetSince()}
		}
		if out.Conflict != nil {
			out.Conflict = &taskv1.RoleConflict{Epoch: out.Conflict.GetEpoch()}
		}
	}
	if summary != nil {
		switch {
		case rs.Holder == nil && rs.Epoch == 0:
			*summary = id + " has never been claimed"
		case rs.Holder == nil:
			*summary = id + " is free (released), epoch " + fmt.Sprint(rs.Epoch)
		case rs.live(now):
			*summary = id + " is " + rs.heldByView(now, read.full) + fmt.Sprintf(", epoch %d, hop %d", rs.Epoch, rs.hop())
		default:
			*summary = id + " has a lapsed lease: " + rs.heldByView(now, read.full) + "; a claim takes it"
		}
		if out.Conflict != nil {
			*summary += fmt.Sprintf("; CONFLICT: two holders at epoch %d", out.Conflict.GetEpoch())
		}
	}
	return out, nil
}

// roleView is the role as its lease says, with no log: what a renewal answers.
func roleView(id string, rs *roleState, now time.Time) *taskv1.Role {
	project, name, _ := strings.Cut(id, "/")
	out := &taskv1.Role{Project: project, Name: name, Role: id, Parent: rs.Parent, Hop: rs.hop(), Live: rs.live(now), Lease: &taskv1.RoleLease{Epoch: rs.Epoch}}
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
	fields := []string{ev.By, ev.Name, ev.Node, ev.Pane, ev.From, ev.Reason, ev.Person, ev.Kind, ev.Key, ev.Text, ev.Why, ev.State, ev.BlockedOn, ev.TaskID,
		ev.Standing, ev.Said, ev.Scope, ev.Check, ev.Salt}
	for _, l := range ev.When.lists() {
		fields = append(fields, l...)
	}
	for _, r := range ev.Refs {
		fields = append(fields, r.Kind, r.Ref, r.Title)
	}
	for _, v := range fields {
		if strings.ContainsFunc(v, unicode.IsControl) {
			return errors.New("a role event holds a control character")
		}
	}
	return errors.Join(checkLesson(ev), checkForgets(ev))
}

// reconcileRoles keeps a lease row whose epoch is the fold's or later, with the token hash
// it holds, and drops one the imported ops have left behind: the ops then decide.
func (st *Store) reconcileRoles(ctx context.Context) error {
	rows, err := st.db.QueryContext(ctx, `SELECT key, value FROM schema_info WHERE key LIKE ?`, keyRolePrefix+"%")
	if err != nil {
		return err
	}
	type kept struct{ key, value string }
	var all []kept
	for rows.Next() {
		var k kept
		if err := rows.Scan(&k.key, &k.value); err != nil {
			return errors.Join(err, rows.Close())
		}
		all = append(all, k)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	now := st.wall()
	for _, k := range all {
		ops, err := st.ops(ctx, roleOpsQuery, strings.TrimPrefix(k.key, keyRolePrefix))
		if err != nil {
			return err
		}
		var row roleState
		if json.Unmarshal([]byte(k.value), &row) == nil && row.Epoch >= foldRole(ops, now).state.Epoch {
			continue
		}
		if err := st.setInfo(ctx, st.db.DB, k.key, ""); err != nil {
			return err
		}
	}
	return nil
}
