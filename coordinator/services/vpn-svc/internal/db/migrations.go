package db

import (
	"context"
	"embed"

	shared "github.com/iogrid/iogrid/coordinator/shared/db"
)

// migrationsFS embeds the *.sql files in this directory at compile time so the
// running binary doesn't depend on a filesystem path. Each file is run once
// at startup via Apply().
//
//go:embed *.sql
var migrationsFS embed.FS

// Apply runs all embedded migrations against the given DATABASE_URL. Pods that
// start together take turns.
func Apply(ctx context.Context, databaseURL string) error {
	return shared.MigrateUpFS(ctx, databaseURL, migrationsFS, ".")
}
