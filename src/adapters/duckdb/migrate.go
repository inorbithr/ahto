package duckdb

import (
	"fmt"

	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/database/dialect"

	"github.com/inorbithr/ahto/src/adapters"
)

// Schema is how DuckDB runs the migrations in migrations/duckdb: goose has no DuckDB
// dialect, so the record table is written by the querier below, and a run is locked
// in this process, which is the one process that may write the database file.
func (s Settings) Schema() adapters.Schema {
	return adapters.Schema{Migrations: s.Migrations, Dialect: adapters.Dialect{
		Store: func(table string) (database.Store, error) {
			return database.NewStoreFromQuerier(table, querier{})
		},
	}}
}

// querier is the goose record table in DuckDB SQL. The table name is a plain SQL
// name (adapters.Migrations.Validate), so it is safe in the text of a query. The id
// is the next number in the table, taken in the INSERT itself, so no sequence is
// needed; runs are locked, so two inserts never race.
type querier struct{}

var (
	_ dialect.Querier         = querier{}
	_ dialect.QuerierExtender = querier{}
)

func (querier) CreateTable(t string) string {
	return fmt.Sprintf(`CREATE TABLE %s (
		id BIGINT PRIMARY KEY,
		version_id BIGINT NOT NULL,
		is_applied BOOLEAN NOT NULL,
		tstamp TIMESTAMPTZ NOT NULL DEFAULT current_timestamp
	)`, t)
}

func (querier) InsertVersion(t string) string {
	return fmt.Sprintf(`INSERT INTO %[1]s (id, version_id, is_applied)
		SELECT coalesce(max(id), 0) + 1, CAST(? AS BIGINT), CAST(? AS BOOLEAN) FROM %[1]s`, t)
}

func (querier) DeleteVersion(t string) string {
	return fmt.Sprintf(`DELETE FROM %s WHERE version_id = ?`, t)
}

func (querier) GetMigrationByVersion(t string) string {
	return fmt.Sprintf(`SELECT tstamp, is_applied FROM %s WHERE version_id = ? ORDER BY id DESC LIMIT 1`, t)
}

func (querier) ListMigrations(t string) string {
	return fmt.Sprintf(`SELECT version_id, is_applied FROM %s ORDER BY id DESC`, t)
}

func (querier) GetLatestVersion(t string) string {
	return fmt.Sprintf(`SELECT max(version_id) FROM %s`, t)
}

func (querier) TableExists(t string) string {
	return fmt.Sprintf(`SELECT count(*) > 0 FROM duckdb_tables()
		WHERE database_name = current_database() AND schema_name = current_schema() AND table_name = '%s'`, t)
}
