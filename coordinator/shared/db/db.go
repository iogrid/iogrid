// Package db provides a shared pgx pool factory and a goose-based migration
// runner for iogrid coordinator services. Each service owns its own logical
// database (postgres-per-service) but they all share the same physical CNPG
// cluster.
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/iogrid/iogrid/coordinator/shared/settings"
)

// Config holds the parameters needed to connect to Postgres.
type Config struct {
	// URL is a libpq-style connection string. When empty, falls back to
	// the DATABASE_URL env var.
	URL string
	// MaxConns caps the pool size. Defaults to 10.
	MaxConns int32
	// ConnectTimeout caps how long Connect() will block. Defaults to 10s.
	ConnectTimeout time.Duration
}

// NewPool opens a pgx connection pool. It does NOT ping the database
// synchronously — call Ping() yourself or rely on the /readyz probe.
func NewPool(ctx context.Context, cfg Config) (*pgxpool.Pool, error) {
	url := cfg.URL
	if url == "" {
		url = os.Getenv("DATABASE_URL")
	}
	if url == "" {
		return nil, fmt.Errorf("no database url configured (set DATABASE_URL or Config.URL)")
	}

	pgxCfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, addressError(url, err)
	}
	pgxCfg.BeforeConnect = currentPassword(url)
	if cfg.MaxConns > 0 {
		pgxCfg.MaxConns = cfg.MaxConns
	} else {
		pgxCfg.MaxConns = 10
	}
	pgxCfg.MaxConnLifetime = 30 * time.Minute
	pgxCfg.MaxConnIdleTime = 5 * time.Minute

	timeout := cfg.ConnectTimeout
	if timeout == 0 {
		timeout = 10 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(dialCtx, pgxCfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	return pool, nil
}

// OpenSQL is NewPool for code that needs a database/sql handle.
func OpenSQL(databaseURL string) (*sql.DB, error) {
	cfg, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, addressError(databaseURL, err)
	}
	return stdlib.OpenDB(*cfg, stdlib.OptionBeforeConnect(currentPassword(databaseURL))), nil
}

// currentPassword returns the hook that gives a new connection the password
// that the mounted file holds now. An address that was set as a plain variable
// keeps the password in it.
func currentPassword(databaseURL string) func(context.Context, *pgx.ConnConfig) error {
	return func(_ context.Context, cc *pgx.ConnConfig) error {
		password, ok, err := settings.DatabasePassword(databaseURL)
		if ok && err == nil {
			cc.Password = password
		}
		return err
	}
}

// addressError replaces the driver's error for an address it cannot parse. The
// driver repeats the address and blanks out the password, but an unescaped
// character such as "/" makes it take a part of the password for the port.
func addressError(databaseURL string, err error) error {
	if _, bad := url.Parse(databaseURL); bad != nil && strings.Contains(databaseURL, "://") {
		return errors.New("the database address is not a valid URL (is the password percent-encoded?)")
	}
	if reason := errors.Unwrap(err); reason != nil {
		return fmt.Errorf("the database address cannot be used: %w", reason)
	}
	return errors.New("the database address cannot be used")
}

// PingProbe returns a ReadinessProbe-compatible function that pings the
// database. Use it via health.Registry.AddProbe.
func PingProbe(pool *pgxpool.Pool) func() error {
	return func() error {
		if pool == nil {
			return fmt.Errorf("db pool is nil")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return pool.Ping(ctx)
	}
}

// MigrateUp runs all pending goose migrations from the given directory.
// goose uses database/sql, so we open a sql.DB over the same connection
// string (pgx stdlib driver) and close it immediately after migration.
func MigrateUp(ctx context.Context, databaseURL, migrationsDir string) error {
	if databaseURL == "" {
		databaseURL = os.Getenv("DATABASE_URL")
	}
	if databaseURL == "" {
		return fmt.Errorf("no database url configured")
	}
	sqlDB, err := OpenSQL(databaseURL)
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("goose dialect: %w", err)
	}
	if err := goose.UpContext(ctx, sqlDB, migrationsDir); err != nil {
		return fmt.Errorf("goose up: %w", err)
	}
	return nil
}

// MigrateUpFS runs all pending goose-up migrations from an embedded
// (or otherwise virtual) filesystem rooted at the given directory.
//
// Services own their migrations as `//go:embed migrations/*.sql` so the
// binary is self-contained — no separate migrations directory needs to
// ship with the container. Every coordinator service that owns a Store
// must call this exactly once at startup, AFTER db.NewPool but BEFORE
// store.New, so the schema exists before any request handler can touch
// it.
//
// goose maintains its own bookkeeping table (goose_db_version), so this
// is idempotent across pod restarts.
func MigrateUpFS(ctx context.Context, databaseURL string, fsys fs.FS, dir string) error {
	if databaseURL == "" {
		databaseURL = os.Getenv("DATABASE_URL")
	}
	if databaseURL == "" {
		return fmt.Errorf("no database url configured")
	}
	sqlDB, err := OpenSQL(databaseURL)
	if err != nil {
		return err
	}
	defer sqlDB.Close()

	goose.SetBaseFS(fsys)
	defer goose.SetBaseFS(nil)

	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("goose dialect: %w", err)
	}
	if err := goose.UpContext(ctx, sqlDB, dir); err != nil {
		return fmt.Errorf("goose up: %w", err)
	}
	return nil
}
