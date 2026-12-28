package task

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
)

// Format names the export format; Import takes no other.
const Format = "ahto.task.v1"

// maxAhead is how far past this node's wall clock an imported op may be dated.
const maxAhead = 5 * time.Minute

// Export answers the whole op log, oldest first, without the lessons of the roles unless the
// call asks for them: the answer says how many it left out.
func (st *Store) Export(ctx context.Context, req *taskv1.ExportRequest) (*taskv1.ExportResponse, error) {
	ops, err := st.ops(ctx, `SELECT `+opColumns+` FROM task_ops WHERE `+taskOps+` ORDER BY hlc, peer_id, seq`)
	if err != nil {
		return nil, err
	}
	ex := &taskv1.TaskExport{Format: Format, PeerId: st.PeerID(), ExportedAt: timestamppb.Now()}
	resp := &taskv1.ExportResponse{Export: ex}
	ex.Ops, resp.LessonsWithheld = opsProto(ops, req.GetIncludePrivate())
	return resp, nil
}

// Import adds the ops of an export that the store does not have, then works the tree
// out again from the whole log. Every op is checked first: its op_id must be the hash
// of its fields, so a changed op is refused, not merged.
func (st *Store) Import(ctx context.Context, req *taskv1.ImportRequest) (*taskv1.ImportResponse, error) {
	ex := req.GetExport()
	if ex == nil {
		return nil, invalid("export is empty")
	}
	if ex.GetFormat() != Format {
		return nil, invalid("export format %q is not %s; Import reads only what Export writes", ex.GetFormat(), Format)
	}
	ops := make([]*op, 0, len(ex.GetOps()))
	// The whole import is refused when one op is dated ahead of this node's wall clock, whatever
	// its kind, before anything is stored and before the clock observes it: a date in the future
	// could otherwise carry the node's own clock with it, and a partial import would split one
	// node's ops. The wall clock is the measure, not the log's clock, which an earlier import
	// may already have moved.
	now := st.wall()
	horizon := now.Add(maxAhead)
	for i, p := range ex.GetOps() {
		o := opFrom(p)
		if err := checkOp(o); err != nil {
			return nil, invalid("op %d (%s): %v", i, o.ID, err)
		}
		if at := hlcTime(o.HLC); at.After(horizon) {
			return nil, invalid("op %d (%s) is dated %s, more than %s ahead of this node's clock (%s): nothing was imported", i, o.ID, at.Format(time.RFC3339), maxAhead, now.UTC().Format(time.RFC3339))
		}
		ops = append(ops, o)
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	have := map[string]bool{}
	ids, err := queryIDs(ctx, st.db.DB, `SELECT op_id FROM task_ops`)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		have[id] = true
	}
	resp := &taskv1.ImportResponse{}
	ops, leftOut, shadowed, err := st.planForgets(ctx, ops, have)
	if err != nil {
		return nil, err
	}
	resp.LeftOut = leftOut
	var add [][]any
	var latest string
	forgets, own := false, false
	for _, o := range ops {
		if have[o.ID] {
			resp.Skipped++
			continue
		}
		have[o.ID] = true
		resp.Added++
		add = append(add, o.values(json.RawMessage(o.Body)))
		latest = max(latest, o.HLC)
		forgets = forgets || o.forgetEvent() != nil
		own = own || o.Peer == st.peer
	}
	if len(add) > 0 {
		// The appender is not transactional: the marker makes Open finish the rebuild
		// should the process stop half way.
		if err := st.setInfo(ctx, st.db.DB, keyRebuild, "1"); err != nil {
			return nil, err
		}
		for _, id := range shadowed {
			if _, err := st.db.ExecContext(ctx, `DELETE FROM task_ops WHERE op_id = ?`, id); err != nil {
				return nil, err
			}
		}
		if _, err := st.db.AppendRows(ctx, "", "task_ops", add); err != nil {
			return nil, err
		}
		if own {
			seq, taken, err := st.numbers(ctx, st.peer)
			if err != nil {
				return nil, err
			}
			st.seq, st.taken = seq, taken
		}
		st.clock.observe(latest)
		if forgets {
			if err := st.applyForgets(ctx); err != nil {
				return nil, err
			}
		}
		if err := st.rebuild(ctx); err != nil {
			return nil, err
		}
		if err := st.reconcileRoles(ctx); err != nil {
			return nil, err
		}
		st.changed.Notify()
	}
	var n int
	if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM tasks WHERE NOT deleted`).Scan(&n); err != nil {
		return nil, err
	}
	resp.Tasks = int32(n)
	return resp, nil
}

var (
	opKinds   = []string{"create", "set", "move", "state", "link", "unlink", "comment", "delete"}
	states    = []string{"backlog", "ready", "doing", "review", "done", "dropped"}
	linkKinds = []string{"depends_on", "relates", "duplicates"}
)

// checkOp checks an imported op: its fields, its hash, and a body the tables take.
func checkOp(o *op) error {
	if err := checkScope(o); err != nil {
		return err
	}
	if o.Scope != "" {
		// No v3 writer exists, and nothing here derives a scope from the log or checks
		// network and prev_hash, so a claimed scope would be taken on trust (RFC 0066).
		return fmt.Errorf("%w: v3 import comes with the chain checks", errBadScope)
	}
	switch {
	case o.Peer == "" || o.Task == "" || o.Seq < 1:
		return errors.New("peer_id, task_id and seq are needed")
	case !slices.Contains(opKinds, o.Kind):
		return fmt.Errorf("kind %q is not an op kind", o.Kind)
	case !validHLC(o.HLC):
		return fmt.Errorf("hlc %q is not an hlc", o.HLC)
	case o.forgottenBy() != "":
		// Its id no longer proves it: planForgets asks its forget event, once all ops are read.
		if o.Kind != "comment" || !strings.Contains(o.Task, "/") || !opID(o.ID) {
			return errors.New("only a note of a role can be forgotten")
		}
		return nil
	case o.hash() != o.ID:
		return errors.New("op_id is not the hash of its fields; the op was changed")
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, []byte(o.Body)); err != nil {
		return fmt.Errorf("body is not JSON: %w", err)
	}
	if compact.String() != o.Body {
		return errors.New("body is not compact JSON")
	}
	var b body
	if err := json.Unmarshal([]byte(o.Body), &b); err != nil {
		return fmt.Errorf("body: %w", err)
	}
	switch o.Kind {
	case "create", "state":
		if !slices.Contains(states, b.State) {
			return fmt.Errorf("state %q is not a state", b.State)
		}
	case "link", "unlink":
		if !slices.Contains(linkKinds, b.LinkKind) || b.ToID == "" {
			return fmt.Errorf("link kind %q or to_id %q is not one", b.LinkKind, b.ToID)
		}
	case "comment":
		if b.Role != nil {
			if b.Role.Event == eventForget {
				if err := checkForgetBody(o, &b); err != nil {
					return err
				}
			}
			return checkRoleEvent(b.Role)
		}
	}
	for _, d := range []*string{b.StartOn, b.DueOn} {
		if d != nil && *d != "" {
			if _, err := time.Parse(time.DateOnly, *d); err != nil {
				return fmt.Errorf("day %q is not one", *d)
			}
		}
	}
	return nil
}

func validHLC(s string) bool {
	_, _, ok := parseHLC(s)
	return ok
}
