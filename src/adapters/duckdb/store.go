package duckdb

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/inorbithr/ahto/src/adapters"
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
	// Threads is how many threads DuckDB uses; 0 leaves it to DuckDB.
	Threads int `yaml:"-"`
	// MemoryLimit is DuckDB's memory limit, such as "640MiB"; empty leaves it to DuckDB.
	MemoryLimit string `yaml:"-"`
}

// OpenStore opens (or makes) the file read-write and brings its schema up to date. The
// folder is made 0700 when it is missing. It fails, saying so, when another process
// holds the file. Every error names the store and its path.
func OpenStore(ctx context.Context, f StoreFile) (*DB, Settings, error) {
	ds := Settings{Path: f.Path, Threads: f.Limits.Threads, MemoryLimit: f.Limits.MemoryLimit}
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
	var threads int
	var memory string
	if err := db.QueryRowContext(ctx, "SELECT current_setting('threads'), current_setting('memory_limit')").Scan(&threads, &memory); err == nil {
		log.Debug().Str("store", f.Name).Str("path", f.Path).Int("threads", threads).Str("memory_limit", memory).Msg("store opened")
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
