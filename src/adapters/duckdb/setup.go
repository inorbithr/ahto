package duckdb

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	driver "github.com/duckdb/duckdb-go/v2"

	"github.com/inorbithr/ahto/src/adapters"
)

// Extension is one DuckDB extension to load.
type Extension struct {
	// Name is the extension, such as "httpfs", "postgres" or "iceberg".
	Name string `yaml:"name"`
	// Install downloads the extension first when it is not on this machine. It needs
	// the network once; without it a missing extension fails the open.
	Install bool `yaml:"install,omitempty"`
	// Repository is where Install takes it from: empty for the core repository,
	// "community", "core_nightly", or a URL.
	Repository string `yaml:"repository,omitempty"`
}

// SecretSettings make one DuckDB secret: the credentials an extension uses to reach a
// place, such as an S3 bucket or a PostgreSQL server.
//
//	secrets:
//	  - name: lake
//	    type: s3
//	    params: {region: eu-central-1, scope: "s3://my-bucket"}
//	    secret_params:
//	      key_id: {env: LAKE_KEY_ID}
//	      secret: {env: LAKE_SECRET}
type SecretSettings struct {
	// Name is the name of the secret in DuckDB.
	Name string `yaml:"name"`
	// Type is the secret type, such as "s3", "gcs", "r2", "azure", "http" or "postgres".
	Type string `yaml:"type"`
	// Params are the parameters that are not secret, by name, such as provider, region,
	// endpoint, scope, host or database.
	Params map[string]string `yaml:"params,omitempty"`
	// SecretParams are the parameters that are secret, by name; each one names an
	// environment variable or a file.
	SecretParams map[string]adapters.Secret `yaml:"secret_params,omitempty"`
}

// Attachment is one other database attached under a name, so its tables are read as
// name.schema.table.
type Attachment struct {
	// Name is the name the database gets.
	Name string `yaml:"name"`
	// Path is what to attach: a DuckDB file, or what the type takes, such as a
	// PostgreSQL connection string. Credentials do not go here; they go in a secret.
	Path string `yaml:"path"`
	// Type is empty for a DuckDB file, or the type an extension adds, such as
	// "postgres", "sqlite" or "ducklake".
	Type string `yaml:"type,omitempty"`
	// ReadOnly attaches without the right to write.
	ReadOnly bool `yaml:"read_only,omitempty"`
	// Options are other ATTACH options, by name, such as secret or schema.
	Options map[string]string `yaml:"options,omitempty"`
}

var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ident reports whether s is a plain name that goes into a statement as it is.
func ident(s string) bool { return identRe.MatchString(s) }

// quoteName returns s as a quoted identifier.
func quoteName(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// tableName returns a table as a quoted name; schema is empty for the default schema.
func tableName(schema, table string) string {
	if schema == "" {
		return quoteName(table)
	}
	return quoteName(schema) + "." + quoteName(table)
}

// quoteText returns s as a string literal.
func quoteText(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// QuoteName returns s as a quoted identifier, for statements a program builds.
func QuoteName(s string) string { return quoteName(s) }

// QuoteText returns s as a string literal, for statements a program builds.
func QuoteText(s string) string { return quoteText(s) }

// keys returns the keys of m in order, so a statement is the same on every run.
func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// validateSetup reports every problem of the extensions, secrets and attachments.
func (s Settings) validateSetup() []error {
	var errs []error
	for i, e := range s.Extensions {
		if !ident(e.Name) {
			errs = append(errs, fmt.Errorf("extensions[%d]: name %q is not a plain name", i, e.Name))
		}
	}
	var names []string
	for i, sec := range s.Secrets {
		if !ident(sec.Name) || !ident(sec.Type) {
			errs = append(errs, fmt.Errorf("secrets[%d]: name and type are plain names", i))
		}
		if slices.Contains(names, sec.Name) {
			errs = append(errs, fmt.Errorf("secrets[%d]: the name %s is used twice", i, sec.Name))
		}
		names = append(names, sec.Name)
		for _, k := range keys(sec.Params) {
			if !ident(k) {
				errs = append(errs, fmt.Errorf("secrets[%d]: parameter %q is not a plain name", i, k))
			}
			if _, both := sec.SecretParams[k]; both {
				errs = append(errs, fmt.Errorf("secrets[%d]: %s is in params and in secret_params", i, k))
			}
		}
		for _, k := range keys(sec.SecretParams) {
			if !ident(k) {
				errs = append(errs, fmt.Errorf("secrets[%d]: parameter %q is not a plain name", i, k))
			}
			v := sec.SecretParams[k]
			if err := v.Validate(); err != nil {
				errs = append(errs, fmt.Errorf("secrets[%d].%s: %w", i, k, err))
			} else if v.IsZero() {
				errs = append(errs, fmt.Errorf("secrets[%d].%s: set env, file or command", i, k))
			}
		}
	}
	names = nil
	for i, a := range s.Attach {
		if a.Name == "" || a.Path == "" {
			errs = append(errs, fmt.Errorf("attach[%d]: name and path are needed", i))
		}
		if a.Type != "" && !ident(a.Type) {
			errs = append(errs, fmt.Errorf("attach[%d]: type %q is not a plain name", i, a.Type))
		}
		if slices.Contains(names, a.Name) {
			errs = append(errs, fmt.Errorf("attach[%d]: the name %s is used twice", i, a.Name))
		}
		names = append(names, a.Name)
		for _, k := range keys(a.Options) {
			if !ident(k) {
				errs = append(errs, fmt.Errorf("attach[%d]: option %q is not a plain name", i, k))
			}
		}
	}
	for i, stmt := range s.Init {
		if strings.TrimSpace(stmt) == "" {
			errs = append(errs, fmt.Errorf("init[%d] is empty", i))
		}
	}
	return errs
}

// statements returns what loads the extension.
func (e Extension) statements() []string {
	var out []string
	if e.Install {
		stmt := "INSTALL " + e.Name
		switch {
		case e.Repository == "":
		case ident(e.Repository):
			stmt += " FROM " + e.Repository
		default:
			stmt += " FROM " + quoteText(e.Repository)
		}
		out = append(out, stmt)
	}
	return append(out, "LOAD "+e.Name)
}

// statement returns what makes the secret. It holds the secret values, so it is never
// logged and never put in an error.
func (s SecretSettings) statement() (string, error) {
	var b strings.Builder
	b.WriteString("CREATE OR REPLACE TEMPORARY SECRET " + quoteName(s.Name) + " (TYPE " + s.Type)
	for _, k := range keys(s.Params) {
		b.WriteString(", " + k + " " + quoteText(s.Params[k]))
	}
	for _, k := range keys(s.SecretParams) {
		v, err := s.SecretParams[k].Read()
		if err != nil {
			return "", fmt.Errorf("secret %s, parameter %s: %w", s.Name, k, err)
		}
		b.WriteString(", " + k + " " + quoteText(v))
	}
	b.WriteString(")")
	return b.String(), nil
}

// statement returns what attaches the database.
func (a Attachment) statement() string {
	var opts []string
	if a.Type != "" {
		opts = append(opts, "TYPE "+a.Type)
	}
	if a.ReadOnly {
		opts = append(opts, "READ_ONLY")
	}
	for _, k := range keys(a.Options) {
		opts = append(opts, k+" "+quoteText(a.Options[k]))
	}
	stmt := "ATTACH IF NOT EXISTS " + quoteText(a.Path) + " AS " + quoteName(a.Name)
	if len(opts) > 0 {
		stmt += " (" + strings.Join(opts, ", ") + ")"
	}
	return stmt
}

// execer runs one statement; *sql.DB, *sql.Conn and *sql.Tx are execers.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// setup loads the extensions, makes the secrets, attaches the databases and registers
// the functions, on one connection that is closed after it.
func setup(ctx context.Context, c *driver.Connector, s Settings, fns []Function) error {
	if len(s.Extensions)+len(s.Secrets)+len(s.Attach)+len(fns) == 0 {
		return nil
	}
	// A pool of its own over the connector gives the *sql.Conn a function is registered
	// on. Closing it closes its connection and leaves the connector open.
	tmp := sql.OpenDB(keepOpen{c})
	defer func() { _ = tmp.Close() }()
	conn, err := tmp.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	for _, e := range s.Extensions {
		for _, stmt := range e.statements() {
			if err := run(ctx, conn, stmt); err != nil {
				return fmt.Errorf("extension %s: %w", e.Name, err)
			}
		}
	}
	for _, sec := range s.Secrets {
		stmt, err := sec.statement()
		if err != nil {
			return err
		}
		if err := run(ctx, conn, stmt); err != nil {
			return secretError(sec.Name, err)
		}
	}
	for _, a := range s.Attach {
		if err := run(ctx, conn, a.statement()); err != nil {
			return fmt.Errorf("attach %s: %w", a.Name, err)
		}
	}
	return register(conn, fns)
}

// keepOpen is a connector without Close, so closing a pool over it leaves it open.
type keepOpen struct{ sqldriver.Connector }

// secretError says that DuckDB refused a secret without the text of its error, which
// may repeat the statement and so the secret values.
func secretError(name string, err error) error {
	var de *driver.Error
	if errors.As(err, &de) {
		return fmt.Errorf("secret %s: DuckDB refused it (error type %d); check its type, its parameters and that the extension of the type is loaded", name, de.Type)
	}
	return fmt.Errorf("secret %s: DuckDB refused it", name)
}

// Attach attaches one more database to the open one.
func (db *DB) Attach(ctx context.Context, a Attachment) error {
	if errs := (Settings{Attach: []Attachment{a}}).validateSetup(); len(errs) > 0 {
		return errors.Join(errs...)
	}
	return run(ctx, db, a.statement())
}

// Detach removes an attached database.
func (db *DB) Detach(ctx context.Context, name string) error {
	return run(ctx, db, "DETACH "+quoteName(name))
}

// LoadExtension loads one more extension into the open database.
func (db *DB) LoadExtension(ctx context.Context, e Extension) error {
	if !ident(e.Name) {
		return fmt.Errorf("extension name %q is not a plain name", e.Name)
	}
	for _, stmt := range e.statements() {
		if err := run(ctx, db, stmt); err != nil {
			return fmt.Errorf("extension %s: %w", e.Name, err)
		}
	}
	return nil
}

// CreateSecret makes or replaces one secret in the open database.
func (db *DB) CreateSecret(ctx context.Context, s SecretSettings) error {
	if errs := (Settings{Secrets: []SecretSettings{s}}).validateSetup(); len(errs) > 0 {
		return errors.Join(errs...)
	}
	stmt, err := s.statement()
	if err != nil {
		return err
	}
	if err := run(ctx, db, stmt); err != nil {
		return secretError(s.Name, err)
	}
	return nil
}

// Extensions returns the names of the loaded extensions, in order.
func (db *DB) Extensions(ctx context.Context) ([]string, error) {
	return db.names(ctx, "SELECT extension_name FROM duckdb_extensions() WHERE loaded ORDER BY 1")
}

// Databases returns the names of the open and attached databases, in order, without
// DuckDB's own "system" and "temp".
func (db *DB) Databases(ctx context.Context) ([]string, error) {
	return db.names(ctx, "SELECT database_name FROM duckdb_databases() WHERE NOT internal ORDER BY 1")
}

// Version returns the version of the DuckDB engine, such as "v2.0.0".
func (db *DB) Version(ctx context.Context) (string, error) {
	var v string
	err := db.QueryRowContext(ctx, "SELECT version()").Scan(&v)
	return v, err
}

// Checkpoint writes the write-ahead log into the database file.
func (db *DB) Checkpoint(ctx context.Context) error {
	return run(ctx, db, "CHECKPOINT")
}

func (db *DB) names(ctx context.Context, query string) ([]string, error) {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

// run runs one statement this package built from validated names and quoted text.
func run(ctx context.Context, e execer, stmt string) error {
	_, err := e.ExecContext(ctx, stmt)
	return err
}
