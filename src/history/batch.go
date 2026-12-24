package history

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	appender "github.com/duckdb/duckdb-go/v2"
	"github.com/rs/zerolog/log"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/inorbithr/ahto/sdk/go/ahto/history/v1"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/secscan"
)

// The limits of a request (GetHistoryStatus reports them).
const (
	MaxBatchBytes  = 4 << 20
	MaxBatchEvents = 512
	MaxBatchParts  = 256
	MaxPartBytes   = 2 << 20
	MaxHasDigests  = 4096
	maxEventParts  = 4096
	maxID          = 128
	maxText        = 4096
	maxKind        = 32
	maxProgram     = 64
	maxName        = 256 // tool, model and source
	maxTitle       = 256
)

// newPart is a part of the batch, checked and compressed before the store is locked.
type newPart struct {
	digest []byte
	frame  []byte
	raw    int
	refuse pb.HistoryReason
	no     int64 // set under the lock when the part is new
	used   bool  // an accepted event of the batch names it
	only   bool  // a refused event names it
}

// newEvent is an event of the batch that passed the checks that need no store.
type newEvent struct {
	e      *pb.HistoryEvent
	held   bool // a secret in a text field: kept without them
	refuse pb.HistoryReason
}

func validID(s string) bool {
	if s == "" || len(s) > maxID {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == ':', c == '-':
		default:
			return false
		}
	}
	return true
}

// texts are the event's text fields, in the order of the table's columns.
func texts(e *pb.HistoryEvent) [16]string {
	return [16]string{e.GetProgram(), e.GetModel(), e.GetThread(), e.GetParent(), e.GetProject(), e.GetKind(), e.GetWho(), e.GetWhom(), e.GetTool(), e.GetFile(), e.GetCommand(), e.GetText(), e.GetError(), e.GetCall(), e.GetRef(), e.GetSource()}
}

// check is what can be said of an event without the store. buf is reused for the scan.
func check(e *pb.HistoryEvent, buf *[]byte) newEvent {
	ev := newEvent{e: e}
	if !validID(e.GetId()) || !validID(e.GetSessionId()) {
		ev.refuse = pb.HistoryReason_HISTORY_REASON_BAD_ID
		return ev
	}
	if len(e.GetKind()) > maxKind || len(e.GetProgram()) > maxProgram || max(len(e.GetTool()), len(e.GetModel()), len(e.GetSource())) > maxName || len(e.GetParts()) > maxEventParts || len(e.GetWithheldSlots()) != len(e.GetWithheldReasons()) {
		ev.refuse = pb.HistoryReason_HISTORY_REASON_FIELD_TOO_LARGE
		return ev
	}
	for _, d := range e.GetParts() {
		if len(d) != 0 && len(d) != sha256.Size {
			ev.refuse = pb.HistoryReason_HISTORY_REASON_BAD_REFERENCE
			return ev
		}
	}
	b := (*buf)[:0]
	for _, s := range texts(e) {
		if len(s) > maxText {
			ev.refuse = pb.HistoryReason_HISTORY_REASON_FIELD_TOO_LARGE
			return ev
		}
		if s != "" {
			b = append(append(b, s...), '\n')
		}
	}
	*buf = b
	ids := len(b)
	b = append(append(append(b, e.GetId()...), '\n'), e.GetSessionId()...)
	*buf = b
	if secscan.HasSecret(b) {
		if secscan.HasSecret(b[ids:]) {
			ev.refuse = pb.HistoryReason_HISTORY_REASON_SECRET_FOUND
		} else {
			ev.held = true
		}
	}
	return ev
}

// prepare checks, scans and compresses the parts, outside the lock.
func (st *Store) prepare(parts []*pb.HistoryPart) map[string]*newPart {
	out := make(map[string]*newPart, len(parts))
	for _, p := range parts {
		key := string(p.GetDigest())
		if out[key] != nil {
			continue
		}
		np := &newPart{digest: p.GetDigest(), raw: len(p.GetData())}
		sum := sha256.Sum256(p.GetData())
		switch {
		case string(sum[:]) != key:
			np.refuse = pb.HistoryReason_HISTORY_REASON_DIGEST_MISMATCH
		case np.raw > MaxPartBytes:
			np.refuse = pb.HistoryReason_HISTORY_REASON_PART_TOO_LARGE
		case secscan.HasSecret(p.GetData()):
			np.refuse = pb.HistoryReason_HISTORY_REASON_SECRET_FOUND
		default:
			np.frame = st.enc.EncodeAll(p.GetData(), nil)
		}
		out[key] = np
	}
	return out
}

// clockSkew is how far ahead of the store's clock a client's clock may be: a time within it
// is taken as now, a later one as none. A container's clock drifts from its host's.
const clockSkew = time.Minute

type forgotten struct {
	events   map[string]bool
	all      time.Time
	sessions map[string]time.Time
}

// covers reports whether an event of the session that happened then was forgotten. A zero
// time says the client did not know when: it is refused once everything or its session was
// forgotten.
func (f forgotten) covers(session string, happened time.Time) bool {
	if happened.IsZero() {
		_, ok := f.sessions[session]
		return ok || !f.all.IsZero()
	}
	if !f.all.IsZero() && !happened.After(f.all) {
		return true
	}
	at, ok := f.sessions[session]
	return ok && !happened.After(at)
}

// PutBatch keeps the sessions, parts and events of one owner, all of them or none, and
// returns after they are on disk. An id or a digest that is kept already changes nothing.
// What is refused is named and the rest is kept.
func (st *Store) PutBatch(ctx context.Context, owner string, req *pb.PutHistoryBatchRequest) (*pb.PutHistoryBatchResponse, error) {
	parts := st.prepare(req.GetParts())
	events := make([]newEvent, len(req.GetEvents()))
	var buf []byte
	for i, e := range req.GetEvents() {
		events[i] = check(e, &buf)
	}

	unlock, err := st.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	res := &pb.PutHistoryBatchResponse{}
	now := st.now()
	next := st.nextPart
	err = st.write(ctx, func(conn *sql.Conn, tx *sql.Tx) error {
		return st.put(ctx, conn, tx, owner, now, req.GetSessions(), events, parts, &next, res)
	})
	if err != nil {
		return nil, err
	}
	st.nextPart = next
	// The batch is on disk: a failure to end old rows is not a failure of the batch.
	if err := st.sweep(ctx, owner, now); err != nil {
		log.Warn().Err(err).Msg("history: ending old rows failed; it runs again")
	}
	return res, nil
}

// keptNames reads which of values the owner's table holds in column.
func keptNames(ctx context.Context, tx *sql.Tx, table, column, owner string, values []any) (map[string]bool, error) {
	out := make(map[string]bool, len(values))
	if len(values) == 0 {
		return out, nil
	}
	q := "SELECT DISTINCT " + column + " FROM " + table + " WHERE owner = ? AND " + column + " IN (" + marks(len(values)) + ")" //nolint:gosec // names of this package
	err := each(ctx, tx, q, append([]any{owner}, values...), func(r *sql.Rows) error {
		var s string
		if err := r.Scan(&s); err != nil {
			return err
		}
		out[s] = true
		return nil
	})
	return out, err
}

func (st *Store) put(ctx context.Context, conn *sql.Conn, tx *sql.Tx, owner string, now time.Time, sessions []*pb.HistorySession, events []newEvent, parts map[string]*newPart, next *int64, res *pb.PutHistoryBatchResponse) error {
	events = newest(events, res)
	var ids, sessionIDs, digests []any
	wanted := make(map[string]bool, len(parts))
	want := func(d []byte) {
		if len(d) != 0 && !wanted[string(d)] {
			wanted[string(d)] = true
			digests = append(digests, d)
		}
	}
	for _, ev := range events {
		if ev.refuse != 0 {
			continue
		}
		ids = append(ids, ev.e.GetId())
		sessionIDs = append(sessionIDs, ev.e.GetSessionId())
		for _, d := range ev.e.GetParts() {
			want(d)
		}
	}
	for _, p := range parts {
		if len(p.digest) == sha256.Size {
			want(p.digest)
		}
	}
	for _, s := range sessions {
		sessionIDs = append(sessionIDs, s.GetId())
	}
	known, err := keptRows(ctx, tx, owner, ids)
	if err != nil {
		return err
	}
	keptSessions, err := keptNames(ctx, tx, "history_events", "session_id", owner, sessionIDs)
	if err != nil {
		return err
	}
	rows, err := keptNames(ctx, tx, "history_sessions", "id", owner, sessionIDs)
	if err != nil {
		return err
	}
	kept := make(map[string]keptPart, len(digests))
	if len(digests) > 0 {
		q := "SELECT digest, part_no, waiting FROM history_parts WHERE owner = ? AND digest IN (" + marks(len(digests)) + ")" //nolint:gosec // parameters only
		if err := each(ctx, tx, q, append([]any{owner}, digests...), func(r *sql.Rows) error {
			var d []byte
			var k keptPart
			if err := r.Scan(&d, &k.no, &k.waiting); err != nil {
				return err
			}
			kept[string(d)] = k
			return nil
		}); err != nil {
			return err
		}
	}
	gone := forgotten{sessions: map[string]time.Time{}, events: map[string]bool{}}
	// The forgotten ids are many: only those of this batch are read.
	q := "SELECT what, id, at_time FROM history_forgotten WHERE owner = ? AND (what <> 'event'"
	if len(ids) > 0 {
		q += " OR id IN (" + marks(len(ids)) + ")"
	}
	if err := each(ctx, tx, q+")", append([]any{owner}, ids...), func(r *sql.Rows) error {
		var what, id string
		var at time.Time
		if err := r.Scan(&what, &id, &at); err != nil {
			return err
		}
		if what == "event" {
			gone.events[id] = true
		} else if what == "all" && at.After(gone.all) {
			gone.all = at
		} else if what == "session" && at.After(gone.sessions[id]) {
			gone.sessions[id] = at
		}
		return nil
	}); err != nil {
		return err
	}
	var floor sql.NullTime
	if err := tx.QueryRowContext(ctx, "SELECT max(size_floor) FROM history_owners WHERE owner = ?", owner).Scan(&floor); err != nil {
		return err
	}
	var oldest time.Time
	if st.keepDays > 0 {
		oldest = midnight(now).AddDate(0, 0, -st.keepDays)
	}

	reject := func(id string, digest []byte, why pb.HistoryReason) {
		res.Rejected = append(res.Rejected, &pb.HistoryRejection{EventId: id, Digest: digest, Reason: why})
	}
	var held int
	var replaced, named []any // named: the parts whose wait ends
	var accepted [][]driver.Value
	newSessions := map[string]string{} // id -> the program of its first event
	for _, ev := range events {
		e := ev.e
		if ev.refuse != 0 {
			reject(e.GetId(), nil, ev.refuse)
			markOnly(parts, e)
			continue
		}
		old, found := known[e.GetId()]
		if found && e.GetVersion() <= old.version {
			res.KnownEvents++ // its row stays as it is, so it names no part of this batch
			continue
		}
		var happened time.Time
		if t := e.GetHappened(); t != nil && !t.AsTime().After(now.Add(clockSkew)) {
			happened = t.AsTime().Truncate(time.Microsecond)
			if happened.After(now) {
				happened = now
			}
		}
		why := pb.HistoryReason(0)
		switch {
		case gone.events[e.GetId()] || gone.covers(e.GetSessionId(), happened):
			why = pb.HistoryReason_HISTORY_REASON_FORGOTTEN
		case !happened.IsZero() && happened.Before(oldest):
			why = pb.HistoryReason_HISTORY_REASON_PAST_END
		case !happened.IsZero() && floor.Valid && happened.Before(floor.Time) && !keptSessions[e.GetSessionId()]:
			why = pb.HistoryReason_HISTORY_REASON_PAST_END
		}
		if happened.IsZero() {
			happened = now
		}
		slots := e.GetParts()
		nos := make([]int64, len(slots))
		var emptyAt, emptyWhy []uint32
		given := map[uint32]pb.HistoryReason{}
		for i, at := range e.GetWithheldSlots() {
			given[at] = e.GetWithheldReasons()[i]
		}
		secretSlots := 0
		for i := 0; why == 0 && i < len(slots); i++ {
			d := slots[i]
			empty := pb.HistoryReason(0)
			p := parts[string(d)]
			switch {
			case len(d) == 0:
				if empty = given[uint32(i)]; empty == 0 { //nolint:gosec // i < maxEventParts
					empty = pb.HistoryReason_HISTORY_REASON_WITHHELD
				}
			case kept[string(d)].no != 0:
				nos[i] = kept[string(d)].no
			case p != nil && p.refuse == pb.HistoryReason_HISTORY_REASON_SECRET_FOUND:
				empty = p.refuse
				secretSlots++
			case p != nil && p.refuse == 0:
				if p.no == 0 {
					p.no = *next
					*next++
				}
				nos[i] = p.no
			default:
				why = pb.HistoryReason_HISTORY_REASON_BAD_REFERENCE
			}
			if empty != 0 {
				emptyAt = append(emptyAt, uint32(i)) //nolint:gosec // i < maxEventParts
				emptyWhy = append(emptyWhy, uint32(empty))
			}
		}
		if why != 0 {
			reject(e.GetId(), nil, why)
			markOnly(parts, e)
			continue
		}
		markUsed(parts, e)
		for _, d := range slots {
			if k := kept[string(d)]; k.waiting {
				named = append(named, k.no)
				kept[string(d)] = keptPart{no: k.no}
			}
		}
		if found {
			replaced = append(replaced, e.GetId())
			held -= old.held
		}
		t := texts(e)
		heldReason := uint8(0)
		if ev.held {
			t = [16]string{}
			heldReason = uint8(pb.HistoryReason_HISTORY_REASON_SECRET_FOUND)
			held++
		}
		held += secretSlots
		// The row's share of history.max_bytes: its strings, its slots and the fixed columns.
		size := len(e.GetId()) + len(e.GetSessionId()) + 8*len(nos) + 8*len(emptyAt) + 96
		for _, s := range t {
			size += len(s)
		}
		row := make([]driver.Value, 0, 32)
		row = append(row, owner, e.GetId(), e.GetSessionId(), happened, e.GetPosition(), e.GetVersion())
		for _, s := range t {
			row = append(row, s)
		}
		row = append(row, e.GetBytes(), e.GetTokensIn(), e.GetTokensOut(), e.GetTokensCached(), e.GetCostMicros(), e.GetDurationMs(),
			nos, nonNil(emptyAt), nonNil(emptyWhy), heldReason, int64(size))
		accepted = append(accepted, row)
		if !rows[e.GetSessionId()] {
			if _, ok := newSessions[e.GetSessionId()]; !ok {
				newSessions[e.GetSessionId()] = t[0]
			}
		}
		res.KeptEvents++
	}

	var partRows [][]driver.Value
	waits := false
	for key, p := range parts {
		switch {
		case p.refuse != 0:
			reject("", p.digest, p.refuse)
		case kept[key].no != 0:
			res.KnownParts++
		case p.used || !p.only:
			// A part no event of this batch names waits for its event, in a later batch.
			if p.no == 0 {
				p.no = *next
				*next++
			}
			partRows = append(partRows, []driver.Value{owner, p.no, p.digest, int64(p.raw), int64(len(p.frame)), p.frame, now, !p.used})
			waits = waits || !p.used
			res.KeptParts++
		}
	}

	for _, s := range sessions {
		id := s.GetId()
		if !validID(id) {
			continue
		}
		// Scanned whole, then cut: the head of a secret is not one the scan knows.
		title, project, program := s.GetTitle(), s.GetProject(), s.GetProgram()
		if secscan.HasSecret([]byte(title + "\n" + project + "\n" + program)) {
			title, project, program = "", "", ""
		}
		title, project, program = clip(title, maxTitle), clip(project, maxTitle), clip(program, maxProgram)
		if rows[id] {
			if _, err := tx.ExecContext(ctx, "UPDATE history_sessions SET program = ?, title = ?, project = ? WHERE owner = ? AND id = ?", program, title, project, owner, id); err != nil {
				return err
			}
			continue
		}
		if _, ok := newSessions[id]; !ok {
			continue
		}
		delete(newSessions, id)
		rows[id] = true
		if _, err := tx.ExecContext(ctx, "INSERT INTO history_sessions VALUES (?, ?, ?, ?, ?)", owner, id, program, title, project); err != nil {
			return err
		}
	}
	var sessionRows [][]driver.Value
	for id, program := range newSessions {
		sessionRows = append(sessionRows, []driver.Value{owner, id, program, "", ""})
	}
	if held != 0 {
		if err := count(ctx, tx, owner, "held_back = greatest(held_back::BIGINT + ?, 0)", held); err != nil {
			return err
		}
	}
	if len(replaced) > 0 {
		q := "DELETE FROM history_events WHERE owner = ? AND id IN (" + marks(len(replaced)) + ")" //nolint:gosec // parameters only
		if _, err := tx.ExecContext(ctx, q, append([]any{owner}, replaced...)...); err != nil {
			return err
		}
	}
	// A part sent again beside no event that is kept waits from now. One statement: a batch sent
	// again after a lost answer has all its parts here.
	var again []any
	for key, p := range parts {
		if no := kept[key].no; no != 0 && p.refuse == 0 && !p.used {
			again = append(again, no)
		}
	}
	if len(again) > 0 {
		q := "UPDATE history_parts SET put_at = ? WHERE owner = ? AND part_no IN (" + marks(len(again)) + ")" //nolint:gosec // parameters only
		if _, err := tx.ExecContext(ctx, q, append([]any{now, owner}, again...)...); err != nil {
			return err
		}
	}
	if len(named) > 0 {
		q := "UPDATE history_parts SET waiting = false WHERE owner = ? AND part_no IN (" + marks(len(named)) + ")" //nolint:gosec // parameters only
		if _, err := tx.ExecContext(ctx, q, append([]any{owner}, named...)...); err != nil {
			return err
		}
	}
	err = errors.Join(
		appendRows(conn, "history_sessions", sessionRows),
		appendRows(conn, "history_events", accepted),
		appendRows(conn, "history_parts", partRows),
	)
	if err == nil && waits {
		err = trimWaiting(ctx, tx, owner, st.waiting)
	}
	if err != nil || len(replaced) == 0 {
		return err
	}
	// A new version may name another session and leave the old one empty.
	_, err = tx.ExecContext(ctx, "DELETE FROM history_sessions WHERE owner = ? AND id NOT IN (SELECT session_id FROM history_events WHERE owner = ?)", owner, owner)
	return err
}

// newest keeps of each id in the batch the event with the highest version; the others
// count as known.
func newest(events []newEvent, res *pb.PutHistoryBatchResponse) []newEvent {
	at := make(map[string]int, len(events))
	out := events[:0]
	for _, ev := range events {
		if ev.refuse != 0 {
			out = append(out, ev)
			continue
		}
		i, ok := at[ev.e.GetId()]
		if !ok {
			at[ev.e.GetId()] = len(out)
			out = append(out, ev)
			continue
		}
		res.KnownEvents++
		if ev.e.GetVersion() > out[i].e.GetVersion() {
			out[i] = ev
		}
	}
	return out
}

// keptPart is a part the store holds: its number, and whether no event has named it.
type keptPart struct {
	no      int64
	waiting bool
}

// keptRow is what a new version of a kept event needs to know of it.
type keptRow struct {
	version uint32
	held    int // what it added to held_back
}

func keptRows(ctx context.Context, tx *sql.Tx, owner string, ids []any) (map[string]keptRow, error) {
	out := make(map[string]keptRow, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	q := "SELECT id, version, (held_back <> 0)::INTEGER + len(list_filter(withheld_reasons, lambda r: r = " + strconv.Itoa(int(pb.HistoryReason_HISTORY_REASON_SECRET_FOUND)) +
		")) FROM history_events WHERE owner = ? AND id IN (" + marks(len(ids)) + ")" //nolint:gosec // parameters and one constant
	err := each(ctx, tx, q, append([]any{owner}, ids...), func(r *sql.Rows) error {
		var id string
		var k keptRow
		if err := r.Scan(&id, &k.version, &k.held); err != nil {
			return err
		}
		out[id] = k
		return nil
	})
	return out, err
}

func appendRows(conn *sql.Conn, table string, rows [][]driver.Value) error {
	if len(rows) == 0 {
		return nil
	}
	var a *appender.Appender
	a, err := duckdb.AppenderOn(conn, "", table)
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := a.AppendRow(r...); err != nil {
			return errors.Join(err, a.Close())
		}
	}
	return a.Close()
}

// count changes the owner's counters, making the owner's row first.
func count(ctx context.Context, tx *sql.Tx, owner, set string, args ...any) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO history_owners SELECT ?, 0, 0, NULL, 0, 0, 0, NULL WHERE NOT EXISTS (SELECT 1 FROM history_owners WHERE owner = ?)", owner, owner); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE history_owners SET "+set+" WHERE owner = ?", append(args, owner)...) //nolint:gosec // set is this package's
	return err
}

func markUsed(parts map[string]*newPart, e *pb.HistoryEvent) {
	for _, d := range e.GetParts() {
		if p := parts[string(d)]; p != nil {
			p.used = true
		}
	}
}

func markOnly(parts map[string]*newPart, e *pb.HistoryEvent) {
	for _, d := range e.GetParts() {
		if p := parts[string(d)]; p != nil {
			p.only = true
		}
	}
}

func nonNil(s []uint32) []uint32 {
	if s == nil {
		return []uint32{}
	}
	return s
}

// clip cuts s to at most n bytes at a rune's start.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.Clone(s[:n])
}

// stampOf is t as a protobuf time, nil for none.
func stampOf(t sql.NullTime) *timestamppb.Timestamp {
	if !t.Valid {
		return nil
	}
	return timestamppb.New(t.Time.UTC())
}
