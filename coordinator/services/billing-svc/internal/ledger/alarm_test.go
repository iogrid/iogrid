package ledger

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The rounds go on while the database gives no answer, and end with their context.
func TestWatchGoesOn(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none")
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	synctest.Test(t, func(t *testing.T) {
		var log bytes.Buffer
		ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
		defer cancel()
		New(pool, Limits{}).Watch(ctx, nil, nil, slog.New(slog.NewTextHandler(&log, nil)))
		if n := strings.Count(log.String(), "could not be looked at"); n != 3 {
			t.Errorf("%d rounds in two and a half minutes, want 3:\n%s", n, log.String())
		}
	})
}
