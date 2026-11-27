// Package postgres is the PostgreSQL adapter, on pgx through database/sql.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3/database"
	"github.com/pressly/goose/v3/lock"

	"github.com/inorbithr/ahto/src/adapters"
)

// Kind is the name of this adapter in the config.
const Kind = "postgres"

func init() { adapters.Register(Kind, Open) }

// DB is an open PostgreSQL database: a *sql.DB with a kind.
type DB = adapters.SQL

var sslModes = []string{"disable", "allow", "prefer", "require", "verify-ca", "verify-full"}

// Settings say how to reach one PostgreSQL database.
type Settings struct {
	// Host is a host name, an address or the directory of a unix socket.
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
	// Database is the name of the database; it has no default.
	Database string `yaml:"database"`
	User     string `yaml:"user"`
	// Password points to the password; the config never holds it.
	Password adapters.Secret `yaml:"password"`
	// SSLMode is disable, allow, prefer, require, verify-ca or verify-full.
	SSLMode string `yaml:"sslmode"`
	// ConnectTimeout limits one connection attempt and the ping of Open.
	ConnectTimeout time.Duration `yaml:"connect_timeout"`
	// Params are run-time parameters set on every connection, such as search_path.
	Params map[string]string `yaml:"params,omitempty"`
	Pool   adapters.Pool     `yaml:"pool"`
	// Migrations say where the record of schema migrations is kept and whether they
	// run at open.
	Migrations adapters.Migrations `yaml:"migrations"`
}

// SetDefaults fills a local server: 127.0.0.1:5432, user postgres.
func (s *Settings) SetDefaults() {
	s.Host, s.Port, s.User = "127.0.0.1", 5432, "postgres"
	s.SSLMode, s.ConnectTimeout = "prefer", 5*time.Second
	s.Pool.SetDefaults()
	s.Migrations.SetDefaults()
}

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	var errs []error
	if s.Host == "" {
		errs = append(errs, errors.New("host is empty"))
	}
	if s.Port < 1 || s.Port > 65535 {
		errs = append(errs, fmt.Errorf("port %d is not between 1 and 65535", s.Port))
	}
	if s.Database == "" {
		errs = append(errs, errors.New("database is empty"))
	}
	if s.User == "" {
		errs = append(errs, errors.New("user is empty"))
	}
	if !slices.Contains(sslModes, s.SSLMode) {
		errs = append(errs, fmt.Errorf("sslmode %q is not one of %v", s.SSLMode, sslModes))
	}
	if s.ConnectTimeout < 0 {
		errs = append(errs, errors.New("connect_timeout is 0 or more"))
	}
	if err := s.Password.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("password: %w", err))
	}
	return errors.Join(append(errs, s.Pool.Validate(), s.Migrations.Validate())...)
}

// ConnConfig turns the settings into a pgx configuration, with the password read.
func (s Settings) ConnConfig() (*pgx.ConnConfig, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	password, err := s.Password.Read()
	if err != nil {
		return nil, fmt.Errorf("password: %w", err)
	}
	// The address goes through a URL with no credentials in it; they are set on the
	// parsed configuration, so no string ever holds the password.
	q := url.Values{"sslmode": {s.SSLMode}}
	u := url.URL{Scheme: "postgres", Path: "/" + s.Database, RawQuery: q.Encode()}
	if s.Host[0] == '/' {
		q.Set("host", s.Host)
		q.Set("port", strconv.Itoa(s.Port))
		u.RawQuery = q.Encode()
	} else {
		u.Host = net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	}
	cfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, err
	}
	cfg.User, cfg.Password, cfg.ConnectTimeout = s.User, password, s.ConnectTimeout
	for k, v := range s.Params {
		cfg.RuntimeParams[k] = v
	}
	return cfg, nil
}

// Open connects to the database and pings it.
func Open(ctx context.Context, s Settings) (*DB, error) {
	cfg, err := s.ConnConfig()
	if err != nil {
		return nil, err
	}
	return adapters.OpenSQL(ctx, Kind, stdlib.GetConnector(*cfg), s.Pool, s.ConnectTimeout)
}

// Schema is how Postgres runs the migrations in migrations/postgres: the record in
// a table of the connection's search path, and a session advisory lock
// (pg_try_advisory_lock) whose id comes from the table name, so runners in several
// processes take turns.
func (s Settings) Schema() adapters.Schema {
	return adapters.Schema{Migrations: s.Migrations, Dialect: adapters.Dialect{
		Store: func(table string) (database.Store, error) {
			return database.NewStore(database.DialectPostgres, table)
		},
		SessionLocker: func(table string) (lock.SessionLocker, error) {
			return lock.NewPostgresSessionLocker(lock.WithLockID(adapters.LockID(table)))
		},
	}}
}
