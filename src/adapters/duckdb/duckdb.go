// Package duckdb is the DuckDB adapter, on duckdb-go through database/sql. DuckDB runs
// inside the process and is linked through cgo, so a program that imports this package
// is built with CGO_ENABLED=1.
package duckdb

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	driver "github.com/duckdb/duckdb-go/v2"

	"github.com/0x19/ahto/src/adapters"
)

// Kind is the name of this adapter in the config.
const Kind = "duckdb"

func init() { adapters.Register(Kind, Open) }

// DB is an open DuckDB database: a *sql.DB with a kind.
type DB = adapters.SQL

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
	// Options are other DuckDB configuration options, by name.
	Options map[string]string `yaml:"options,omitempty"`
	Pool    adapters.Pool     `yaml:"pool"`
}

// SetDefaults fills a read-write database in memory.
func (s *Settings) SetDefaults() {
	s.AccessMode = "read_write"
	s.Pool.SetDefaults()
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
	return errors.Join(append(errs, s.Pool.Validate())...)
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
	return s.Path + "?" + q.Encode()
}

// Open opens the database, making the directory of its file when it is missing.
func Open(ctx context.Context, s Settings) (*DB, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if s.Path != "" && s.AccessMode == "read_write" {
		if err := os.MkdirAll(filepath.Dir(s.Path), 0o750); err != nil {
			return nil, err
		}
	}
	c, err := driver.NewConnector(s.DSN(), nil)
	if err != nil {
		return nil, err
	}
	return adapters.OpenSQL(ctx, Kind, c, s.Pool, 0)
}
