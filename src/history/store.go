package history

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/rs/zerolog/log"

	"github.com/inorbithr/ahto/src/adapters/duckdb"
)

// Options are what the node gives the store besides its settings.
type Options struct {
	// Now is the wall clock; nil is time.Now. Tests set it.
	Now func() time.Time
}

// SweepEvery is how often Run ends old history and the parts that got no event.
const SweepEvery = orphanAge

// ErrNotFound is a session or part that is not the caller's.
var ErrNotFound = errors.New("not found")

// ErrFull is a write the disk had no room for.
var ErrFull = errors.New("the disk is full")

// Store is the history of one node. It is safe for concurrent use: a write, a forget and
// the rewrite of the file exclude every other call; reads run beside each other.
type Store struct {
	mu     sync.RWMutex
	db     *duckdb.DB // guarded by mu; nil when a rewrite could not open the file again
	closed bool       // guarded by mu
	file   duckdb.StoreFile
	// openFile opens the store's file. Tests replace it.
	openFile func(context.Context) (*duckdb.DB, error)
	keepDays int
	maxBytes int64
	nowFunc  func() time.Time
	// One coder of each kind for the store: EncodeAll and DecodeAll are safe for
	// concurrent use and take a new buffer per call.
	enc      *zstd.Encoder
	dec      *zstd.Decoder
	nextPart int64 // guarded by mu
	full     atomic.Bool
}

// compactSuffix is the file a rewrite is made in, beside the store.
const compactSuffix = ".compact"

// Open opens (or makes) the store file, finishes a forget a stop left unfinished and ends
// what is past its end. The file is private: its folder is this user's alone and the file
// is 0600 (duckdb.StoreFile).
func Open(ctx context.Context, s Settings, o Options) (*Store, error) {
	st := &Store{
		file:     duckdb.StoreFile{Name: "history", Migrations: "history", Key: "history.path", Path: s.Path, Private: true, Limits: s.Limits},
		keepDays: s.KeepDays, maxBytes: s.MaxBytes, nowFunc: o.Now,
	}
	var err error
	if st.enc, err = zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderCRC(true)); err != nil {
		return nil, err
	}
	if st.dec, err = zstd.NewReader(nil, zstd.WithDecoderConcurrency(0), zstd.WithDecoderMaxMemory(MaxPartBytes)); err != nil {
		return nil, err
	}
	st.openFile = func(ctx context.Context) (*duckdb.DB, error) {
		db, _, err := duckdb.OpenStore(ctx, st.file)
		return db, err
	}
	if st.db, err = st.openFile(ctx); err != nil {
		return nil, err
	}
	// What a stop left behind holds history: a rewrite that did not finish, and spilled
	// pages. They go only once the file is ours: before that they may be those of the
	// process that holds it.
	if err := removeAll(s.Path+compactSuffix, s.Path+compactSuffix+".wal", s.Path+".tmp"); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("history store %s: %w", s.Path, err)
	}
	if err := st.start(ctx); err != nil {
		_ = st.Close()
		return nil, fmt.Errorf("history store %s: %w", s.Path, err)
	}
	return st, nil
}

func (st *Store) start(ctx context.Context) error {
	if err := st.db.QueryRowContext(ctx, "SELECT coalesce(max(part_no), 0) + 1 FROM history_parts").Scan(&st.nextPart); err != nil {
		return err
	}
	if err := st.finishForgets(ctx); err != nil {
		return err
	}
	return st.sweepAll(ctx)
}

func removeAll(paths ...string) error {
	for _, p := range paths {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the file and removes what DuckDB spilled beside it.
func (st *Store) Close() error {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.closed = true
	err := st.enc.Close()
	st.dec.Close()
	if st.db != nil {
		err = errors.Join(err, st.db.Close())
	}
	return errors.Join(err, removeAll(st.file.Path+".tmp"))
}

// reopen opens the file when a rewrite left it shut; the caller holds mu. A caller that
// gives up does not stop it: the store is everybody's.
func (st *Store) reopen(ctx context.Context) error {
	if st.db != nil {
		return nil
	}
	if st.closed {
		return errors.New("the history store is closed")
	}
	db, err := st.openFile(context.WithoutCancel(ctx))
	if err != nil {
		return err
	}
	st.db = db
	return nil
}

// lock takes the write lock with the file open.
func (st *Store) lock(ctx context.Context) (unlock func(), err error) {
	st.mu.Lock()
	if err := st.reopen(ctx); err != nil {
		st.mu.Unlock()
		return nil, err
	}
	return st.mu.Unlock, nil
}

// rlock takes the read lock with the file open.
func (st *Store) rlock(ctx context.Context) (unlock func(), err error) {
	for {
		st.mu.RLock()
		if st.db != nil {
			return st.mu.RUnlock, nil
		}
		st.mu.RUnlock()
		if unlock, err = st.lock(ctx); err != nil {
			return nil, err
		}
		unlock()
	}
}

// Run ends old history every SweepEvery until ctx ends.
func (st *Store) Run(ctx context.Context) {
	t := time.NewTicker(SweepEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			unlock, err := st.lock(ctx)
			if err == nil {
				err = st.sweepAll(ctx)
				unlock()
			}
			if err != nil && ctx.Err() == nil {
				log.Warn().Err(err).Msg("history: ending old rows failed; it runs again")
			}
		}
	}
}

// now is the clock in UTC, cut to the microseconds DuckDB keeps.
func (st *Store) now() time.Time {
	f := st.nowFunc
	if f == nil {
		f = time.Now
	}
	return f().UTC().Truncate(time.Microsecond)
}

func midnight(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

// write runs fn in one transaction on one connection; the caller holds mu. A disk with no
// room is ErrFull, and the status says so until a write succeeds.
func (st *Store) write(ctx context.Context, fn func(conn *sql.Conn, tx *sql.Tx) error) (err error) {
	defer func() {
		switch {
		case err == nil:
			st.full.Store(false)
		case strings.Contains(err.Error(), "No space left"):
			st.full.Store(true)
			err = fmt.Errorf("%w: %w", ErrFull, err)
		}
	}()
	conn, err := st.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(conn, tx); err != nil {
		return err
	}
	return tx.Commit()
}

// compact rewrites the file, so it holds no byte of a removed row; the caller holds mu.
// The new file is made beside the old one, then takes its name.
func (st *Store) compact(ctx context.Context) error {
	path := st.file.Path
	next := path + compactSuffix
	if err := removeAll(next, next+".wal"); err != nil {
		return err
	}
	if err := st.copyTo(ctx, next); err != nil {
		return errors.Join(err, removeAll(next, next+".wal"))
	}
	if err := errors.Join(os.Chmod(next, 0o600), syncPath(next)); err != nil {
		return err
	}
	// From here the handle is gone: a failure to open again leaves none, and the next use
	// tries again.
	err := st.db.Close()
	st.db = nil
	// The old write-ahead log holds old rows and must not be read into the new file.
	if err == nil {
		err = removeAll(path + ".wal")
	}
	if err == nil {
		err = os.Rename(next, path)
	}
	if err == nil {
		err = syncPath(filepath.Dir(path))
	}
	return errors.Join(err, st.reopen(ctx), removeAll(next, next+".wal"))
}

func (st *Store) copyTo(ctx context.Context, next string) (err error) {
	conn, err := st.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var current string
	if err := conn.QueryRowContext(ctx, "SELECT current_database()").Scan(&current); err != nil {
		return err
	}
	// ATTACH and COPY take no parameters: the path is the operator's setting and the name
	// is DuckDB's own, both quoted.
	for _, q := range []string{
		"CHECKPOINT",
		"ATTACH '" + strings.ReplaceAll(next, "'", "''") + "' AS history_next",
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	// Also when the copy fails, on a full disk say: still attached, the name would stop
	// every later rewrite.
	defer func() {
		_, detachErr := conn.ExecContext(context.WithoutCancel(ctx), "DETACH history_next")
		err = errors.Join(err, detachErr)
	}()
	_, err = conn.ExecContext(ctx, `COPY FROM DATABASE "`+strings.ReplaceAll(current, `"`, `""`)+`" TO history_next`) //nolint:gosec // the name is DuckDB's own, quoted
	return err
}

func syncPath(path string) error {
	f, err := os.Open(path) //nolint:gosec // the store's own file or folder
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// marks is "?, ?, ?" for n parameters.
func marks(n int) string {
	return strings.TrimSuffix(strings.Repeat("?, ", n), ", ")
}

// each calls scan for every row of the query.
func each(ctx context.Context, q interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, query string, args []any, scan func(*sql.Rows) error,
) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
