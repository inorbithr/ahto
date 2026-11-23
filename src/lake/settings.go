// Package lake is ahto's store of crawled repositories: Parquet tables under one
// directory, a manifest that names the published files, a lock for writers and the Git
// mirrors the crawler fetches into (atlas/rfc/0004, Storage).
package lake

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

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
		{"blob_scan_bytes", s.Limits.BlobScanBytes},
		{"max_refs", int64(s.Limits.MaxRefs)},
		{"max_path_bytes", int64(s.Limits.MaxPathBytes)},
		{"max_tree_entries", int64(s.Limits.MaxTreeEntries)},
	} {
		if l.v <= 0 {
			errs = append(errs, fmt.Errorf("lake.limits.%s: %d is not positive", l.name, l.v))
		}
	}
	return errors.Join(errs...)
}
