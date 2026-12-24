// Package duck is the stored request record: a record.Table over a DuckDB file of the
// gateway's own (atlas/rfc/0049, A2). `ahto serve` opens it and gives it to the gateway;
// the light build does not link this package, so it has no DuckDB.
package duck

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/adapters/duckdb"
	"github.com/inorbithr/ahto/src/internal/sysmem"
	"github.com/inorbithr/ahto/src/protocol/record"
	"github.com/rs/zerolog/log"
)

const secretName = "token_key"

// rewrittenName is the row of request_meta that says for which methods (its value) the file was
// written anew after their answers went. Without it the file may hold their bytes, also of
// answers that aged out long before: DuckDB leaves them. A rewrite that failed, or that a stop
// cut off, sets no mark and is made at the next start.
const rewrittenName = "rewritten_without"

// rewriteKiB is the memory DuckDB may use while the file is written anew, before the gateway
// serves, for a store with a limit of own KiB on a machine (or in a cgroup) of total bytes, 0
// when unknown. The index of the keys is built in memory and cannot spill: a full record of a
// million keys failed with 192 MiB and passed with 256 (2026-12-24), and a store gets 128 on a
// small node. So it is 512 MiB, but at most half of the machine: a start the system kills for
// its memory would be killed again at every start, and a rewrite that fails is only a warning.
func rewriteKiB(own int64, total uint64) int64 {
	most := int64(512 << 10)
	if total > 0 {
		most = int64(min(total/2/1024, uint64(most))) //nolint:gosec // at most 512 << 10
	}
	return max(most, own)
}

// Table is a record.Table in DuckDB: the tables request_records and request_meta.
type Table struct {
	db     *sql.DB
	duck   *duckdb.DB
	file   duckdb.StoreFile // its Path is empty for a table in memory
	fresh  bool             // Open made the file: it never held an answer
	closeF func() error
	once   sync.Once
	err    error
}

var _ record.Table = (*Table)(nil)

// Open opens the file at path (made 0600 in a folder that is this user's alone) and brings
// its schema up to date with the migrations the stores share. An empty path is a database in
// memory, gone at Close.
func Open(ctx context.Context, path string, limits duckdb.StoreLimits) (*Table, error) {
	t := &Table{file: duckdb.StoreFile{Name: "request record", Migrations: "requests", Key: "protocol.limits.idempotency.path", Path: path, Private: true, Limits: limits}}
	var db *duckdb.DB
	var err error
	if path != "" {
		_, statErr := os.Stat(path)
		t.fresh = errors.Is(statErr, fs.ErrNotExist)
		db, _, err = duckdb.OpenStore(ctx, t.file)
	} else {
		db, err = openMemory(ctx)
	}
	if err != nil {
		return nil, err
	}
	t.use(db)
	if path != "" {
		if err := t.file.RemoveLeftovers(); err != nil {
			log.Warn().Err(err).Msg("request record: what an earlier stop left beside the file could not be removed")
		}
	}
	return t, nil
}

func (t *Table) use(db *duckdb.DB) { t.db, t.duck, t.closeF = db.SQLDB(), db, db.Close }

// openMemory is a database with no file. It uses one thread and little memory.
func openMemory(ctx context.Context) (*duckdb.DB, error) {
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

// Stored marks the table as one that survives a restart (record.Stored).
func (t *Table) Stored() {}

// Close closes the file; a second call does nothing.
func (t *Table) Close() error {
	t.once.Do(func() { t.err = t.closeF() })
	return t.err
}

func wrap(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("request record: %w", err)
}

func (t *Table) Get(ctx context.Context, scope string) (record.Row, bool, error) {
	r := record.Row{Scope: scope}
	var gone bool
	var settled sql.NullTime
	err := t.db.QueryRowContext(ctx, `SELECT method, caller, fingerprint, state, answer, answer IS NULL, boot_epoch, created, settled FROM request_records WHERE scope = ?`, scope).
		Scan(&r.Method, &r.Caller, &r.Print, &r.State, &r.Answer, &gone, &r.Epoch, &r.Created, &settled)
	if errors.Is(err, sql.ErrNoRows) {
		return record.Row{}, false, nil
	}
	if err != nil {
		return record.Row{}, false, wrap(err)
	}
	r.HasAnswer = !gone
	if settled.Valid {
		r.Settled = settled.Time
	}
	return r, true, nil
}

func (t *Table) Insert(ctx context.Context, r record.Row) error {
	_, err := t.db.ExecContext(ctx, `INSERT INTO request_records (scope, method, caller, fingerprint, state, boot_epoch, created) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		r.Scope, r.Method, r.Caller, r.Print, r.State, r.Epoch, r.Created)
	return wrap(err)
}

func (t *Table) Delete(ctx context.Context, scope string) error {
	_, err := t.db.ExecContext(ctx, `DELETE FROM request_records WHERE scope = ?`, scope)
	return wrap(err)
}

func (t *Table) Settle(ctx context.Context, scope string, answer []byte, keep bool, at time.Time) (bool, error) {
	var a any // a nil []byte would bind as an empty blob, not NULL
	if keep {
		if answer == nil {
			answer = []byte{}
		}
		a = answer
	}
	res, err := t.db.ExecContext(ctx, `UPDATE request_records SET state = ?, answer = ?, settled = ? WHERE scope = ? AND state = ?`, record.Done, a, at, scope, record.Pending)
	if err != nil {
		return false, wrap(err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (t *Table) Replayed(ctx context.Context, scope string, at time.Time) error {
	_, err := t.db.ExecContext(ctx, `UPDATE request_records SET replays = replays + 1, last_replay = ? WHERE scope = ?`, at, scope)
	return wrap(err)
}

func (t *Table) DropPending(ctx context.Context, scope, epoch string) (bool, error) {
	res, err := t.db.ExecContext(ctx, `DELETE FROM request_records WHERE scope = ? AND state = ? AND boot_epoch = ?`, scope, record.Pending, epoch)
	if err != nil {
		return false, wrap(err)
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (t *Table) Reclaim(ctx context.Context, scope, epoch string, at time.Time) (bool, error) {
	res, err := t.db.ExecContext(ctx, `UPDATE request_records SET boot_epoch = ?, created = ? WHERE scope = ? AND state = ? AND boot_epoch <> ?`, epoch, at, scope, record.Pending, epoch)
	if err != nil {
		return false, wrap(err)
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (t *Table) ClearAnswer(ctx context.Context, scope string) error {
	_, err := t.db.ExecContext(ctx, `UPDATE request_records SET answer = NULL WHERE scope = ?`, scope)
	return wrap(err)
}

// ClearMethods also writes a file that may have held such an answer anew, once, so no byte of
// one stays. A rewrite that fails is a warning and is tried again at the next start.
func (t *Table) ClearMethods(ctx context.Context, methods []string) error {
	tx, err := t.db.BeginTx(ctx, nil)
	if err != nil {
		return wrap(err)
	}
	defer func() { _ = tx.Rollback() }()
	var cleared int64
	for _, m := range methods {
		res, err := tx.ExecContext(ctx, `UPDATE request_records SET answer = NULL WHERE method = ? AND answer IS NOT NULL`, m)
		if err != nil {
			return wrap(err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return wrap(err)
		}
		cleared += n
	}
	if cleared > 0 { // written by an older ahto, perhaps after a rewrite
		t.fresh = false
		if _, err := tx.ExecContext(ctx, `DELETE FROM request_meta WHERE name = ?`, rewrittenName); err != nil {
			return wrap(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return wrap(err)
	}
	if t.file.Path == "" {
		return nil
	}
	of := slices.Clone(methods)
	slices.Sort(of)
	return t.rewriteOnce(ctx, strings.Join(of, " "))
}

// rewriteOnce writes the file anew unless its mark says that this was done for these methods.
// Nothing else may use the table meanwhile. Its error means that the table cannot be used.
func (t *Table) rewriteOnce(ctx context.Context, methods string) error {
	var done string
	if err := t.db.QueryRowContext(ctx, `SELECT coalesce(max(value), '') FROM request_meta WHERE name = ?`, rewrittenName).Scan(&done); err != nil {
		return wrap(err)
	}
	if done == methods {
		return nil
	}
	if !t.fresh {
		if ok, err := t.rewrite(ctx); err != nil || !ok {
			return err
		}
	}
	_, err := t.db.ExecContext(ctx, `INSERT OR REPLACE INTO request_meta (name, value) VALUES (?, ?)`, rewrittenName, methods)
	return wrap(err)
}

// rewrite writes the file anew and says whether it did; a failure it could live with is a
// warning.
func (t *Table) rewrite(ctx context.Context) (bool, error) {
	ctx = context.WithoutCancel(ctx)
	var kib int64 // a node gives the limit in KiB; any other text is left as it is
	if _, err := fmt.Sscanf(t.file.Limits.MemoryLimit, "%dKiB", &kib); err == nil {
		if _, err := t.db.ExecContext(ctx, fmt.Sprintf("SET memory_limit = '%dKiB'", rewriteKiB(kib, sysmem.Total()))); err != nil {
			return false, wrap(err)
		}
	}
	closed, err := t.file.Rewrite(ctx, t.duck)
	if err != nil && !closed { // open it again with the store's own limit
		closed, err = true, errors.Join(err, t.duck.Close())
	}
	if closed {
		db, _, openErr := duckdb.OpenStore(ctx, t.file)
		if openErr != nil {
			return false, errors.Join(wrap(err), openErr)
		}
		t.use(db)
	}
	if err != nil {
		log.Warn().Err(err).Msg("request record: the file could not be written anew, so it may still hold bytes of answers that were dropped; the next start tries again")
		return false, nil
	}
	return true, nil
}

func (t *Table) OldestAnswers(ctx context.Context, n int) ([]record.Answer, error) {
	rows, err := t.db.QueryContext(ctx, `SELECT scope, octet_length(answer) FROM request_records WHERE answer IS NOT NULL ORDER BY settled LIMIT ?`, n)
	if err != nil {
		return nil, wrap(err)
	}
	var out []record.Answer
	for rows.Next() {
		var a record.Answer
		if err := rows.Scan(&a.Scope, &a.Size); err != nil {
			_ = rows.Close()
			return nil, wrap(err)
		}
		out = append(out, a)
	}
	return out, wrap(errors.Join(rows.Err(), rows.Close()))
}

func (t *Table) Prune(ctx context.Context, answers, keys time.Time, epoch string) error {
	if !answers.IsZero() {
		if _, err := t.db.ExecContext(ctx, `UPDATE request_records SET answer = NULL WHERE answer IS NOT NULL AND settled < ?`, answers); err != nil {
			return wrap(err)
		}
	}
	if !keys.IsZero() {
		if _, err := t.db.ExecContext(ctx, `DELETE FROM request_records WHERE coalesce(settled, created) < ? AND NOT (state = ? AND boot_epoch = ?)`, keys, record.Pending, epoch); err != nil {
			return wrap(err)
		}
	}
	return nil
}

func (t *Table) Callers(ctx context.Context) (map[string]int64, error) {
	rows, err := t.db.QueryContext(ctx, `SELECT caller, count(*) FROM request_records GROUP BY caller`)
	if err != nil {
		return nil, wrap(err)
	}
	out := map[string]int64{}
	for rows.Next() {
		var c string
		var n int64
		if err := rows.Scan(&c, &n); err != nil {
			_ = rows.Close()
			return nil, wrap(err)
		}
		out[c] = n
	}
	return out, wrap(errors.Join(rows.Err(), rows.Close()))
}

func (t *Table) Totals(ctx context.Context) (record.Totals, error) {
	var tot record.Totals
	var oldest sql.NullTime
	err := t.db.QueryRowContext(ctx, `SELECT count(*), coalesce(sum(octet_length(answer)), 0), min(created) FROM request_records`).Scan(&tot.Rows, &tot.AnswerBytes, &oldest)
	if oldest.Valid {
		tot.Oldest = oldest.Time
	}
	return tot, wrap(err)
}

func (t *Table) Secret(ctx context.Context) ([]byte, error) {
	var v string
	err := t.db.QueryRowContext(ctx, `SELECT value FROM request_meta WHERE name = ?`, secretName).Scan(&v)
	if err == nil {
		return hex.DecodeString(v)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, wrap(err)
	}
	k := record.NewSecret()
	if _, err := t.db.ExecContext(ctx, `INSERT INTO request_meta (name, value) VALUES (?, ?)`, secretName, hex.EncodeToString(k)); err != nil {
		return nil, wrap(err)
	}
	return k, nil
}
