package protocol

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/inorbithr/ahto/src/protocol/keyrule"
	"github.com/inorbithr/ahto/src/protocol/record"
	"github.com/inorbithr/ahto/src/protocol/transcode"
)

// The reasons of the answers a stored record gives (atlas/rfc/0049, A2). A caller tells
// them apart by details[0].reason, never by the message.
const (
	// ReasonOperationOutcomeUnknown: a call the last process was running when it stopped,
	// and nothing can say whether its change happened. The same key keeps answering this
	// until key_ttl; the caller reads the state and repeats with a new key if it must.
	ReasonOperationOutcomeUnknown = "operation_outcome_unknown"
	// ReasonAnswerExpired: the call was applied, and its first answer is no longer kept.
	ReasonAnswerExpired = "answer_expired"
)

// Outcome is what a service says about a call a stopped process left running.
type Outcome int

const (
	// OutcomeUnknown: the service cannot tell, which is most calls that change a file or
	// start a process. The default.
	OutcomeUnknown Outcome = iota
	// OutcomeHappened: the change is there; the answer returned is the call's answer.
	OutcomeHappened
	// OutcomeNotHappened: the change is not there; the call may run as new.
	OutcomeNotHappened
)

// recordStore is the request record of the gateway (atlas/rfc/0049, A2): the rules over a
// record.Table. The table is the only truth: no map sits in front of it. `ahto serve` gives
// the gateway a stored table (record/duck); with none, or in the light build, the table is
// in memory and a restart loses it.
//
// The invariant is that a row is done only if the change committed. No service writes
// through the table's handle, so every keyed rpc takes the pending-then-settle half of the
// crash rule: the row is written pending before the call runs, and done only after the call
// returned success. A crash between the two leaves a pending row of the old boot epoch,
// which the restart rule answers.
type recordStore struct {
	tbl    record.Table
	set    Idempotency
	epoch  string // random 128 bits of this process, in memory only
	start  time.Time
	secret []byte // keys the hash of the write token in the scope
	log    zerolog.Logger

	mu      sync.Mutex          // serialises claims, settles and prunes
	lost    map[string]struct{} // scopes of this process whose call ended with an unknown outcome
	size    int64               // bytes of kept answers
	rows    int64
	callers map[string]int64 // rows of each caller (keyed hash of the person, else the client)
	warned  bool             // the record is past 80 percent of max_keys and the log said so
	pruned  time.Time        // when a full record last pruned for a newcomer; see pruneFullEvery
	clock   func() time.Time
}

// pruneFullEvery is the most often a full record (or a full caller share) prunes to make
// room for a new key: the prune is two DELETEs and two counts under the global lock, and a
// burst of refused calls must not run it once each.
const pruneFullEvery = time.Minute

// openRecords wraps the table (memory when nil) and reads its size.
func openRecords(ctx context.Context, tbl record.Table, set Idempotency, log zerolog.Logger) (*recordStore, error) {
	if tbl == nil {
		tbl = record.NewMemory()
	}
	var e [16]byte
	if _, err := rand.Read(e[:]); err != nil {
		return nil, fmt.Errorf("request record: boot epoch: %w", err)
	}
	r := &recordStore{tbl: tbl, set: set, epoch: hex.EncodeToString(e[:]), start: time.Now(), log: log, lost: map[string]struct{}{}, clock: time.Now}
	var err error
	if r.secret, err = tbl.Secret(ctx); err != nil {
		return nil, err
	}
	// A file an older ahto wrote may hold answers this one would not keep.
	if err := tbl.ClearMethods(ctx, lessonMethods); err != nil {
		return nil, err
	}
	tot, err := tbl.Totals(ctx)
	if err != nil {
		return nil, err
	}
	r.rows, r.size = tot.Rows, tot.AnswerBytes
	if r.callers, err = tbl.Callers(ctx); err != nil {
		return nil, err
	}
	r.watch()
	if set.KeyTTL == Forever {
		log.Warn().Int64("max_keys", set.MaxKeys).
			Msg("request record: protocol.limits.idempotency.key_ttl is forever, so no key ever ages out; once the record holds max_keys keys every call with a new Idempotency-Key is refused until max_keys is raised or key_ttl is set to a duration")
	}
	return r, nil
}

// nearFull is whether the rows passed 80 percent of max_keys.
func (r *recordStore) nearFull() bool { return r.rows*5 >= r.set.MaxKeys*4 }

// watch logs one warning each time the record passes 80 percent of max_keys, and rearms
// when it falls back under. Callers hold mu (or are the only user).
func (r *recordStore) watch() {
	switch {
	case r.nearFull() && !r.warned:
		r.warned = true
		r.log.Warn().Int64("rows", r.rows).Int64("max_keys", r.set.MaxKeys).
			Msg("request record: over 80 percent of protocol.limits.idempotency.max_keys; at the cap a call with a new Idempotency-Key is refused until keys pass key_ttl; raise max_keys or lower key_ttl")
	case !r.nearFull() && r.warned:
		r.warned = false
	}
}

func (r *recordStore) close() error {
	if r == nil {
		return nil
	}
	return r.tbl.Close()
}

func (r *recordStore) now() time.Time { return r.clock().UTC().Truncate(time.Microsecond) }

// scope names who may replay a key: the client address, the person, a keyed hash of the
// write token the call presented when sign-in is off (so two callers behind one address
// who hold different tokens do not share keys), and the key. It is hashed, so the table
// holds no key and no token.
func (r *recordStore) scope(client, person, token, key string) string {
	tok := ""
	if token != "" {
		m := hmac.New(sha256.New, r.secret)
		m.Write([]byte(token))
		tok = hex.EncodeToString(m.Sum(nil))
	}
	h := sha256.New()
	for _, f := range []string{client, person, tok, key} {
		h.Write([]byte(strconv.Itoa(len(f)) + ":" + f))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// caller names who owns a row's share of the record: the signed-in person, else the
// client address. Keyed and hashed like the scope, so the table holds neither.
func (r *recordStore) caller(client, person string) string {
	who := "c:" + client
	if person != "" {
		who = "p:" + person
	}
	m := hmac.New(sha256.New, r.secret)
	m.Write([]byte(who))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

// recordKind is what a claim found.
type recordKind int

const (
	recordNew        recordKind = iota // no row: the call runs
	recordReplay                       // done: answer is the first answer
	recordRunning                      // pending, written by this process: the first call still runs
	recordReused                       // the key was used for another request
	recordExpired                      // done, and the answer is gone: applied, never again
	recordStale                        // pending, written by an older process
	recordFull                         // no row: and the record is full of rows still inside key_ttl
	recordCallerFull                   // no row: and this caller holds its whole share of the record
	recordLost                         // pending, and its call ended with an outcome nobody knows
)

// claim looks the key up and, when there is no row, writes it pending. It refuses an rpc
// keyrule.Rpc excludes (streams, the identity and session service, calls that carry a secret):
// this is the one function that writes a row, so no excluded rpc has one.
func (r *recordStore) claim(ctx context.Context, scope, caller string, rpc *transcode.Rpc, print []byte) (recordKind, []byte, error) {
	if !keyrule.Rpc(rpc) {
		return 0, nil, fmt.Errorf("request record: %s is never keyed", rpc.FullMethod())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	row, found, err := r.tbl.Get(ctx, scope)
	if err != nil {
		return 0, nil, err
	}
	if !found {
		return r.insert(ctx, scope, caller, rpc, print, now)
	}
	began := lastTouched(row)
	_, lost := r.lost[scope]
	running := row.State == record.Pending && row.Epoch == r.epoch && !lost
	if !running && r.set.KeyTTL.Over(began, now) { // the key is forgotten: the call runs as new
		if err := r.delete(ctx, scope, row.Caller, int64(len(row.Answer))); err != nil {
			return 0, nil, err
		}
		return r.insert(ctx, scope, caller, rpc, print, now)
	}
	if !bytes.Equal(row.Print, print) {
		return recordReused, nil, nil
	}
	if row.State == record.Pending {
		if lost {
			return recordLost, nil, nil
		}
		if running {
			return recordRunning, nil, nil
		}
		return recordStale, nil, nil
	}
	if !row.HasAnswer {
		return recordExpired, nil, nil
	}
	if r.set.TTL.Over(began, now) {
		if err := r.forgetAnswer(ctx, scope, int64(len(row.Answer))); err != nil {
			return 0, nil, err
		}
		return recordExpired, nil, nil
	}
	if err := r.tbl.Replayed(ctx, scope, now); err != nil {
		return 0, nil, err
	}
	return recordReplay, row.Answer, nil
}

func (r *recordStore) insert(ctx context.Context, scope, caller string, rpc *transcode.Rpc, print []byte, now time.Time) (recordKind, []byte, error) {
	if r.rows >= r.set.MaxKeys || r.callers[caller] >= r.set.MaxKeysPerCaller {
		// Only a row past key_ttl may go (the hourly prune's rule); a row inside it is the
		// fact that stops a second apply and is never evicted for a newcomer.
		// The prune runs at most once a minute while the record stays full.
		if r.pruned.IsZero() || now.Sub(r.pruned) >= pruneFullEvery {
			r.pruned = now
			if err := r.pruneRows(ctx); err != nil {
				return 0, nil, err
			}
		}
		if r.rows >= r.set.MaxKeys {
			return recordFull, nil, nil
		}
		if r.callers[caller] >= r.set.MaxKeysPerCaller {
			return recordCallerFull, nil, nil
		}
	}
	err := r.tbl.Insert(ctx, record.Row{Scope: scope, Method: rpc.FullMethod(), Caller: caller, Print: print, State: record.Pending, Epoch: r.epoch, Created: now})
	if err != nil {
		return 0, nil, err
	}
	r.rows++
	r.callers[caller]++
	r.watch()
	return recordNew, nil, nil
}

// uncount takes one row of a caller off the counts.
func (r *recordStore) uncount(caller string) {
	r.rows--
	if r.callers[caller]--; r.callers[caller] <= 0 {
		delete(r.callers, caller)
	}
	r.watch()
}

func (r *recordStore) delete(ctx context.Context, scope, caller string, answer int64) error {
	if err := r.tbl.Delete(ctx, scope); err != nil {
		return err
	}
	r.uncount(caller)
	r.size -= answer
	delete(r.lost, scope)
	return nil
}

// forgetAnswer drops the answer of a row and keeps the row: the fact the key was used.
func (r *recordStore) forgetAnswer(ctx context.Context, scope string, n int64) error {
	if err := r.tbl.ClearAnswer(ctx, scope); err != nil {
		return err
	}
	r.size -= n
	return nil
}

// settle makes a pending row done with its answer, after the call returned success. An
// answer over a sixteenth of max_bytes, or one that is not ok to keep, is not kept: the row is done and its answer gone,
// so a repeat is answer_expired and never a second apply. Then the oldest answers go
// until the answers fit in max_bytes.
func (r *recordStore) settle(ctx context.Context, scope string, answer []byte, ok bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	keep := ok && int64(len(answer)) <= r.set.MaxBytes/idempotencyAnswerShare
	done, err := r.tbl.Settle(ctx, scope, answer, keep, r.now())
	if err != nil || !done {
		return err
	}
	if keep {
		r.size += int64(len(answer))
	}
	if err := r.evict(ctx); err != nil { // the row is done; only the size trim failed
		r.log.Warn().Err(err).Msg("request record: could not trim the oldest answers")
	}
	return nil
}

// evict clears the oldest answers while they are over max_bytes. Callers hold mu.
func (r *recordStore) evict(ctx context.Context) error {
	for r.size > r.set.MaxBytes {
		olds, err := r.tbl.OldestAnswers(ctx, 64)
		if err != nil || len(olds) == 0 {
			return err
		}
		for _, o := range olds {
			if err := r.forgetAnswer(ctx, o.Scope, o.Size); err != nil {
				return err
			}
			if r.size <= r.set.MaxBytes {
				break
			}
		}
	}
	return nil
}

// drop forgets the key of a call that failed, so it may be sent again. Only a pending row
// of this process goes: a row another process wrote is the restart rule's.
func (r *recordStore) drop(ctx context.Context, scope, caller string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	gone, err := r.tbl.DropPending(ctx, scope, r.epoch)
	if err != nil {
		r.log.Warn().Err(err).Msg("request record: could not drop the key of a failed call")
		return
	}
	if gone {
		r.uncount(caller)
	}
}

// lose keeps the row of a call that ended and may have changed something (a deadline, a
// cancel, Unavailable, Internal): it stays pending, and a repeat is answered
// operation_outcome_unknown until key_ttl, never run again.
func (r *recordStore) lose(scope string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lost[scope] = struct{}{}
}

// reclaim gives a stale row to this process again, after the service said its change did
// not happen: the retry runs as new under this epoch. It reports whether this call won the
// row: of two retries that reclaim at once exactly one does, and a row this process
// already holds is not reclaimed again, so the write runs once.
func (r *recordStore) reclaim(ctx context.Context, scope string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tbl.Reclaim(ctx, scope, r.epoch, r.now())
}

// prune clears answers past ttl and deletes rows past key_ttl. A call this process still
// runs is not deleted: it is the only fact about a change that may be under way.
func (r *recordStore) prune(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pruneRows(ctx)
}

// pruneRows is prune with mu held; it also recounts rows and answer bytes from the table.
func (r *recordStore) pruneRows(ctx context.Context) error {
	now := r.now()
	var answers, keys time.Time
	if r.set.TTL != Forever {
		answers = now.Add(-time.Duration(r.set.TTL))
	}
	if r.set.KeyTTL != Forever {
		keys = now.Add(-time.Duration(r.set.KeyTTL))
	}
	if err := r.tbl.Prune(ctx, answers, keys, r.epoch); err != nil {
		return err
	}
	if err := r.pruneLost(ctx, keys); err != nil {
		return err
	}
	tot, err := r.tbl.Totals(ctx)
	if err != nil {
		return err
	}
	if r.callers, err = r.tbl.Callers(ctx); err != nil {
		return err
	}
	r.rows, r.size = tot.Rows, tot.AnswerBytes
	r.watch()
	return nil
}

// pruneLost deletes the rows of calls this process lost once they pass key_ttl, and
// forgets the scopes whose row is gone. The table's prune keeps every pending row of this
// process, because it may still run; a lost one does not, so without this the rows and
// the lost set would only grow. Past a restart the rule is the stale row's (the epoch
// differs), and the table's prune takes it.
func (r *recordStore) pruneLost(ctx context.Context, keys time.Time) error {
	for scope := range r.lost {
		row, found, err := r.tbl.Get(ctx, scope)
		if err != nil {
			return err
		}
		if found && (keys.IsZero() || !lastTouched(row).Before(keys)) {
			continue
		}
		if found {
			if err := r.tbl.Delete(ctx, scope); err != nil {
				return err
			}
		}
		delete(r.lost, scope)
	}
	return nil
}

// lastTouched is the time key_ttl counts from: the settle time, else the claim time.
func lastTouched(row record.Row) time.Time {
	if !row.Settled.IsZero() {
		return row.Settled
	}
	return row.Created
}

// RecordStats is the size of the stored record: rows, bytes of kept answers and the
// age of the oldest row, so a long retention can be watched.
type RecordStats struct {
	Rows, AnswerBytes int64
	Oldest            time.Duration
	MaxKeys           int64 // the cap on rows (protocol.limits.idempotency.max_keys)
	NearFull          bool  // rows are at or past 80 percent of MaxKeys
}

// RecordStats reports the size of the request record.
func (g *Gateway) RecordStats(ctx context.Context) (RecordStats, error) {
	tot, err := g.rec.tbl.Totals(ctx)
	s := RecordStats{Rows: tot.Rows, AnswerBytes: tot.AnswerBytes, MaxKeys: g.rec.set.MaxKeys, NearFull: tot.Rows*5 >= g.rec.set.MaxKeys*4}
	if !tot.Oldest.IsZero() {
		s.Oldest = time.Since(tot.Oldest)
	}
	return s, err
}

// idemClaim is a keyed call that runs: finish settles its row, drop forgets the key.
type idemClaim struct {
	rec    *recordStore
	ctx    context.Context
	scope  string
	caller string
	keep   bool // the answer may be kept: false for a role's own calls (lessonMethods)
	done   bool
}

// claim starts a keyed call. A key seen before with the same request gives its answer to
// replay; while that first call still runs it is Aborted; with another request it is
// InvalidArgument. A row a stopped process left pending is answered by the restart rule
// (atlas/rfc/0049): operation_in_progress inside the settle window, then the service's
// word (Options.Outcome), else operation_outcome_unknown. Authentication and the write
// gate ran before this, so a caller who may not make the call never reaches a stored
// answer.
func (g *Gateway) claim(ctx context.Context, v *visit, surface, person, token string, rpc *transcode.Rpc, req proto.Message) (*idemClaim, proto.Message, error) {
	if v == nil || v.key == "" || !keyrule.Rpc(rpc) {
		return nil, nil, nil
	}
	if !v.keyed.CompareAndSwap(false, true) {
		return nil, nil, status.Error(codes.InvalidArgument, "an Idempotency-Key covers one call, and this request makes more")
	}
	body, err := proto.MarshalOptions{Deterministic: true}.Marshal(req)
	if err != nil {
		return nil, nil, status.Errorf(codes.Internal, "idempotency: %v", err)
	}
	h := sha256.New()
	h.Write([]byte(rpc.FullMethod()))
	h.Write([]byte{0})
	h.Write(body)
	print := h.Sum(nil)
	if g.opts.Authorize != nil {
		token = "" // with sign-in on the person is in the scope; the token is not
	}
	r := g.rec
	scope := r.scope(v.client, person, token, v.key)
	caller := r.caller(v.client, person)
	kind, answer, err := r.claim(ctx, scope, caller, rpc, print)
	if err != nil {
		return nil, nil, status.Errorf(codes.Internal, "idempotency: %v", err)
	}
	c := &idemClaim{rec: r, ctx: g.ctx, scope: scope, caller: caller, keep: !slices.Contains(lessonMethods, rpc.FullMethod())}
	switch kind {
	case recordNew:
		return c, nil, nil
	case recordReused:
		return nil, nil, status.Error(codes.InvalidArgument, "this Idempotency-Key was used for another request")
	case recordRunning:
		return nil, nil, status.Error(codes.Aborted, "a request with this Idempotency-Key is still running")
	case recordExpired:
		return nil, nil, ReasonStatus(codes.FailedPrecondition, ReasonAnswerExpired, "this Idempotency-Key was applied, and its first answer is no longer kept; the call is not run again", nil)
	case recordFull:
		if r.set.KeyTTL == Forever {
			return nil, nil, status.Error(codes.ResourceExhausted, "the record of used Idempotency-Keys is full and never clears, because key_ttl is forever; a call with a new key is refused until protocol.limits.idempotency.max_keys is raised or key_ttl is set to a duration")
		}
		return nil, nil, status.Error(codes.ResourceExhausted, "the record of used Idempotency-Keys is full of keys still inside key_ttl; a call with a new key is refused until some age out")
	case recordCallerFull:
		if r.set.KeyTTL == Forever {
			return nil, nil, status.Error(codes.ResourceExhausted, "this caller holds its whole share of the record of used Idempotency-Keys (protocol.limits.idempotency.max_keys_per_caller), and it never clears, because key_ttl is forever; a call with a new key is refused until max_keys_per_caller is raised or key_ttl is set to a duration")
		}
		return nil, nil, status.Error(codes.ResourceExhausted, "this caller holds its whole share of the record of used Idempotency-Keys (protocol.limits.idempotency.max_keys_per_caller); a call with a new key is refused until some of its keys age out")
	case recordLost:
		return nil, nil, unknownOutcome()
	case recordStale:
		return g.stale(ctx, c, v, surface, rpc, req)
	}
	out := dynamicpb.NewMessage(rpc.Method.Output())
	if err := proto.Unmarshal(answer, out); err != nil {
		return nil, nil, status.Errorf(codes.Internal, "idempotency: %v", err)
	}
	v.setHeader(surface, HeaderIdempotencyReplayed, "true")
	return nil, out, nil
}

// stale answers a repeat that meets a row the last process left pending.
func (g *Gateway) stale(ctx context.Context, c *idemClaim, v *visit, surface string, rpc *transcode.Rpc, req proto.Message) (*idemClaim, proto.Message, error) {
	if time.Since(g.rec.start) < g.rec.set.SettleWindow {
		return nil, nil, status.Error(codes.Aborted, "a request with this Idempotency-Key was running when the gateway stopped, and the gateway is still recovering; try again shortly")
	}
	outcome, out := OutcomeUnknown, proto.Message(nil)
	if g.opts.Outcome != nil {
		outcome, out = g.opts.Outcome(ctx, rpc, req)
	}
	switch {
	case outcome == OutcomeNotHappened:
		won, err := g.rec.reclaim(ctx, c.scope)
		if err != nil {
			return nil, nil, status.Errorf(codes.Internal, "idempotency: %v", err)
		}
		if !won { // another retry took the row first, or a reclaimed call still runs
			return nil, nil, status.Error(codes.Aborted, "the same request is still running")
		}
		return c, nil, nil
	case outcome == OutcomeHappened && out != nil:
		c.finish(out)
		v.setHeader(surface, HeaderIdempotencyReplayed, "true")
		return nil, out, nil
	}
	return nil, nil, unknownOutcome()
}

// unknownOutcome is the answer for a key whose call ended, or was cut by a restart, and
// nothing can say whether its change happened.
func unknownOutcome() error {
	return ReasonStatus(codes.FailedPrecondition, ReasonOperationOutcomeUnknown,
		"this Idempotency-Key was used by a call that did not finish, and nothing can say whether its change happened; read the state to find out, and repeat the change with a new key if it did not", nil)
}

// finish settles the row of a call that went well. If the write fails (a table error, or
// the gateway's context ended right after the row was inserted) the row stays pending and
// is marked lost: the change is there and no second apply can happen.
func (c *idemClaim) finish(out proto.Message) {
	if c == nil || c.done {
		return
	}
	c.done = true
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(out)
	if b == nil { // an empty answer is still an answer
		b = []byte{}
	}
	if err := c.rec.settle(c.ctx, c.scope, b, err == nil && c.keep); err != nil {
		// The row is still pending under this epoch, which a repeat would read as a call
		// that still runs (Aborted for ever). The change is there: lose it, so a repeat
		// gets operation_outcome_unknown.
		c.rec.log.Warn().Err(err).Msg("request record: the answer of a call that went well is not stored")
		c.rec.lose(c.scope)
	}
}

// lose keeps the key of a call that did not finish and may have applied its change.
func (c *idemClaim) lose() {
	if c == nil || c.done {
		return
	}
	c.done = true
	c.rec.lose(c.scope)
}

// drop forgets the key of a call that failed or was never read to the end, so it may be
// sent again.
func (c *idemClaim) drop() {
	if c == nil || c.done {
		return
	}
	c.done = true
	c.rec.drop(c.ctx, c.scope, c.caller)
}

// writeTokenOf is the write token a caller presented; "" for no caller.
func writeTokenOf(c *Caller) string {
	if c == nil {
		return ""
	}
	return c.WriteToken
}

// pruneEvery prunes the record at start and every hour until ctx ends.
func (r *recordStore) pruneEvery(ctx context.Context) {
	defer func() {
		if p := recover(); p != nil {
			r.log.Error().Interface("panic", p).Msg("request record: prune stopped")
		}
	}()
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		if err := r.prune(ctx); err != nil && ctx.Err() == nil {
			r.log.Warn().Err(err).Msg("request record: prune failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RecordPath is where `ahto serve` keeps the request record: protocol/requests.duckdb in
// the data folder. It is empty when there is no home folder.
func RecordPath() string { return datadir.Join("protocol", "requests.duckdb") }
