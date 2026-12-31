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
	"github.com/iogrid/iogrid/coordinator/shared/wait"
)

// Config holds the parameters needed to connect to Postgres.
type Config struct {
	// URL is a libpq-style connection string. When empty, falls back to
	// the DATABASE_URL env var.
	URL string
	// MaxConns caps the pool size. Defaults to 10.
	MaxConns int32
	// ConnectTimeout caps how long one connection may take to open, whenever the
	// pool needs one: a call waits for it. Defaults to 10s (the driver's own
	// limit is 2 minutes). A connect_timeout in the URL wins.
	ConnectTimeout time.Duration
}

// Connect is NewPool for the start of a service: it returns when the database has
// answered. A new pod is refused until the network policies know its address, so it
// tries for half a minute before it gives up.
//
// Call it before the service listens. Until then /readyz does not answer, so nobody
// is sent to the pod.
func Connect(ctx context.Context, cfg Config) (*pgxpool.Pool, error) {
	pool, err := NewPool(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := wait.For(ctx, "the database", PingProbe(pool)); err != nil {
		pool.Close()
		return nil, fmt.Errorf("the database does not answer: %w", err)
	}
	return pool, nil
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

	if err := checkAddress(url); err != nil {
		return nil, err
	}
	pgxCfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, addressError(err)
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
	if pgxCfg.ConnConfig.ConnectTimeout == 0 {
		pgxCfg.ConnConfig.ConnectTimeout = timeout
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
	if err := checkAddress(databaseURL); err != nil {
		return nil, err
	}
	cfg, err := pgx.ParseConfig(databaseURL)
	if err != nil {
		return nil, addressError(err)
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

// checkAddress refuses an address whose password is not percent-encoded before
// the driver sees it. The driver takes a part of such a password for the port or
// the name of the database, and both are in its errors.
func checkAddress(databaseURL string) error {
	scheme, _, isURL := strings.Cut(databaseURL, "://")
	if !isURL || strings.Contains(scheme, "=") { // the other form: host=... password=...
		return nil
	}
	if _, err := url.Parse(databaseURL); err != nil || settings.Misread(databaseURL) {
		return errors.New("the database address is not a valid URL (is the password percent-encoded?)")
	}
	return nil
}

// addressError is the driver's error for an address it cannot use, without the
// address.
func addressError(err error) error {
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
	defer func() { _ = sqlDB.Close() }()

	return migrate(ctx, sqlDB, migrationsDir)
}

// MigrateUpFS runs all pending goose-up migrations from an embedded
// (or otherwise virtual) filesystem rooted at the given directory.
//
// Services own their migrations as `//go:embed migrations/*.sql` so the
// binary is self-contained — no separate migrations directory needs to
// ship with the container. Every coordinator service that owns a Store
// must call this exactly once at startup, AFTER db.Connect but BEFORE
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
	defer func() { _ = sqlDB.Close() }()

	goose.SetBaseFS(fsys)
	defer goose.SetBaseFS(nil)

	return migrate(ctx, sqlDB, dir)
}

// migrate lets pods that start together take turns. goose does not: both would
// run the same migration, and one that rewrites rows would do it twice.
//
// The lock belongs to a connection of its own. The callers close sqlDB right
// after this, which ends that connection and with it the lock.
func migrate(ctx context.Context, sqlDB *sql.DB, dir string) error {
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migration lock: %w", err)
	}
	defer func() { _ = conn.Close() }()
	// It asks again and again, and does not wait in the database: CREATE INDEX CONCURRENTLY of the pod that
	// has the lock waits for each older statement, so for this one, and both would wait for ever.
	for {
		var ours bool
		if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtext('goose'))`).Scan(&ours); err != nil {
			return fmt.Errorf("migration lock: %w", err)
		}
		if ours {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("migration lock: %w", ctx.Err())
		case <-time.After(200 * time.Millisecond):
		}
	}

	if err := goose.SetDialect("postgres"); err != nil {
		return fmt.Errorf("goose dialect: %w", err)
	}
	if err := goose.UpContext(ctx, sqlDB, dir); err != nil {
		return fmt.Errorf("goose up: %w", err)
	}
	return nil
}
