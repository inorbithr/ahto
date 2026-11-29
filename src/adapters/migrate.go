package adapters

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/crc64"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"text/template"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"

	"github.com/inorbithr/ahto/migrations"
)

// Schema migrations run on goose (github.com/pressly/goose/v3) as a library: the SQL
// files of a kind are embedded by package migrations, the record of what ran is a
// table in the adapter's own database, and a run holds a lock so two runners never
// apply the same migration twice. See atlas/adr/0003.

// DefaultMigrationsTable records which migrations ran.
const DefaultMigrationsTable = "ahto_schema_migrations"

// Migrations are the migration settings of an adapter whose kind has migrations.
type Migrations struct {
	// Auto runs the pending migrations up when the adapter opens. Off by default:
	// `ahto migrate up` runs them.
	Auto bool `yaml:"auto"`
	// Table records which migrations ran; a plain SQL name in the default schema
	// or database of the connection.
	Table string `yaml:"table"`
}

// SetDefaults sets the table.
func (m *Migrations) SetDefaults() { m.Table = DefaultMigrationsTable }

var plainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,62}$`)

// Validate reports a table name that is not a plain SQL name.
func (m Migrations) Validate() error {
	if !plainName.MatchString(m.Table) {
		return fmt.Errorf("migrations.table %q is not a plain SQL name (a letter or _, then letters, digits or _, at most 63)", m.Table)
	}
	return nil
}

// Dialect is how a kind records migrations and locks a run.
type Dialect struct {
	// Store keeps the record of migrations in the named table.
	Store func(table string) (database.Store, error)
	// SessionLocker locks a run across processes, on one connection. Nil locks in
	// this process only, per *sql.DB.
	SessionLocker func(table string) (lock.SessionLocker, error)
	// NoTransactions is for a database with no transactions: the record table is
	// created outside one, and a new migration starts with -- +goose NO TRANSACTION.
	NoTransactions bool
}

// Schema is what the settings of a kind with migrations give: the migration
// settings and the dialect.
type Schema struct {
	Migrations Migrations
	Dialect    Dialect
}

// Migratable is implemented by the settings of a kind with migrations.
type Migratable interface{ Schema() Schema }

// Database is an adapter on database/sql.
type Database interface{ SQLDB() *sql.DB }

// SQLDB returns the *sql.DB.
func (s *SQL) SQLDB() *sql.DB { return s.DB }

// LockID is the Postgres advisory lock id of a migration record table: the CRC-64
// (ECMA) of "ahto:" and the table name, so two tables do not share a lock and the
// lock is not goose's default.
func LockID(table string) int64 {
	return int64(crc64.Checksum([]byte("ahto:"+table), crc64.MakeTable(crc64.ECMA))) //nolint:gosec // a lock id, any 64 bits do
}

// Migration is one migration of an adapter and whether it ran.
type Migration struct {
	Version   int64
	Name      string
	Applied   bool
	AppliedAt time.Time
}

// MigrationResult is one migration a run applied or rolled back.
type MigrationResult struct {
	Version   int64
	Name      string
	Direction string // "up" or "down"
	Duration  time.Duration
}

// Migrator runs the migrations of one adapter. For a kind with no migrations every
// method does nothing and returns no error.
type Migrator struct {
	name string
	p    *goose.Provider
}

// NewMigrator returns the migrator of an open adapter of a kind with the settings
// it was opened with.
func NewMigrator(name, kind string, a Adapter, o Options) (*Migrator, error) {
	m := &Migrator{name: name}
	files, ok := migrations.For(kind)
	sch, migratable := o.(Migratable)
	if !ok || !migratable {
		return m, nil
	}
	d, ok := a.(Database)
	if !ok {
		return nil, fmt.Errorf("adapters.%s (%s) has migrations but is not on database/sql", name, kind)
	}
	p, err := provider(d.SQLDB(), files, sch.Schema())
	if err != nil {
		return nil, fmt.Errorf("adapters.%s (%s) migrations: %w", name, kind, err)
	}
	m.p = p
	return m, nil
}

func provider(db *sql.DB, files fs.FS, s Schema) (*goose.Provider, error) {
	if err := s.Migrations.Validate(); err != nil {
		return nil, err
	}
	store, err := s.Dialect.Store(s.Migrations.Table)
	if err != nil {
		return nil, err
	}
	opts := []goose.ProviderOption{
		goose.WithStore(store),
		goose.WithDisableGlobalRegistry(true),
		goose.WithIsolateDDL(s.Dialect.NoTransactions),
	}
	if s.Dialect.SessionLocker != nil {
		l, err := s.Dialect.SessionLocker(s.Migrations.Table)
		if err != nil {
			return nil, err
		}
		opts = append(opts, goose.WithSessionLocker(l))
	} else {
		opts = append(opts, goose.WithLocker(processLocks))
	}
	// The provider is never closed: Close would close the adapter's *sql.DB.
	return goose.NewProvider(goose.DialectCustom, db, files, opts...)
}

// CreateMigration writes the next migration of a kind into dir/<kind>, numbered one
// after the last there (00002_<name>.sql after 00001_...), and returns its path. dir
// is the migrations directory of the source tree; the file is embedded at the next
// build.
func CreateMigration(dir, kindName, name string) (string, error) {
	if !slices.Contains(migrations.Kinds(), kindName) {
		return "", fmt.Errorf("kind %q has no migrations directory (kinds with migrations: %v); add migrations/%s to the go:embed of package migrations first", kindName, migrations.Kinds(), kindName)
	}
	if name == "" {
		return "", errors.New("a migration needs a name")
	}
	tmpl := newMigration
	if k, ok := lookup(kindName); ok {
		if m, ok := k.fresh().(Migratable); ok && m.Schema().Dialect.NoTransactions {
			tmpl = newMigrationNoTx
		}
	}
	into := filepath.Join(dir, kindName)
	before, err := os.ReadDir(into)
	if err != nil {
		return "", err
	}
	goose.SetSequential(true)
	goose.SetLogger(goose.NopLogger())
	if err := goose.CreateWithTemplate(nil, into, tmpl, name, "sql"); err != nil {
		return "", err
	}
	after, err := os.ReadDir(into)
	if err != nil {
		return "", err
	}
	for _, e := range after {
		if !slices.ContainsFunc(before, func(b os.DirEntry) bool { return b.Name() == e.Name() }) {
			return filepath.Join(into, e.Name()), nil
		}
	}
	return "", fmt.Errorf("goose wrote no file into %s", into)
}

const migrationBody = `-- +goose Up

-- +goose Down
`

var (
	newMigration     = template.Must(template.New("migration").Parse("-- {{.CamelName}}: what this migration changes and why.\n\n" + migrationBody))
	newMigrationNoTx = template.Must(template.New("migration").Parse("-- {{.CamelName}}: what this migration changes and why. No transactions:\n-- each statement stands alone, so write it safe to run again.\n\n-- +goose NO TRANSACTION\n\n" + migrationBody))
)

// Name is the adapter's name in the config.
func (m *Migrator) Name() string { return m.name }

// Has reports whether the adapter's kind has migrations.
func (m *Migrator) Has() bool { return m.p != nil }

// Up applies every pending migration, in version order. It returns what it
// applied, also when a migration fails.
func (m *Migrator) Up(ctx context.Context) ([]MigrationResult, error) {
	if m.p == nil {
		return nil, nil
	}
	res, err := m.p.Up(ctx)
	return results(res), err
}

// Down rolls back the latest applied migration; nil when none is applied.
func (m *Migrator) Down(ctx context.Context) (*MigrationResult, error) {
	if m.p == nil {
		return nil, nil
	}
	res, err := m.p.Down(ctx)
	if errors.Is(err, goose.ErrNoNextVersion) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := results([]*goose.MigrationResult{res})
	return &out[0], nil
}

// Status lists every migration of the kind and whether it ran, in version order.
func (m *Migrator) Status(ctx context.Context) ([]Migration, error) {
	if m.p == nil {
		return nil, nil
	}
	st, err := m.p.Status(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Migration, 0, len(st))
	for _, s := range st {
		out = append(out, Migration{
			Version:   s.Source.Version,
			Name:      path.Base(s.Source.Path),
			Applied:   s.State == goose.StateApplied,
			AppliedAt: s.AppliedAt,
		})
	}
	return out, nil
}

// Version is the latest applied migration, 0 when none is.
func (m *Migrator) Version(ctx context.Context) (int64, error) {
	if m.p == nil {
		return 0, nil
	}
	return m.p.GetDBVersion(ctx)
}

func results(in []*goose.MigrationResult) []MigrationResult {
	out := make([]MigrationResult, 0, len(in))
	for _, r := range in {
		if r == nil || r.Source == nil {
			continue
		}
		out = append(out, MigrationResult{
			Version:   r.Source.Version,
			Name:      path.Base(r.Source.Path),
			Direction: r.Direction,
			Duration:  r.Duration,
		})
	}
	return out
}

// processLocks lock a migration run per *sql.DB, in this process. It is the lock of
// DuckDB, where one process owns a database file, and of ClickHouse, which has no
// lock goose can take: there one deploy step runs the migrations.
var processLocks = &processLocker{held: map[*sql.DB]chan struct{}{}}

type processLocker struct {
	mu   sync.Mutex
	held map[*sql.DB]chan struct{}
}

func (l *processLocker) slot(db *sql.DB) chan struct{} {
	l.mu.Lock()
	defer l.mu.Unlock()
	ch, ok := l.held[db]
	if !ok {
		ch = make(chan struct{}, 1)
		l.held[db] = ch
	}
	return ch
}

// forget drops the lock of a database that is closing.
func (l *processLocker) forget(db *sql.DB) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.held, db)
}

func (l *processLocker) Lock(ctx context.Context, db *sql.DB) error {
	select {
	case l.slot(db) <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (l *processLocker) Unlock(_ context.Context, db *sql.DB) error {
	select {
	case <-l.slot(db):
		return nil
	default:
		return errors.New("migration lock is not held")
	}
}

var _ lock.Locker = (*processLocker)(nil)
