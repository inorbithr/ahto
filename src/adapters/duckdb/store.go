package duckdb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/inorbithr/ahto/src/adapters"
	"github.com/inorbithr/ahto/src/internal/atomicfile"
	"github.com/inorbithr/ahto/src/internal/datadir"
	"github.com/rs/zerolog/log"
)

// StoreFile is a DuckDB file one of ahto's packages keeps its own tables in: the task
// store, the run table, the debug store.
type StoreFile struct {
	Name       string // what errors call it: "task", "run", "debug"
	Migrations string // the folder of its migrations: "tasks", "runs", "debug"
	Key        string // the setting that moves it: "tasks.path"
	Path       string
	// Private keeps the file to this user: its folder must be this user's alone
	// (datadir.Private), and the file and its write-ahead log are made 0600.
	Private bool
	// Limits cap the threads and memory of the store's DuckDB; the zero value leaves both
	// to DuckDB. A node gets them from lake.Limits.StoreEngine.
	Limits StoreLimits
}

// StoreLimits are the threads and the memory_limit a store opens its DuckDB with.
type StoreLimits struct {
	// Threads is how many threads DuckDB uses, and how many more for I/O; 0 leaves both to DuckDB.
	Threads int `yaml:"-"`
	// MemoryLimit is DuckDB's memory limit, such as "640MiB"; empty leaves it to DuckDB.
	MemoryLimit string `yaml:"-"`
}

// OpenStore opens (or makes) the file read-write and brings its schema up to date. The
// folder is made 0700 when it is missing. It fails, saying so, when another process
// holds the file. Every error names the store and its path.
func OpenStore(ctx context.Context, f StoreFile) (*DB, Settings, error) {
	ds := Settings{Path: f.Path, Threads: f.Limits.Threads, MemoryLimit: f.Limits.MemoryLimit}
	if n := f.Limits.Threads; n > 0 {
		// DuckDB has threads for I/O beside threads, four for each CPU unless told otherwise.
		ds.Options = map[string]string{"async_threads": strconv.Itoa(n)}
	}
	ds.SetDefaults()
	fail := func(err error) (*DB, Settings, error) {
		return nil, ds, fmt.Errorf("%s store %s: %w", f.Name, f.Path, err)
	}
	if f.Path == "" {
		return nil, ds, fmt.Errorf("%s is empty and there is no home folder to default to", f.Key)
	}
	dir := filepath.Dir(f.Path)
	if f.Private {
		if err := datadir.Private(dir); err != nil {
			return fail(err)
		}
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	db, err := Open(ctx, ds)
	if err != nil {
		if strings.Contains(err.Error(), "Conflicting lock") {
			err = fmt.Errorf("another process holds it (often another `ahto serve`); stop it, or give this gateway its own file with %s or its own XDG_DATA_HOME: %w", f.Key, err)
		}
		return fail(err)
	}
	if f.Private {
		err = chmodPrivate(f.Path, f.Path+".wal")
	}
	if err == nil {
		var m *adapters.Migrator
		if m, err = adapters.NewMigrator(f.Migrations, Kind, db, &ds); err == nil {
			_, err = m.Up(ctx)
		}
	}
	if err != nil {
		_ = db.Close()
		return fail(err)
	}
	// What DuckDB reports, not what was asked for: it is the proof the limits took.
	var threads, async int
	var memory string
	if err := db.QueryRowContext(ctx, "SELECT current_setting('threads'), current_setting('async_threads'), current_setting('memory_limit')").Scan(&threads, &async, &memory); err == nil {
		log.Debug().Str("store", f.Name).Str("path", f.Path).Int("threads", threads).Int("async_threads", async).Str("memory_limit", memory).Msg("store opened")
	}
	return db, ds, nil
}

// chmodPrivate makes each file that exists 0600.
func chmodPrivate(paths ...string) error {
	for _, p := range paths {
		if err := os.Chmod(p, 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// rewriteSuffix is the file a rewrite is made in, beside the store.
const rewriteSuffix = ".compact"

// Rewrite writes the file anew, so it holds no byte of a removed row. The new file is made
// beside the old one, then takes its name. db is the open store, and the caller keeps every
// other use of it out until Rewrite returns. closed says db is closed, with or without an
// error: open the file again with OpenStore. Otherwise db is as it was. A caller that must
// have the result gives a ctx that does not end (context.WithoutCancel). DuckDB cannot copy a
// table with a foreign key to itself.
func (f StoreFile) Rewrite(ctx context.Context, db *DB) (closed bool, err error) {
	next := f.Path + rewriteSuffix
	defer func() { err = errors.Join(err, removeAll(next, next+".wal")) }()
	if err := removeAll(next, next+".wal"); err != nil {
		return false, err
	}
	if err := copyDatabase(ctx, db, next); err != nil {
		// Out of memory while it builds an index, DuckDB gives up the whole database: every
		// later statement fails until the file is opened again.
		if _, dead := db.ExecContext(context.WithoutCancel(ctx), "SELECT 1"); dead != nil {
			return true, errors.Join(err, db.Close())
		}
		return false, err
	}
	mode := fs.FileMode(0o600)
	if !f.Private {
		info, err := os.Stat(f.Path)
		if err != nil {
			return false, err
		}
		mode = info.Mode().Perm()
	}
	if err := errors.Join(os.Chmod(next, mode), syncFile(next)); err != nil {
		return false, err
	}
	if err := db.Close(); err != nil {
		return true, err
	}
	// The old write-ahead log holds old rows and must not be read into the new file.
	if err := removeAll(f.Path + ".wal"); err != nil {
		return true, err
	}
	if err := os.Rename(next, f.Path); err != nil {
		return true, err
	}
	dir, err := os.OpenRoot(filepath.Dir(f.Path))
	if err != nil {
		return true, err
	}
	defer func() { _ = dir.Close() }()
	return true, atomicfile.SyncDir(dir, ".")
}

// RemoveLeftovers removes what a process that was killed left beside the file: a rewrite not
// finished, and what DuckDB spilled. Call it only with the store open: before that they may be
// those of the process that holds it.
func (f StoreFile) RemoveLeftovers() error {
	return removeAll(f.Path+rewriteSuffix, f.Path+rewriteSuffix+".wal", f.Path+".tmp")
}

func copyDatabase(ctx context.Context, db *DB, next string) (err error) {
	conn, err := db.Conn(ctx)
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
		"ATTACH '" + strings.ReplaceAll(next, "'", "''") + "' AS store_rewrite",
	} {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	// Also when the copy fails, on a full disk say: still attached, the name would stop
	// every later rewrite.
	defer func() {
		_, detachErr := conn.ExecContext(context.WithoutCancel(ctx), "DETACH store_rewrite")
		err = errors.Join(err, detachErr)
	}()
	_, err = conn.ExecContext(ctx, `COPY FROM DATABASE "`+strings.ReplaceAll(current, `"`, `""`)+`" TO store_rewrite`) //nolint:gosec // the name is DuckDB's own, quoted
	return err
}

func removeAll(paths ...string) error {
	for _, p := range paths {
		if err := os.RemoveAll(p); err != nil {
			return err
		}
	}
	return nil
}

// syncFile flushes a file written by path; Windows flushes only one open for writing.
func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0) //nolint:gosec // the store's own file
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}
