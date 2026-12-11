package protocol

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/datadir"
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

const (
	statePending = "pending"
	stateDone    = "done"
	recordKey    = "token_key"
)

// recordStore is the stored request record: the table request_records of the gateway's
// own DuckDB file (atlas/rfc/0049, A2). It is the only truth: no map sits in front of it.
//
// The invariant is that a row is done only if the change committed. No service writes
// through this handle (the file is the gateway's own), so every keyed rpc takes the
// pending-then-settle half of the crash rule: the row is written pending before the call
// runs, and done only after the call returned success. A crash between the two leaves a
// pending row of the old boot epoch, which the restart rule answers.
type recordStore struct {
	db     *sql.DB
	closeF func() error
	set    Idempotency
	epoch  string // random 128 bits of this process, in memory only
	start  time.Time
	secret []byte // keys the hash of the write token in the scope
	log    zerolog.Logger

	mu    sync.Mutex // serialises claims, settles and prunes
	size  int64      // bytes of kept answers
	rows  int64
	clock func() time.Time
}

// openRecords opens the record: the file at set.Path, or a database in memory when it is
// empty, and brings its schema up to date with the migrations the stores share.
func openRecords(ctx context.Context, set Idempotency, log zerolog.Logger) (*recordStore, error) {
	var db *duckdb.DB
	var err error
	if set.Path != "" {
		db, _, err = duckdb.OpenStore(ctx, duckdb.StoreFile{Name: "request record", Migrations: "requests", Key: "protocol.limits.idempotency.path", Path: set.Path, Private: true, Limits: set.Limits})
	} else {
		db, err = openMemoryRecords(ctx)
	}
	if err != nil {
		return nil, err
	}
	var e [16]byte
	if _, err := rand.Read(e[:]); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("request record: boot epoch: %w", err)
	}
	r := &recordStore{db: db.SQLDB(), closeF: db.Close, set: set, epoch: hex.EncodeToString(e[:]), start: time.Now(), log: log, clock: time.Now}
	if r.secret, err = r.loadSecret(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := r.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(octet_length(answer)), 0) FROM request_records`).Scan(&r.rows, &r.size); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("request record: %w", err)
	}
	return r, nil
}

// openMemoryRecords is the record of a gateway with no file: the same table, gone at
// Close. It uses one thread and little memory.
func openMemoryRecords(ctx context.Context) (*duckdb.DB, error) {
	ds := duckdb.Settings{Threads: 1, MemoryLimit: "128MiB"}
	ds.SetDefaults()
	db, err := duckdb.Open(ctx, ds)
	if err != nil {
		return nil, fmt.Errorf("request record: %w", err)
	}
	m, err := adapters.NewMigrator("requests", duckdb.Kind, db, &ds)
	if err == nil {
		_, err = m.Up(ctx)
	}
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("request record: %w", err)
	}
	return db, nil
}

func (r *recordStore) close() error {
	if r == nil {
		return nil
	}
	return r.closeF()
}

func (r *recordStore) now() time.Time { return r.clock().UTC().Truncate(time.Microsecond) }

// loadSecret returns the key of the token hash, made once and kept in the file.
func (r *recordStore) loadSecret(ctx context.Context) ([]byte, error) {
	var v string
	err := r.db.QueryRowContext(ctx, `SELECT value FROM request_meta WHERE name = ?`, recordKey).Scan(&v)
	if err == nil {
		return hex.DecodeString(v)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("request record: %w", err)
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, fmt.Errorf("request record: key: %w", err)
	}
	if _, err := r.db.ExecContext(ctx, `INSERT INTO request_meta (name, value) VALUES (?, ?)`, recordKey, hex.EncodeToString(k)); err != nil {
		return nil, fmt.Errorf("request record: %w", err)
	}
	return k, nil
}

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

// recordKind is what a claim found.
type recordKind int

const (
	recordNew     recordKind = iota // no row: the call runs
	recordReplay                    // done: answer is the first answer
	recordRunning                   // pending, written by this process: the first call still runs
	recordReused                    // the key was used for another request
	recordExpired                   // done, and the answer is gone: applied, never again
	recordStale                     // pending, written by an older process
)

// claim looks the key up and, when there is no row, writes it pending. It refuses an rpc
// keyed() excludes (streams, the identity and session service, calls that carry a secret):
// this is the one function that writes a row, so no excluded rpc has one.
func (r *recordStore) claim(ctx context.Context, scope string, rpc *transcode.Rpc, print []byte) (recordKind, []byte, error) {
	if !keyed(rpc) {
		return 0, nil, fmt.Errorf("request record: %s is never keyed", rpc.FullMethod())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	var (
		fp, answer   []byte
		state, epoch string
		created      time.Time
		settledAt    sql.NullTime
		gone         bool
	)
	err := r.db.QueryRowContext(ctx, `SELECT fingerprint, state, answer, answer IS NULL, boot_epoch, created, settled FROM request_records WHERE scope = ?`, scope).
		Scan(&fp, &state, &answer, &gone, &epoch, &created, &settledAt)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return r.insert(ctx, scope, rpc, print, now)
	case err != nil:
		return 0, nil, fmt.Errorf("request record: %w", err)
	}
	began := created
	if settledAt.Valid {
		began = settledAt.Time
	}
	running := state == statePending && epoch == r.epoch
	if !running && r.set.KeyTTL.Over(began, now) { // the key is forgotten: the call runs as new
		if err := r.delete(ctx, scope, int64(len(answer))); err != nil {
			return 0, nil, err
		}
		return r.insert(ctx, scope, rpc, print, now)
	}
	if !bytes.Equal(fp, print) {
		return recordReused, nil, nil
	}
	if state == statePending {
		if epoch == r.epoch {
			return recordRunning, nil, nil
		}
		return recordStale, nil, nil
	}
	if gone {
		return recordExpired, nil, nil
	}
	if r.set.TTL.Over(began, now) {
		if err := r.forgetAnswer(ctx, scope, int64(len(answer))); err != nil {
			return 0, nil, err
		}
		return recordExpired, nil, nil
	}
	if _, err := r.db.ExecContext(ctx, `UPDATE request_records SET replays = replays + 1, last_replay = ? WHERE scope = ?`, now, scope); err != nil {
		return 0, nil, fmt.Errorf("request record: %w", err)
	}
	return recordReplay, answer, nil
}

func (r *recordStore) insert(ctx context.Context, scope string, rpc *transcode.Rpc, print []byte, now time.Time) (recordKind, []byte, error) {
	if r.rows >= maxIdempotencyEntries {
		if err := r.trimRows(ctx); err != nil {
			return 0, nil, err
		}
	}
	_, err := r.db.ExecContext(ctx, `INSERT INTO request_records (scope, method, fingerprint, state, boot_epoch, created) VALUES (?, ?, ?, ?, ?, ?)`,
		scope, rpc.FullMethod(), print, statePending, r.epoch, now)
	if err != nil {
		return 0, nil, fmt.Errorf("request record: %w", err)
	}
	r.rows++
	return recordNew, nil, nil
}

func (r *recordStore) delete(ctx context.Context, scope string, answer int64) error {
	if _, err := r.db.ExecContext(ctx, `DELETE FROM request_records WHERE scope = ?`, scope); err != nil {
		return fmt.Errorf("request record: %w", err)
	}
	r.rows--
	r.size -= answer
	return nil
}

// forgetAnswer drops the answer of a row and keeps the row: the fact the key was used.
func (r *recordStore) forgetAnswer(ctx context.Context, scope string, n int64) error {
	if _, err := r.db.ExecContext(ctx, `UPDATE request_records SET answer = NULL WHERE scope = ?`, scope); err != nil {
		return fmt.Errorf("request record: %w", err)
	}
	r.size -= n
	return nil
}

// settle makes a pending row done with its answer, after the call returned success. An
// answer over a sixteenth of max_bytes is not kept: the row is done and its answer gone,
// so a repeat is answer_expired and never a second apply. Then the oldest answers go
// until the answers fit in max_bytes.
func (r *recordStore) settle(ctx context.Context, scope string, answer []byte, ok bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var keep any = answer // a nil []byte would bind as an empty blob, not NULL
	if !ok || int64(len(answer)) > r.set.MaxBytes/idempotencyAnswerShare {
		keep, answer = nil, nil
	}
	res, err := r.db.ExecContext(ctx, `UPDATE request_records SET state = ?, answer = ?, settled = ? WHERE scope = ? AND state = ?`,
		stateDone, keep, r.now(), scope, statePending)
	if err != nil {
		return fmt.Errorf("request record: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	r.size += int64(len(answer))
	return r.evict(ctx)
}

// evict clears the oldest answers while they are over max_bytes. Callers hold mu.
func (r *recordStore) evict(ctx context.Context) error {
	for r.size > r.set.MaxBytes {
		rows, err := r.db.QueryContext(ctx, `SELECT scope, octet_length(answer) FROM request_records WHERE answer IS NOT NULL ORDER BY settled LIMIT 64`)
		if err != nil {
			return fmt.Errorf("request record: %w", err)
		}
		type old struct {
			scope string
			n     int64
		}
		var olds []old
		for rows.Next() {
			var o old
			if err := rows.Scan(&o.scope, &o.n); err != nil {
				_ = rows.Close()
				return fmt.Errorf("request record: %w", err)
			}
			olds = append(olds, o)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil || len(olds) == 0 {
			return err
		}
		for _, o := range olds {
			if err := r.forgetAnswer(ctx, o.scope, o.n); err != nil {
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
func (r *recordStore) drop(ctx context.Context, scope string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, err := r.db.ExecContext(ctx, `DELETE FROM request_records WHERE scope = ? AND state = ? AND boot_epoch = ?`, scope, statePending, r.epoch)
	if err != nil {
		r.log.Warn().Err(err).Msg("request record: could not drop the key of a failed call")
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		r.rows -= n
	}
}

// reclaim gives a stale row to this process again, after the service said its change did
// not happen: the retry runs as new under this epoch.
func (r *recordStore) reclaim(ctx context.Context, scope string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, err := r.db.ExecContext(ctx, `UPDATE request_records SET boot_epoch = ?, created = ? WHERE scope = ? AND state = ?`, r.epoch, r.now(), scope, statePending)
	if err != nil {
		return fmt.Errorf("request record: %w", err)
	}
	return nil
}

// prune clears answers past ttl and deletes rows past key_ttl.
func (r *recordStore) prune(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	if r.set.TTL != Forever {
		if _, err := r.db.ExecContext(ctx, `UPDATE request_records SET answer = NULL WHERE answer IS NOT NULL AND settled < ?`, now.Add(-time.Duration(r.set.TTL))); err != nil {
			return fmt.Errorf("request record: %w", err)
		}
	}
	if r.set.KeyTTL != Forever {
		if _, err := r.db.ExecContext(ctx, `DELETE FROM request_records WHERE coalesce(settled, created) < ? AND NOT (state = 'pending' AND boot_epoch = ?)`, now.Add(-time.Duration(r.set.KeyTTL)), r.epoch); err != nil {
			return fmt.Errorf("request record: %w", err)
		}
	}
	if err := r.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(octet_length(answer)), 0) FROM request_records`).Scan(&r.rows, &r.size); err != nil {
		return fmt.Errorf("request record: %w", err)
	}
	if r.rows > maxIdempotencyEntries {
		return r.trimRows(ctx)
	}
	return nil
}

// trimRows deletes the oldest finished rows while there are too many. A pending row is
// kept: it is the only fact about a call that may have changed something. Callers hold mu.
func (r *recordStore) trimRows(ctx context.Context) error {
	res, err := r.db.ExecContext(ctx, `DELETE FROM request_records WHERE scope IN (SELECT scope FROM request_records WHERE state = ? ORDER BY settled LIMIT ?)`,
		stateDone, r.rows-maxIdempotencyEntries+1024)
	if err != nil {
		return fmt.Errorf("request record: %w", err)
	}
	n, _ := res.RowsAffected()
	r.rows -= n
	return nil
}

// RecordStats is the size of the stored record: rows, bytes of kept answers and the
// age of the oldest row, so a long retention can be watched.
type RecordStats struct {
	Rows, AnswerBytes int64
	Oldest            time.Duration
}

// RecordStats reports the size of the request record.
func (g *Gateway) RecordStats(ctx context.Context) (RecordStats, error) {
	var s RecordStats
	var oldest sql.NullTime
	err := g.rec.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(octet_length(answer)), 0), min(created) FROM request_records`).Scan(&s.Rows, &s.AnswerBytes, &oldest)
	if oldest.Valid {
		s.Oldest = time.Since(oldest.Time)
	}
	return s, err
}

// idemClaim is a keyed call that runs: finish settles its row, drop forgets the key.
type idemClaim struct {
	rec   *recordStore
	ctx   context.Context
	scope string
	done  bool
}

// claim starts a keyed call. A key seen before with the same request gives its answer to
// replay; while that first call still runs it is Aborted; with another request it is
// InvalidArgument. A row a stopped process left pending is answered by the restart rule
// (atlas/rfc/0049): operation_in_progress inside the settle window, then the service's
// word (Options.Outcome), else operation_outcome_unknown. Authentication and the write
// gate ran before this, so a caller who may not make the call never reaches a stored
// answer.
func (g *Gateway) claim(ctx context.Context, v *visit, surface, person, token string, rpc *transcode.Rpc, req proto.Message) (*idemClaim, proto.Message, error) {
	if v == nil || v.key == "" || !keyed(rpc) {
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
	kind, answer, err := r.claim(ctx, scope, rpc, print)
	if err != nil {
		return nil, nil, status.Errorf(codes.Internal, "idempotency: %v", err)
	}
	c := &idemClaim{rec: r, ctx: g.ctx, scope: scope}
	switch kind {
	case recordNew:
		return c, nil, nil
	case recordReused:
		return nil, nil, status.Error(codes.InvalidArgument, "this Idempotency-Key was used for another request")
	case recordRunning:
		return nil, nil, status.Error(codes.Aborted, "a request with this Idempotency-Key is still running")
	case recordExpired:
		return nil, nil, ReasonStatus(codes.FailedPrecondition, ReasonAnswerExpired, "this Idempotency-Key was applied, and its first answer is no longer kept; the call is not run again", nil)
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
		if err := g.rec.reclaim(ctx, c.scope); err != nil {
			return nil, nil, status.Errorf(codes.Internal, "idempotency: %v", err)
		}
		return c, nil, nil
	case outcome == OutcomeHappened && out != nil:
		c.finish(out)
		v.setHeader(surface, HeaderIdempotencyReplayed, "true")
		return nil, out, nil
	}
	return nil, nil, ReasonStatus(codes.FailedPrecondition, ReasonOperationOutcomeUnknown,
		"this Idempotency-Key was running when the gateway stopped, and nothing can say whether its change happened; read the state to find out, and repeat the change with a new key if it did not", nil)
}

// finish settles the row of a call that went well. If the write fails the row stays
// pending: the change is there and no second apply can happen.
func (c *idemClaim) finish(out proto.Message) {
	if c == nil || c.done {
		return
	}
	c.done = true
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(out)
	if b == nil { // an empty answer is still an answer
		b = []byte{}
	}
	if err := c.rec.settle(c.ctx, c.scope, b, err == nil); err != nil {
		c.rec.log.Warn().Err(err).Msg("request record: the answer of a call that went well is not stored")
	}
}

// drop forgets the key of a call that failed or was never read to the end, so it may be
// sent again.
func (c *idemClaim) drop() {
	if c == nil || c.done {
		return
	}
	c.done = true
	c.rec.drop(c.ctx, c.scope)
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
