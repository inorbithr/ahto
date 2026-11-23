// Package lake is ahto's store of crawled repositories: Parquet tables under one
// directory, a manifest that names the published files, a lock for writers and the Git
// mirrors the crawler fetches into (atlas/rfc/0004, Storage).
package lake

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/0x19/ahto/src/adapters/parquet"
	"github.com/0x19/ahto/src/git"
)

// Settings are the lake section of the config.
type Settings struct {
	// Dir is the lake directory. Default $XDG_DATA_HOME/ahto/lake, else
	// $HOME/.local/share/ahto/lake. The global flag --lake sets it.
	Dir string `yaml:"dir"`
	// Git says how the crawler runs git.
	Git git.Settings `yaml:"git"`
	// Limits bound what one crawl takes in.
	Limits Limits `yaml:"limits"`
	// Parquet says how table files are written.
	Parquet Parquet `yaml:"parquet"`
	// LockTimeout is how long a writer waits for another ahto process to release the
	// lake. Default 0: fail at once with ErrLocked.
	LockTimeout time.Duration `yaml:"lock_timeout"`
}

// Parquet says how the lake writes its table files.
type Parquet struct {
	// Compression is none, snappy, gzip, zstd or lz4. Default zstd.
	Compression string `yaml:"compression"`
	// RowGroupRows is the most rows in one row group. Default 122,880, DuckDB's own.
	RowGroupRows int64 `yaml:"row_group_rows"`
	// MaxFileRows rolls a run to a new file of a table after this many rows. Default
	// 10,000,000.
	MaxFileRows int64 `yaml:"max_file_rows"`
}

// store is the parquet adapter's settings for a lake at dir.
func (p Parquet) store(dir string, create bool) parquet.Settings {
	return parquet.Settings{Dir: dir, Create: create, Compression: p.Compression, MaxRowsPerGroup: p.RowGroupRows}
}

// Limits bound one crawl (atlas/rfc/0004, Limits).
type Limits struct {
	// BlobScanBytes is the largest blob that is scanned; a larger one is recorded with
	// scanned=false. Default 16 MiB.
	BlobScanBytes int64 `yaml:"blob_scan_bytes"`
	// MaxRefs fails a crawl of a remote advertising more refs. Default 100,000.
	MaxRefs int `yaml:"max_refs"`
	// MaxPathBytes flags a tree entry with a longer path. Default 4,096.
	MaxPathBytes int `yaml:"max_path_bytes"`
	// MaxTreeEntries fails a crawl with a larger tree. Default 1,000,000.
	MaxTreeEntries int `yaml:"max_tree_entries"`
}

// SchemaVersion is the version of the lake's tables. It is in every Parquet file's
// metadata and in the manifest; a change that breaks readers raises it.
const SchemaVersion = 1

// DefaultDir is the lake directory when the config names none: $XDG_DATA_HOME/ahto/lake,
// else $HOME/.local/share/ahto/lake; "" when neither is set.
func DefaultDir() string {
	if d := os.Getenv("XDG_DATA_HOME"); d != "" && filepath.IsAbs(d) {
		return filepath.Join(d, "ahto", "lake")
	}
	if h, err := os.UserHomeDir(); err == nil && h != "" {
		return filepath.Join(h, ".local", "share", "ahto", "lake")
	}
	return ""
}

// SetDefaults fills the settings ahto starts from.
func (s *Settings) SetDefaults() {
	s.Dir = DefaultDir()
	s.Git.SetDefaults()
	s.Limits = Limits{BlobScanBytes: 16 << 20, MaxRefs: 100_000, MaxPathBytes: 4096, MaxTreeEntries: 1_000_000}
	s.Parquet = Parquet{Compression: "zstd", RowGroupRows: 122_880, MaxFileRows: 10_000_000}
}

// Validate reports every invalid setting at once.
func (s Settings) Validate() error {
	var errs []error
	if s.Dir == "" {
		errs = append(errs, errors.New("lake.dir: empty, and neither XDG_DATA_HOME nor HOME is set"))
	}
	if err := s.Git.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("lake.git: %w", err))
	}
	for _, l := range []struct {
		name string
		v    int64
	}{
		{"limits.blob_scan_bytes", s.Limits.BlobScanBytes},
		{"limits.max_refs", int64(s.Limits.MaxRefs)},
		{"limits.max_path_bytes", int64(s.Limits.MaxPathBytes)},
		{"limits.max_tree_entries", int64(s.Limits.MaxTreeEntries)},
		{"parquet.max_file_rows", s.Parquet.MaxFileRows},
	} {
		if l.v <= 0 {
			errs = append(errs, fmt.Errorf("lake.%s: %d is not positive", l.name, l.v))
		}
	}
	if err := s.Parquet.store("lake", false).Validate(); err != nil {
		errs = append(errs, fmt.Errorf("lake.parquet: %w", err))
	}
	if s.LockTimeout < 0 {
		errs = append(errs, fmt.Errorf("lake.lock_timeout: %s is negative", s.LockTimeout))
	}
	return errors.Join(errs...)
}
