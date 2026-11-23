// Package migrations holds the schema migrations of the database adapters, one
// directory per adapter kind, embedded into the binary. Each file is a goose SQL
// migration named <version>_<name>.sql, with an "-- +goose Up" and an
// "-- +goose Down" section. `ahto migrate create <kind> <name>` writes the next one.
//
// A kind with no directory here (parquet) has nothing to migrate.
package migrations

import (
	"embed"
	"io/fs"
	"sort"
)

//go:embed postgres clickhouse duckdb
var files embed.FS

// For returns the migrations of an adapter kind, and false when the kind has none.
func For(kind string) (fs.FS, bool) {
	if info, err := fs.Stat(files, kind); err != nil || !info.IsDir() {
		return nil, false
	}
	sub, err := fs.Sub(files, kind)
	if err != nil {
		return nil, false
	}
	return sub, true
}

// Kinds returns the adapter kinds that have migrations, sorted.
func Kinds() []string {
	entries, _ := fs.ReadDir(files, ".")
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}
