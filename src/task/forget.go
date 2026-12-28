package task

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	taskv1 "github.com/inorbithr/ahto/sdk/go/ahto/task/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Forgetting (atlas/rfc/0068, "Forgetting"): a forget event names every note of a role that has
// one key, and the body of each becomes a marker without its words. The event carries what the
// fold needs of each, so a role's record adds up to the same without them.

const (
	eventForget = "forget"
	// forgetMax is how many notes one forget event names; a key with more gets several events.
	forgetMax = 500

	markerStart, markerEnd = `{"forgotten":"`, `"}`

	// keyRewrite is the schema_info key that says since when the file may still hold words
	// that were forgotten.
	keyRewrite = "task_rewrite"
)

// ErrNoKey says that a peer id holds no key, so nobody can check what it signed.
var ErrNoKey = errors.New("the peer id holds no key")

// forgotten is one note in a forget event: what a marker no longer proves, and what the fold
// needs. Its task is the event's own.
type forgotten struct {
	ID    string `json:"id"`
	Peer  string `json:"peer"`
	Seq   int64  `json:"seq"`
	HLC   string `json:"hlc"`
	Entry string `json:"entry"` // the note's kind in the record, such as decision
	By    string `json:"by"`
	Epoch int64  `json:"epoch"`
}

func forgottenOf(o *op, ev *roleEvent) forgotten {
	return forgotten{ID: o.ID, Peer: o.Peer, Seq: o.Seq, HLC: o.HLC, Entry: ev.Kind, By: ev.By, Epoch: ev.Epoch}
}

// note is the note a marker stands for, without its words and its key.
func (n *forgotten) note() *roleEvent {
	return &roleEvent{Event: "note", By: n.By, Epoch: n.Epoch, Kind: n.Entry}
}

func opID(s string) bool {
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == 32 && s == strings.ToLower(s)
}

func marker(forget string) string { return markerStart + forget + markerEnd }

// forgottenBy is the id of the forget event when the op is a marker, and "" when it is not.
func (o *op) forgottenBy() string {
	id, ok := strings.CutPrefix(o.Body, markerStart)
	if !ok {
		return ""
	}
	if id, ok = strings.CutSuffix(id, markerEnd); !ok || !opID(id) {
		return ""
	}
	return id
}

// naming is one note as one forget event names it.
type naming struct {
	forget *op
	note   *forgotten
}

// forgetEvent is the op's event when it is a forget, or nil. It looks before it decodes:
// checkForgetBody holds an import to this spelling.
func (o *op) forgetEvent() *roleEvent {
	if !strings.Contains(o.Body, `"forgets":[`) {
		return nil
	}
	if ev := o.roleEvent(); ev != nil && ev.Event == eventForget {
		return ev
	}
	return nil
}

// names are the notes that forget events name, by the note's id.
type names map[string][]naming

func (ns *names) add(o *op, ev *roleEvent) {
	if *ns == nil {
		*ns = names{}
	}
	for i := range ev.Forgets {
		n := &ev.Forgets[i]
		(*ns)[n.ID] = append((*ns)[n.ID], naming{o, n})
	}
}

func namings(events []*op) names {
	var ns names
	for _, o := range events {
		if ev := o.forgetEvent(); ev != nil {
			ns.add(o, ev)
		}
	}
	return ns
}

// of is what the marker o's own event says about it; false when that event is not there.
func (ns names) of(o *op) (naming, bool) {
	if ns == nil {
		return naming{}, false
	}
	by := o.forgottenBy()
	for _, n := range ns[o.ID] {
		if n.forget.ID == by {
			return n, true
		}
	}
	return naming{}, false
}

// marked is the note the marker o stands for, or nil when no event gives it.
func (ns names) marked(o *op) *forgotten {
	n, _ := ns.of(o)
	return n.note
}

// checkForgets is what checkRoleEvent asks of the notes an event names.
func checkForgets(ev *roleEvent) error {
	if ev.Event != eventForget {
		if len(ev.Forgets) > 0 {
			return errors.New("only a forget event names notes to forget")
		}
		return nil
	}
	if len(ev.Forgets) == 0 || len(ev.Forgets) > forgetMax {
		return fmt.Errorf("a forget event names 1 to %d notes, not %d", forgetMax, len(ev.Forgets))
	}
	seen := make(map[string]bool, len(ev.Forgets))
	for i := range ev.Forgets {
		n := &ev.Forgets[i]
		switch {
		case !opID(n.ID) || seen[n.ID]:
			return fmt.Errorf("a forget event names %q, which is no op id or twice there", n.ID)
		case n.Peer == "" || n.Seq < 1 || !validHLC(n.HLC) || n.By == "" || n.Epoch < 0 || !slices.Contains(roleKinds, n.Entry):
			return fmt.Errorf("a forget event does not say what %s was", n.ID)
		}
		seen[n.ID] = true
	}
	return nil
}

// checkForgetBody holds an imported forget event to ahto's own spelling: JSON names are read in
// any case, and an event written in another way would not be found in the log.
func checkForgetBody(o *op, b *body) error {
	raw, err := json.Marshal(b)
	if err == nil && string(raw) != o.Body {
		err = errors.New("a forget event is not spelled as ahto writes it")
	}
	return err
}

// fits says whether a note, whole or a marker, is what the forget event says it was.
func (n naming) fits(o *op) bool {
	if o.Task != n.forget.Task || o.Kind != "comment" || o.Scope != "" || o.Peer != n.note.Peer || o.Seq != n.note.Seq || o.HLC != n.note.HLC {
		return false
	}
	if o.forgottenBy() != "" {
		return true
	}
	ev := o.roleEvent()
	return ev != nil && ev.Event == "note" && forgottenOf(o, ev) == *n.note
}

// forgets is the forget event that takes the words of the whole op o here, false when none does.
// Its signer wrote the op, or it is this node's own event. The op's own author decides, not the
// one the event claims: anybody can sign an event that names somebody else's op. And what it says
// must be true: the op proves itself by its hash, so a false event does nothing to it.
func (st *Store) forgets(ns names, o *op) (naming, bool) {
	for _, n := range ns[o.ID] {
		if (n.forget.Peer == st.peer || n.forget.Peer == o.Peer) && n.fits(o) {
			return n, true
		}
	}
	return naming{}, false
}

// proved says whether an imported marker can be taken. Its hash proves nothing any more, so its
// event must say the same, and be this node's own or, with the marker's signature, its author's.
func (st *Store) proved(ns names, o *op) bool {
	n, ok := ns.of(o)
	return ok && n.fits(o) && (n.forget.Peer == st.peer || n.forget.Peer == o.Peer && st.checkSig(o) == nil)
}

// checkSig checks an op's signature against the key its peer id holds.
func (st *Store) checkSig(o *op) error {
	if st.verify == nil {
		return ErrNoKey
	}
	return st.verify(o.Peer, []byte(o.ID), o.Sig)
}

// blank puts the marker of the forget event in the place of each note's body.
func blank(ctx context.Context, x execer, forget *op, ids []string) error {
	args := make([]any, 0, len(ids)+2)
	args = append(args, marker(forget.ID), forget.Task)
	for _, id := range ids {
		args = append(args, id)
	}
	_, err := x.ExecContext(ctx, `UPDATE task_ops SET body = ? WHERE task_id = ? AND op_id IN (?`+strings.Repeat(`, ?`, len(ids)-1)+`)`, args...)
	return err
}

// markRewrite notes since when the file may hold forgotten words; an earlier time stays.
func (st *Store) markRewrite(ctx context.Context, x execer) error {
	_, err := x.ExecContext(ctx, `INSERT INTO schema_info (key, value, updated_at) VALUES (?, ?, current_timestamp) ON CONFLICT DO NOTHING`,
		keyRewrite, st.wall().UTC().Format(time.RFC3339))
	return err
}

// rewriteOwed writes the file anew when words were forgotten since it last was: DuckDB leaves
// the bytes of a changed row in the file. Open calls it, with the file's lock held and before
// anything else uses the store. The mark goes only after a rewrite that worked, so a stop or a
// failure in between means that the next start does it; a failure is a warning. Its error means
// that the file cannot be opened again.
func (st *Store) rewriteOwed(ctx context.Context, file duckdb.StoreFile) error {
	since, err := st.info(ctx, keyRewrite)
	if err != nil {
		return errors.Join(err, st.db.Close())
	}
	if since == "" {
		return nil
	}
	defer func() { st.readOwed(ctx) }() // st.db may be another one by then
	start := time.Now()
	db, err := file.RewriteAtStart(ctx, st.db)
	if db == nil {
		return err
	}
	st.db = db
	if err == nil {
		err = st.setInfo(ctx, db.DB, keyRewrite, "")
	}
	if err != nil {
		log.Warn().Err(err).Str("since", since).Msg("task store: the file could not be written anew, so it may still hold words that were forgotten; the next start tries again")
		return nil
	}
	log.Info().Str("since", since).Dur("took", time.Since(start)).Msg("task store: written anew, the forgotten words are out of the file")
	return nil
}

// readOwed takes over what the mark says, after every write of it. That write is done, so a
// failure here is a warning: the caller would take an error for a forget that did not happen.
func (st *Store) readOwed(ctx context.Context) {
	since, err := st.info(context.WithoutCancel(ctx), keyRewrite)
	var at *time.Time
	if err == nil && since != "" {
		var t time.Time
		t, err = time.Parse(time.RFC3339, since)
		at = &t
	}
	if err != nil {
		log.Warn().Err(err).Msg("task store: since when forgotten words wait in the file could not be read")
		return
	}
	st.owed.Store(at)
}

func (st *Store) owedSince() *timestamppb.Timestamp {
	if at := st.owed.Load(); at != nil {
		return timestamppb.New(*at)
	}
	return nil
}

// ForgetRoleNotes forgets the notes of a role that have a key. The gateway lets only the admin
// grant set include_private (protocol.AsksPrivate).
func (st *Store) ForgetRoleNotes(ctx context.Context, req *taskv1.ForgetRoleNotesRequest) (*taskv1.ForgetRoleNotesResponse, error) {
	gone, err := st.forgetKey(ctx, req.GetProject(), req.GetName(), req.GetKey(), req.GetToken(), req.GetEpoch(), req.GetIncludePrivate())
	if err != nil {
		return nil, err
	}
	out := &taskv1.ForgetRoleNotesResponse{InFileSince: st.owedSince()}
	for _, kind := range slices.Sorted(maps.Keys(gone)) {
		out.Forgotten += gone[kind]
		out.Kinds = append(out.Kinds, &taskv1.RoleKindCount{Kind: kind, Count: gone[kind]})
	}
	return out, nil
}

// forgetKey forgets every note of a role that has the key, whatever its kind and whichever node
// wrote it, and answers how many went, by kind. The holder's token or the admin grant is needed.
func (st *Store) forgetKey(ctx context.Context, project, name, key, token string, epoch int64, admin bool) (map[string]int32, error) {
	id, err := roleID(project, name)
	if err != nil {
		return nil, err
	}
	if key = strings.TrimSpace(key); key == "" { // as NoteRole keeps it
		return nil, invalid("key is empty: a forget takes the key whose notes go")
	}
	var gone map[string]int32
	err = st.write(ctx, func(w *writer) error {
		now := st.wall()
		rs, err := w.roleState(id)
		if err != nil {
			return err
		}
		by := "admin"
		switch {
		case token == "" && admin: // a token that is given must be right: this cannot be undone
		case rs.Holder == nil:
			return refusal(ruleRoleNotHolder, "nobody holds "+id+": claim it first, or forget with the admin grant")
		case !rs.tokenOK(token):
			return refusal(ruleRoleNotHolder, "a forget needs the lease token or the admin grant: "+rs.heldBy(now))
		case epoch != rs.Epoch:
			return staleEpoch(epoch, rs, now)
		default:
			by = rs.Holder.Session
		}
		ops, err := opsOf(ctx, w.tx, roleOpsQuery, id)
		if err != nil {
			return err
		}
		var notes []forgotten
		gone = map[string]int32{}
		for _, o := range ops {
			if ev := o.roleEvent(); ev != nil && ev.Event == "note" && ev.Key == key {
				notes = append(notes, forgottenOf(o, ev))
				gone[ev.Kind]++
			}
		}
		if len(notes) == 0 {
			return status.Errorf(codes.NotFound, "%s has no note with this key", id)
		}
		for part := range slices.Chunk(notes, forgetMax) {
			// Neither a note nor a renewal: the lease row is not written (foldRole does the same).
			o, err := w.append(id, "comment", &body{Text: fmt.Sprintf("forgot %d", len(part)), Role: &roleEvent{Event: eventForget, By: by, Epoch: rs.Epoch, Person: who(ctx), Forgets: part}})
			if err != nil {
				return err
			}
			ids := make([]string, len(part))
			for i := range part {
				ids[i] = part[i].ID
			}
			if err := blank(ctx, w.tx, o, ids); err != nil {
				return err
			}
		}
		return st.markRewrite(ctx, w.tx)
	})
	if err != nil {
		return nil, err
	}
	st.readOwed(ctx)
	return gone, nil
}

const forgetOpsQuery = `SELECT ` + opColumns + ` FROM task_ops WHERE kind = 'comment' AND CAST(body AS VARCHAR) LIKE '%"event":"forget"%'`

// planForgets works out what the forget events of the store and of an import do to the import's
// ops, and changes those: a note that one takes the words of becomes its marker. An event that
// nobody can check and a marker that is not proved are left out and counted. They never refuse
// the import: whoever wrote a file may lie about notes, and a store that took such a note must
// still make exports that others can read. have says which ids are here; an id that a marker
// took from another op is taken out of it and answered in shadowed.
func (st *Store) planForgets(ctx context.Context, ops []*op, have map[string]bool) (keep []*op, leftOut int32, shadowed []string, err error) {
	events, err := st.ops(ctx, forgetOpsQuery)
	if err != nil {
		return nil, 0, nil, err
	}
	markers, err := st.ops(ctx, `SELECT `+opColumns+` FROM task_ops WHERE CAST(body AS VARCHAR) LIKE '{"forgotten":"%'`)
	if err != nil {
		return nil, 0, nil, err
	}
	// A whole op proves its id by its hash, a marker proves nothing of it. So the whole op stands
	// where a marker's event says something else, in this import and in the store.
	whole := map[string]*op{}
	for _, o := range ops {
		if o.forgottenBy() == "" {
			whole[o.ID] = o
		}
	}
	ns := namings(events)
	for _, m := range markers {
		if o := whole[m.ID]; o != nil {
			if n, ok := ns.of(m); !ok || !n.fits(o) {
				delete(have, m.ID)
				shadowed = append(shadowed, m.ID)
			}
		}
	}
	unproved := map[*op]bool{} // not by id: the same event may stand there twice, once with a wrong signature
	for _, o := range ops {
		if have[o.ID] {
			continue
		}
		if ev := o.forgetEvent(); ev != nil {
			if st.checkSig(o) != nil {
				unproved[o] = true
			} else {
				ns.add(o, ev)
			}
		}
	}
	for _, o := range ops {
		isMarker := o.forgottenBy() != ""
		switch {
		case have[o.ID]:
		case isMarker && whole[o.ID] != nil:
			continue // the whole op is in this import too
		case unproved[o] || isMarker && !st.proved(ns, o):
			leftOut++
			continue
		case !isMarker:
			if n, ok := st.forgets(ns, o); ok {
				o.Body = marker(n.forget.ID)
			}
		}
		keep = append(keep, o)
	}
	return keep, leftOut, shadowed, nil
}

// applyForgets blanks the stored notes that a forget event takes the words of, after an import or
// after a stop in the middle of one.
func (st *Store) applyForgets(ctx context.Context) error {
	events, err := st.ops(ctx, forgetOpsQuery)
	if err != nil || len(events) == 0 {
		return err
	}
	ns := namings(events)
	roles := map[string]bool{}
	for _, o := range events {
		roles[o.Task] = true
	}
	todo := map[*op][]string{}
	for role := range roles {
		ops, err := st.ops(ctx, roleOpsQuery, role)
		if err != nil {
			return err
		}
		for _, o := range ops {
			if o.forgottenBy() != "" {
				continue
			}
			if n, ok := st.forgets(ns, o); ok {
				todo[n.forget] = append(todo[n.forget], o.ID)
			}
		}
	}
	tx, err := st.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for forget, ids := range todo {
		if err := blank(ctx, tx, forget, ids); err != nil {
			return err
		}
	}
	// Set even when nothing was left to blank: a stop may have come after an earlier try.
	if err := st.markRewrite(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	st.readOwed(ctx)
	return nil
}
