// Package clickhouse is the ClickHouse adapter, on clickhouse-go through database/sql.
package clickhouse

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	ch "github.com/ClickHouse/clickhouse-go/v2"
	"github.com/pressly/goose/v3/database"

	"github.com/inorbithr/ahto/src/adapters"
)

// Kind is the name of this adapter in the config.
const Kind = "clickhouse"

func init() { adapters.Register(Kind, Open) }

// DB is an open ClickHouse database: a *sql.DB with a kind.
type DB = adapters.SQL

var (
	protocols    = []string{"native", "http"}
	compressions = map[string]ch.CompressionMethod{
		"none": ch.CompressionNone, "lz4": ch.CompressionLZ4, "zstd": ch.CompressionZSTD,
	}
)

// Settings say how to reach one ClickHouse server or cluster.
type Settings struct {
	// Addresses are host:port pairs; more than one is a cluster to fail over in.
	Addresses []string `yaml:"addresses"`
	// Protocol is "native" (port 9000) or "http" (port 8123).
	Protocol string `yaml:"protocol"`
	Database string `yaml:"database"`
	User     string `yaml:"user"`
	// Password points to the password; the config never holds it.
	Password adapters.Secret `yaml:"password"`
	// TLS turns on TLS with the system's certificate authorities.
	TLS bool `yaml:"tls"`
	// Compression is none, lz4 or zstd.
	Compression string `yaml:"compression"`
	// DialTimeout limits one connection attempt and the ping of Open.
	DialTimeout time.Duration `yaml:"dial_timeout"`
	// ReadTimeout limits the wait for one answer of the server.
	ReadTimeout time.Duration `yaml:"read_timeout"`
	// Options are ClickHouse settings sent with every query, such as max_execution_time.
	Options map[string]any `yaml:"options,omitempty"`
	Pool    adapters.Pool  `yaml:"pool"`
	// Migrations say where the record of schema migrations is kept and whether they
	// run at open.
	Migrations adapters.Migrations `yaml:"migrations"`
}

// SetDefaults fills a local server: 127.0.0.1:9000, database and user "default".
func (s *Settings) SetDefaults() {
	s.Addresses, s.Protocol = []string{"127.0.0.1:9000"}, "native"
	s.Database, s.User, s.Compression = "default", "default", "lz4"
	s.DialTimeout, s.ReadTimeout = 5*time.Second, 5*time.Minute
	s.Pool.SetDefaults()
	s.Migrations.SetDefaults()
}

// Validate reports every problem of the settings.
func (s Settings) Validate() error {
	var errs []error
	if len(s.Addresses) == 0 {
		errs = append(errs, errors.New("addresses is empty"))
	}
	for _, a := range s.Addresses {
		if _, _, err := net.SplitHostPort(a); err != nil {
			errs = append(errs, fmt.Errorf("address %q is not host:port", a))
		}
	}
	if !slices.Contains(protocols, s.Protocol) {
		errs = append(errs, fmt.Errorf("protocol %q is not one of %v", s.Protocol, protocols))
	}
	if s.Database == "" {
		errs = append(errs, errors.New("database is empty"))
	}
	if s.User == "" {
		errs = append(errs, errors.New("user is empty"))
	}
	if _, ok := compressions[s.Compression]; !ok {
		errs = append(errs, fmt.Errorf("compression %q is not none, lz4 or zstd", s.Compression))
	}
	if s.DialTimeout < 0 || s.ReadTimeout < 0 {
		errs = append(errs, errors.New("dial_timeout and read_timeout are 0 or more"))
	}
	if err := s.Password.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("password: %w", err))
	}
	return errors.Join(append(errs, s.Pool.Validate(), s.Migrations.Validate())...)
}

// ClientOptions turns the settings into clickhouse-go options, with the password read.
func (s Settings) ClientOptions() (*ch.Options, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	password, err := s.Password.Read()
	if err != nil {
		return nil, fmt.Errorf("password: %w", err)
	}
	o := &ch.Options{
		Addr:        slices.Clone(s.Addresses),
		Protocol:    ch.Native,
		Auth:        ch.Auth{Database: s.Database, Username: s.User, Password: password},
		DialTimeout: s.DialTimeout,
		ReadTimeout: s.ReadTimeout,
		Settings:    ch.Settings{},
	}
	if s.Protocol == "http" {
		o.Protocol = ch.HTTP
	}
	if s.TLS {
		o.TLS = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if m := compressions[s.Compression]; m != ch.CompressionNone {
		o.Compression = &ch.Compression{Method: m}
	}
	for k, v := range s.Options {
		o.Settings[k] = v
	}
	return o, nil
}

// Open connects to the server and pings it.
func Open(ctx context.Context, s Settings) (*DB, error) {
	o, err := s.ClientOptions()
	if err != nil {
		return nil, err
	}
	return adapters.OpenSQL(ctx, Kind, ch.Connector(o), s.Pool, s.DialTimeout)
}

// Schema is how ClickHouse runs the migrations in migrations/clickhouse: the record
// in a MergeTree table of the connection's database, made outside a transaction
// (ClickHouse has none), and a lock in this process only, as ClickHouse has no lock
// goose can take: one deploy step runs the migrations. The record table is local to
// the server it is made on; on a cluster, a migration writes ON CLUSTER DDL itself
// and the migrations run against one node.
func (s Settings) Schema() adapters.Schema {
	return adapters.Schema{Migrations: s.Migrations, Dialect: adapters.Dialect{
		Store: func(table string) (database.Store, error) {
			return database.NewStore(database.DialectClickHouse, table)
		},
		NoTransactions: true,
	}}
}
