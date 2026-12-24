// Package db unit tests. These focus on argument validation so they
// can run in CI without a live Postgres; the actual goose-up execution
// is covered by per-service integration tests under
// internal/auth/integration_test.go and internal/store/store_pg_test.go.
package db

import (
	"context"
	"net"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func TestMigrateUpFS_RejectsEmptyURL(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	fsys := fstest.MapFS{
		"migrations/0001_noop.sql": &fstest.MapFile{Data: []byte("-- +goose Up\n-- +goose Down\n")},
	}
	err := MigrateUpFS(context.Background(), "", fsys, "migrations")
	if err == nil {
		t.Fatalf("expected error when DATABASE_URL is empty, got nil")
	}
	if !strings.Contains(err.Error(), "no database url") {
		t.Fatalf("unexpected error message: %v", err)
	}
}

func TestMigrateUpFS_RejectsBadDSN(t *testing.T) {
	fsys := fstest.MapFS{
		"migrations/0001_noop.sql": &fstest.MapFile{Data: []byte("-- +goose Up\n-- +goose Down\n")},
	}
	// Use a DSN that parses but can't dial — sql.Open returns nil error
	// (it's lazy), but goose.UpContext will fail on the actual query.
	// What we really want to check is that the function returns *some*
	// error rather than panic'ing or hanging.
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already-cancelled context guarantees a fast fail
	err := MigrateUpFS(ctx, "postgres://nobody:nothing@127.0.0.1:1/none?connect_timeout=1", fsys, "migrations")
	if err == nil {
		t.Fatalf("expected an error against an unreachable DSN, got nil")
	}
}

// The driver's own message for the first address has both halves of the password
// in it. The next ones are valid URLs in which the password has become the host
// or the name of the database, and the driver would have that in the error of the
// first connection. For the others it has the whole address without the password.
func TestAddressErrorHasNoPassword(t *testing.T) {
	for addr, want := range map[string]string{
		"postgres://user:s3cr3t/s3cr3t%zz@localhost:5432/db":                     "not a valid URL",
		"postgres://user:/s3cr3t@localhost:5432/db":                              "not a valid URL",
		"postgresql://user:12/s3cr3t@localhost:5432/db":                          "not a valid URL",
		"postgres://user:?s3cr3t@localhost:5432/db":                              "not a valid URL",
		"postgres://user:#s3cr3t@localhost:5432/db":                              "not a valid URL",
		"postgres://user:pa@s3cr3t/x@localhost:5432/db":                          "not a valid URL",
		"postgres://user:pa@s3cr3t?x@localhost:5432/db":                          "not a valid URL",
		"postgres://user:s3cr3t@localhost:5432/db?sslmode=verify-everything":     "sslmode is invalid",
		"postgres://user:s3cr3t@localhost/db?sslmode=require&sslrootcert=/gone":  "unable to read CA file",
		`host=localhost password='it\'s s3cr3t' user=u dbname=db sslmode=surely`: "sslmode is invalid",
	} {
		_, poolErr := NewPool(context.Background(), Config{URL: addr})
		_, sqlErr := OpenSQL(addr)
		for name, err := range map[string]error{
			"NewPool": poolErr, "OpenSQL": sqlErr,
			"MigrateUpFS": MigrateUpFS(context.Background(), addr, fstest.MapFS{}, "."),
		} {
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v, want %q", name, err, want)
			} else if strings.Contains(err.Error(), "s3cr3t") {
				t.Errorf("%s has the password in its message", name)
			}
		}
	}
}

func TestAddressesThatAreFine(t *testing.T) {
	for _, addr := range []string{
		"postgres://user:%2Fp%3F%23%40w@localhost:1/a%40b?application_name=x",
		"postgres://user:p@w@localhost:1/db",
		"postgres://localhost/db?user=u&password=p",
		"host=localhost user=u password='a://b/c@d' dbname=db",
	} {
		pool, err := NewPool(context.Background(), Config{URL: addr})
		if err != nil {
			t.Errorf("NewPool %s: %v", addr, err)
			continue
		}
		pool.Close()
		handle, err := OpenSQL(addr)
		if err != nil {
			t.Errorf("OpenSQL %s: %v", addr, err)
			continue
		}
		_ = handle.Close()
	}
}

// A database that takes the connection and says nothing, as one that is being
// moved. Every call that needs a new connection waits for it.
func TestPoolGivesUpOnASilentDatabase(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	pool, err := NewPool(context.Background(), Config{
		URL: "postgres://u:p@" + l.Addr().String() + "/db?sslmode=disable", ConnectTimeout: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	if err := pool.Ping(ctx); err == nil || time.Since(start) > 3*time.Second {
		t.Errorf("after %s: %v, want an error after 200 ms", time.Since(start), err)
	}

	for addr, want := range map[string]time.Duration{
		"postgres://localhost/db":                   10 * time.Second,
		"postgres://localhost/db?connect_timeout=3": 3 * time.Second,
	} {
		pool, err := NewPool(context.Background(), Config{URL: addr})
		if err != nil {
			t.Fatal(err)
		}
		if got := pool.Config().ConnConfig.ConnectTimeout; got != want {
			t.Errorf("%s: a connection may take %s, want %s", addr, got, want)
		}
		pool.Close()
	}
}

func TestMigrateUp_RejectsEmptyURL(t *testing.T) {
	// The original dir-based helper must keep working too — it's still
	// exported for any caller that ships migrations as a real directory.
	t.Setenv("DATABASE_URL", "")
	err := MigrateUp(context.Background(), "", "/nonexistent")
	if err == nil {
		t.Fatalf("expected error when DATABASE_URL is empty, got nil")
	}
}
