package adapters

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"time"
)

// Pool is the connection pool every SQL adapter has. A kind's settings embed it under
// the key "pool".
type Pool struct {
	// MaxOpen is the most connections open at once; 0 means no limit.
	MaxOpen int `yaml:"max_open"`
	// MaxIdle is the most connections kept idle.
	MaxIdle int `yaml:"max_idle"`
	// MaxLifetime closes a connection this long after it was opened; 0 means never.
	MaxLifetime time.Duration `yaml:"max_lifetime"`
	// MaxIdleTime closes a connection that was idle this long; 0 means never.
	MaxIdleTime time.Duration `yaml:"max_idle_time"`
}

// SetDefaults fills a small pool that suits one service.
func (p *Pool) SetDefaults() {
	p.MaxOpen, p.MaxIdle = 10, 5
	p.MaxLifetime, p.MaxIdleTime = time.Hour, 10*time.Minute
}

// Validate reports every problem of the pool.
func (p Pool) Validate() error {
	var errs []error
	if p.MaxOpen < 0 || p.MaxIdle < 0 {
		errs = append(errs, errors.New("pool.max_open and pool.max_idle are 0 or more"))
	}
	if p.MaxOpen > 0 && p.MaxIdle > p.MaxOpen {
		errs = append(errs, errors.New("pool.max_idle is at most pool.max_open"))
	}
	if p.MaxLifetime < 0 || p.MaxIdleTime < 0 {
		errs = append(errs, errors.New("pool.max_lifetime and pool.max_idle_time are 0 or more"))
	}
	return errors.Join(errs...)
}

// SQL is the adapter of every database reached through database/sql: Postgres,
// ClickHouse and DuckDB share it. It is a *sql.DB with a kind, so QueryContext,
// ExecContext, BeginTx and the rest are called on it directly.
type SQL struct {
	*sql.DB
	kind string
}

// OpenSQL makes the adapter of kind from a driver connector, sets the pool and pings
// the database once within timeout (0 means no limit beyond ctx), so wrong settings
// fail at start and not on the first query.
func OpenSQL(ctx context.Context, kind string, c driver.Connector, p Pool, timeout time.Duration) (*SQL, error) {
	db := sql.OpenDB(c)
	db.SetMaxOpenConns(p.MaxOpen)
	db.SetMaxIdleConns(p.MaxIdle)
	db.SetConnMaxLifetime(p.MaxLifetime)
	db.SetConnMaxIdleTime(p.MaxIdleTime)
	s := &SQL{DB: db, kind: kind}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if err := s.Ping(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Kind is the kind the adapter was opened as.
func (s *SQL) Kind() string { return s.kind }

// Ping reports whether the database answers.
func (s *SQL) Ping(ctx context.Context) error { return s.PingContext(ctx) }
