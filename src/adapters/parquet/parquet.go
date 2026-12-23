// Package parquet is the Parquet adapter: typed rows in files under one directory, on
// parquet-go. A row type is a Go struct with parquet tags:
//
//	type Order struct {
//	    ID    int64   `parquet:"id"`
//	    Total float64 `parquet:"total"`
//	}
//	err := parquet.Write(store, "orders/2026-11.parquet", orders)
//	rows, err := parquet.Read[Order](store, "orders/2026-11.parquet")
//
// Names are paths inside the directory; a name that leaves it is refused. DuckDB and
// ClickHouse read the same files (read_parquet, the file table function).
package parquet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"

	pq "github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress"

	"github.com/inorbithr/ahto/src/adapters"
)

// Kind is the name of this adapter in the config.
const Kind = "parquet"

func init() { adapters.Register(Kind, Open) }

// codecs are the parquet-go codecs of adapters.ParquetCodecs.
var codecs = map[string]compress.Codec{
	"none": &pq.Uncompressed, "snappy": &pq.Snappy, "gzip": &pq.Gzip, "zstd": newZstdCodec(), "lz4": &pq.Lz4Raw,
}

// Settings say where the files are and how they are written.
type Settings struct {
	// Dir is the directory the files are under; it has no default.
	Dir string `yaml:"dir"`
	// Create makes Dir when it is missing.
	Create bool `yaml:"create"`
	// Compression is none, snappy, gzip, zstd or lz4.
	Compression string `yaml:"compression"`
	// MaxRowsPerGroup is the most rows in one row group of a written file.
	MaxRowsPerGroup int64 `yaml:"max_rows_per_group"`
}

// SetDefaults fills zstd compression and row groups of 1,000,000 rows.
func (s *Settings) SetDefaults() {
	s.Create, s.Compression, s.MaxRowsPerGroup = true, "zstd", 1_000_000
}

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	var errs []error
	if s.Dir == "" {
		errs = append(errs, errors.New("dir is empty"))
	}
	if err := adapters.CheckParquetCodec(s.Compression); err != nil {
		errs = append(errs, err)
	}
	if s.MaxRowsPerGroup < 1 {
		errs = append(errs, errors.New("max_rows_per_group is 1 or more"))
	}
	return errors.Join(errs...)
}

// Store is an open directory of Parquet files.
type Store struct {
	root     *os.Root
	settings Settings
}

// Open opens the directory of the settings.
func Open(_ context.Context, s Settings) (*Store, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if s.Create {
		if err := os.MkdirAll(s.Dir, 0o750); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil, err
	}
	return &Store{root: root, settings: s}, nil
}

// Kind is "parquet".
func (*Store) Kind() string { return Kind }

// Dir is the directory of the store.
func (s *Store) Dir() string { return s.root.Name() }

// Ping reports whether the directory is still there.
func (s *Store) Ping(context.Context) error {
	_, err := s.root.Stat(".")
	return err
}

// Close closes the directory.
func (s *Store) Close() error { return s.root.Close() }

// List returns the names of the .parquet files of the store, in order.
func (s *Store) List() ([]string, error) {
	var out []string
	err := fs.WalkDir(s.root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && path.Ext(name) == ".parquet" {
			out = append(out, name)
		}
		return nil
	})
	sort.Strings(out)
	return out, err
}

// Remove deletes the file name.
func (s *Store) Remove(name string) error { return s.root.Remove(name) }

// Write writes rows as the file name, replacing it. The file appears under its name
// only when it is complete: a reader never sees half of it.
func Write[T any](s *Store, name string, rows []T) error {
	w, err := Create[T](s, name)
	if err != nil {
		return err
	}
	if _, err := w.Write(rows...); err != nil {
		return errors.Join(err, w.Abort())
	}
	return w.Close()
}

// Root is the directory of the store as an os.Root, for callers that move the files
// it writes, such as the lake publishing a run.
func (s *Store) Root() *os.Root { return s.root }

// Stat returns the number of rows in the file name, from its footer, and its size.
func (s *Store) Stat(name string) (rows, size int64, err error) {
	f, err := s.root.Open(name)
	if err != nil {
		return 0, 0, err
	}
	defer func() { _ = f.Close() }()
	pf, size, err := footer(f, name)
	if err != nil {
		return 0, 0, err
	}
	return pf.NumRows(), size, nil
}

// FileSchema is the schema of the file at path, from its footer: its columns in order, with
// their types and repetition, as text. Two files with the same schema can be read as one
// relation without unifying their columns by name. rows is how many rows it has.
func FileSchema(path string) (schema string, rows int64, err error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	pf, _, err := footer(f, path)
	if err != nil {
		return "", 0, err
	}
	return pf.Schema().String(), pf.NumRows(), nil
}

// footer opens the footer of f, named name in errors, without its page index or bloom
// filters, and returns it with the file's size.
func footer(f fs.File, name string) (*pq.File, int64, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	r, ok := f.(io.ReaderAt)
	if !ok {
		return nil, 0, fmt.Errorf("parquet: %s: not a random access file", name)
	}
	pf, err := pq.OpenFile(r, info.Size(), pq.SkipPageIndex(true), pq.SkipBloomFilters(true))
	if err != nil {
		return nil, 0, fmt.Errorf("parquet: %s: %w", name, err)
	}
	return pf, info.Size(), nil
}

// Read returns every row of the file name. T may hold a part of the file's columns.
func Read[T any](s *Store, name string) ([]T, error) {
	f, err := s.root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	return pq.Read[T](f, info.Size())
}
