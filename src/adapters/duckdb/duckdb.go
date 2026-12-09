// Package duckdb is the DuckDB adapter, on duckdb-go through database/sql. DuckDB runs
// inside the process and is linked through cgo, so a program that imports this package
// is built with CGO_ENABLED=1.
//
// The settings open a database and set it up: extensions, secrets (cloud credentials
// and the like), attached databases and statements for every new connection. DB adds
// what DuckDB has beyond database/sql: bulk appends, Parquet export and import,
// attach and detach, checkpoints, query profiles, and functions written in Go (scalar,
// table and replacement scan), given to OpenWith or to DB.Register. With
// -tags=duckdb_arrow it also reads and writes Arrow record batches; ArrowBuilt says
// which build this is.
package duckdb

import (
	"context"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"

	driver "github.com/duckdb/duckdb-go/v2"

	"github.com/inorbithr/ahto/src/adapters"
)

// Kind is the name of this adapter in the config.
const Kind = "duckdb"

// ErrArrowNotBuilt is the error of the Arrow methods in a build without
// -tags=duckdb_arrow; ArrowBuilt says which build this is.
var ErrArrowNotBuilt = errors.New("duckdb: built without -tags=duckdb_arrow, so there is no Arrow interface")

func init() { adapters.Register(Kind, Open) }

// DB is an open DuckDB database: a *sql.DB with a kind, and the helpers of this package.
type DB struct {
	*adapters.SQL
	connector *driver.Connector
}

// Options are what a program gives in Go when it opens a database, next to the
// Settings of the config: the Go functions SQL may call, and a replacement scan.
type Options struct {
	// Functions are registered once setup is done and before the first pooled
	// connection runs Settings.Init, so an init statement may call them.
	Functions []Function
	// ReplacementScan is asked about a table name DuckDB does not know; see
	// DB.ReplacementScan.
	ReplacementScan driver.ReplacementScanCallback
}

var accessModes = []string{"read_write", "read_only"}

// Settings say which DuckDB database to open.
type Settings struct {
	// Path is the database file; empty is a database in memory that is gone at Close.
	Path string `yaml:"path"`
	// AccessMode is read_write or read_only. One process may write a file at a time.
	AccessMode string `yaml:"access_mode"`
	// Threads is how many threads DuckDB uses; 0 leaves it to DuckDB.
	Threads int `yaml:"threads"`
	// MemoryLimit is the most memory DuckDB uses, such as "2GB"; empty leaves it to DuckDB.
	MemoryLimit string `yaml:"memory_limit"`
	// TempDirectory is where DuckDB spills what does not fit in memory; empty leaves it
	// to DuckDB (next to the file, or ".tmp" for a database in memory).
	TempDirectory string `yaml:"temp_directory"`
	// MaxTempDirectorySize caps what DuckDB spills into TempDirectory, such as "4GB"; empty
	// leaves DuckDB's default (90% of the free space).
	MaxTempDirectorySize string `yaml:"max_temp_directory_size"`
	// Options are other DuckDB configuration options, by name.
	Options map[string]string `yaml:"options,omitempty"`
	// Extensions are loaded when the database opens, in order.
	Extensions []Extension `yaml:"extensions,omitempty"`
	// Secrets are created when the database opens, after the extensions. They live in
	// memory only and are never written to disk.
	Secrets []SecretSettings `yaml:"secrets,omitempty"`
	// Attach are other databases attached when the database opens, after the secrets.
	Attach []Attachment `yaml:"attach,omitempty"`
	// Init are statements run on every new connection of the pool, in order, such as
	// "USE lake" or "SET search_path = 'main,lake'". They hold no secret.
	Init []string      `yaml:"init,omitempty"`
	Pool adapters.Pool `yaml:"pool"`
	// Migrations say where the record of schema migrations is kept and whether they
	// run at open.
	Migrations adapters.Migrations `yaml:"migrations"`
}

// SetDefaults fills a read-write database in memory.
//
// It also turns off DuckDB's autoinstall and autoload of known extensions, so no query
// downloads code at run time: an extension is installed only when Extensions says so.
// Options may turn either back on.
func (s *Settings) SetDefaults() {
	s.AccessMode = "read_write"
	if s.Options == nil {
		s.Options = map[string]string{}
	}
	for _, k := range []string{"autoinstall_known_extensions", "autoload_known_extensions"} {
		if _, ok := s.Options[k]; !ok {
			s.Options[k] = "false"
		}
	}
	s.Pool.SetDefaults()
	s.Migrations.SetDefaults()
}

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	var errs []error
	if !slices.Contains(accessModes, s.AccessMode) {
		errs = append(errs, fmt.Errorf("access_mode %q is not one of %v", s.AccessMode, accessModes))
	}
	if s.Path == "" && s.AccessMode == "read_only" {
		errs = append(errs, errors.New("a database in memory cannot be read_only"))
	}
	if s.Threads < 0 {
		errs = append(errs, errors.New("threads is 0 or more"))
	}
	errs = append(errs, s.validateSetup()...)
	return errors.Join(append(errs, s.Pool.Validate(), s.Migrations.Validate())...)
}

// DSN is the data source name the settings make.
func (s Settings) DSN() string {
	q := url.Values{}
	for k, v := range s.Options {
		q.Set(k, v)
	}
	q.Set("access_mode", s.AccessMode)
	if s.Threads > 0 {
		q.Set("threads", strconv.Itoa(s.Threads))
	}
	if s.MemoryLimit != "" {
		q.Set("memory_limit", s.MemoryLimit)
	}
	if s.TempDirectory != "" {
		q.Set("temp_directory", s.TempDirectory)
	}
	if s.MaxTempDirectorySize != "" {
		q.Set("max_temp_directory_size", s.MaxTempDirectorySize)
	}
	return s.Path + "?" + q.Encode()
}

// Open opens the database, making the directory of its file when it is missing, and
// sets it up: extensions, then secrets, then attached databases. A failure of any step
// closes the database.
func Open(ctx context.Context, s Settings) (*DB, error) { return OpenWith(ctx, s, Options{}) }

// OpenWith opens a database as Open does, with the options of a program: functions and
// a replacement scan.
func OpenWith(ctx context.Context, s Settings, o Options) (*DB, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if s.Path != "" && s.AccessMode == "read_write" {
		if err := os.MkdirAll(filepath.Dir(s.Path), 0o750); err != nil {
			return nil, err
		}
	}
	// Init waits for setup: an init statement may name a database setup attaches.
	var ready atomic.Bool
	var initFn func(sqldriver.ExecerContext) error
	if len(s.Init) > 0 {
		initFn = func(ex sqldriver.ExecerContext) error {
			if !ready.Load() {
				return nil
			}
			for i, stmt := range s.Init {
				if _, err := ex.ExecContext(ctx, stmt, nil); err != nil {
					return fmt.Errorf("init statement %d: %w", i+1, err)
				}
			}
			return nil
		}
	}
	c, err := driver.NewConnector(s.DSN(), initFn)
	if err != nil {
		return nil, err
	}
	if o.ReplacementScan != nil {
		driver.RegisterReplacementScan(c, o.ReplacementScan)
	}
	// The extensions, secrets, attached databases and functions belong to the database,
	// not to one connection, so they are made once, before the first pooled connection
	// runs Init. The init function gets the context of Open: the driver passes none of
	// its own.
	if err := setup(ctx, c, s, o.Functions); err != nil {
		_ = c.Close()
		return nil, err
	}
	ready.Store(true)
	db, err := adapters.OpenSQL(ctx, Kind, c, s.Pool, 0)
	if err != nil {
		return nil, err
	}
	return &DB{SQL: db, connector: c}, nil
}
