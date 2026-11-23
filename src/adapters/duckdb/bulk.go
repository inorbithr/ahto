package duckdb

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"

	driver "github.com/duckdb/duckdb-go/v2"
)

// Appender writes rows into one table through DuckDB's appender, the fastest way in:
// no statement is parsed per row. It holds one connection of the pool until Close.
// AppendRow adds a row, Flush makes the rows so far visible, Close flushes and frees.
// An appender is used by one goroutine.
type Appender struct {
	*driver.Appender
	conn *sql.Conn
}

// Appender opens an appender on a table; schema is empty for the default schema. The
// values of a row are in the order of the table's columns.
func (db *DB) Appender(ctx context.Context, schema, table string) (*Appender, error) {
	a, conn, err := hold(ctx, db, func(c sqldriver.Conn) (*driver.Appender, error) {
		return driver.NewAppenderFromConn(c, schema, table)
	})
	if err != nil {
		return nil, err
	}
	return &Appender{Appender: a, conn: conn}, nil
}

// hold takes one connection of the pool and builds a driver value on its driver
// connection. The value is used outside conn.Raw, so the connection stays out of the
// pool until the caller closes it; on an error it is back already.
func hold[T any](ctx context.Context, db *DB, build func(sqldriver.Conn) (T, error)) (T, *sql.Conn, error) {
	var v T
	conn, err := db.Conn(ctx)
	if err != nil {
		return v, nil, err
	}
	err = conn.Raw(func(dc any) error {
		c, ok := dc.(sqldriver.Conn)
		if !ok {
			return fmt.Errorf("the connection is %T, not a driver connection", dc)
		}
		var err error
		v, err = build(c)
		return err
	})
	if err != nil {
		_ = conn.Close()
		return v, nil, err
	}
	return v, conn, nil
}

// Close flushes the rows and gives the connection back to the pool.
func (a *Appender) Close() error {
	return errors.Join(a.Appender.Close(), a.conn.Close())
}

// Append writes rows into a table through an appender and returns how many it wrote.
// A failure may leave the rows flushed so far in the table; append to a staging table
// when all or nothing is needed.
func (db *DB) Append(ctx context.Context, schema, table string, rows iter.Seq[[]any]) (n int64, err error) {
	a, err := db.Appender(ctx, schema, table)
	if err != nil {
		return 0, err
	}
	defer func() { err = errors.Join(err, a.Close()) }()
	for row := range rows {
		if err := ctx.Err(); err != nil {
			return n, err
		}
		vals := make([]sqldriver.Value, len(row))
		for i, v := range row {
			vals[i] = v
		}
		if err := a.AppendRow(vals...); err != nil {
			return n, fmt.Errorf("row %d: %w", n+1, err)
		}
		n++
	}
	return n, nil
}

// AppendRows is Append for rows already in memory.
func (db *DB) AppendRows(ctx context.Context, schema, table string, rows [][]any) (int64, error) {
	return db.Append(ctx, schema, table, slices.Values(rows))
}

// ParquetCodecs are the compression codecs ExportParquet takes.
var ParquetCodecs = []string{"uncompressed", "snappy", "gzip", "zstd", "brotli", "lz4", "lz4_raw"}

// ParquetOptions say how ExportParquet writes.
type ParquetOptions struct {
	// Compression is one of ParquetCodecs; empty is DuckDB's default, snappy.
	Compression string
	// PartitionBy names columns: the path is then a directory with one folder per value
	// (Hive layout), which ImportParquet and read_parquet read back.
	PartitionBy []string
	// Overwrite lets a partitioned export replace files in a directory that has some.
	Overwrite bool
	// RowGroupSize is the number of rows per row group; 0 is DuckDB's default.
	RowGroupSize int
}

// ExportParquet writes the result of a SELECT statement to a Parquet file, or to a
// directory when the options partition it, and returns the number of rows. The path
// may be anything DuckDB writes to, such as s3://bucket/key with the httpfs extension
// and a secret. The query is SQL from the program, never text from a caller.
func (db *DB) ExportParquet(ctx context.Context, query, path string, o ParquetOptions) (int64, error) {
	opts := []string{"FORMAT parquet"}
	if o.Compression != "" {
		if !slices.Contains(ParquetCodecs, o.Compression) {
			return 0, fmt.Errorf("compression %q is not one of %v", o.Compression, ParquetCodecs)
		}
		opts = append(opts, "COMPRESSION "+o.Compression)
	}
	if len(o.PartitionBy) > 0 {
		cols := make([]string, len(o.PartitionBy))
		for i, c := range o.PartitionBy {
			cols[i] = quoteName(c)
		}
		opts = append(opts, "PARTITION_BY ("+strings.Join(cols, ", ")+")")
		if o.Overwrite {
			opts = append(opts, "OVERWRITE_OR_IGNORE")
		}
	}
	if o.RowGroupSize > 0 {
		opts = append(opts, fmt.Sprintf("ROW_GROUP_SIZE %d", o.RowGroupSize))
	}
	stmt := "COPY (" + strings.TrimRight(strings.TrimSpace(query), ";") + ") TO " + quoteText(path) + " (" + strings.Join(opts, ", ") + ")"
	res, err := db.ExecContext(ctx, stmt)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// ImportParquet reads Parquet files into a table and returns the number of rows. The
// path is a file, a glob such as "dir/*.parquet" or "dir/**/*.parquet" (Hive folders
// become columns), or a remote path. A missing table is made from the files; an
// existing one gets the rows by column name. Schema is empty for the default schema.
func (db *DB) ImportParquet(ctx context.Context, schema, table, path string) (int64, error) {
	name := tableName(schema, table)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	// gosec G202 sees a concatenation: the table name is quoted by quoteName and the path
	// is a parameter, so no text of a caller reaches the statement unquoted.
	create := "CREATE TABLE IF NOT EXISTS " + name + " AS SELECT * FROM read_parquet(?) LIMIT 0" //nolint:gosec // see above
	if _, err := tx.ExecContext(ctx, create, path); err != nil {
		return 0, err
	}
	insert := "INSERT INTO " + name + " BY NAME SELECT * FROM read_parquet(?)" //nolint:gosec // see above
	res, err := tx.ExecContext(ctx, insert, path)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}
