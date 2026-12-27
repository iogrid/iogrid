//go:build integration

package vpn

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Run: BUILD_GATEWAY_TEST_DATABASE_URL=postgres://… go test -tags integration ./internal/vpn
func TestTheTable(t *testing.T) {
	url := os.Getenv("BUILD_GATEWAY_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("BUILD_GATEWAY_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	table := NewTable(pool)
	var all sync.WaitGroup
	for range 4 {
		all.Go(func() {
			if err := table.EnsureSchema(ctx); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	const me, other = "me-of-the-vpn-test", "another-of-the-vpn-test"
	clean := func(ctx context.Context) {
		_, _ = pool.Exec(ctx, `DELETE FROM vpn_devices WHERE owner_id IN ($1, $2)`, me, other)
	}
	clean(ctx)
	t.Cleanup(func() { clean(context.WithoutCancel(ctx)) })

	made, pass, err := table.Make(ctx, me, "computer", "Study", "iPhone")
	if err != nil || len(pass) != passLetters || made.ID == "" || made.Owner != me || made.Computer != "computer" || made.ComputerName != "Study" || made.Name != "iPhone" || made.UsedAt != nil {
		t.Fatalf("%+v, %d letters, %v", made, len(pass), err)
	}
	if target, ok := target(pass + ":1"); !ok {
		t.Errorf("the pass has other letters: %s", target)
	}
	found, err := table.Find(ctx, pass)
	if err != nil || found.ID != made.ID || found.Owner != me {
		t.Errorf("%+v, %v", found, err)
	}
	if _, err := table.Find(ctx, pass[:42]+"-"); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	// The pass is nowhere in the table.
	var rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM vpn_devices d WHERE d::text LIKE '%' || $1::text || '%'`, pass).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d rows have it, %v", rows, err)
	}

	for want := int64(700); want <= 1400; want += 700 {
		if today, err := table.Count(ctx, made.ID, 700); err != nil || today != want {
			t.Errorf("%d, %v", today, err)
		}
	}
	if found, _ = table.Find(ctx, pass); found.Today != 1400 || found.UsedAt == nil {
		t.Errorf("%+v", found)
	}
	if _, err := pool.Exec(ctx, `UPDATE vpn_devices SET day = day - 1 WHERE id = $1`, made.ID); err != nil {
		t.Fatal(err)
	}
	if found, _ = table.Find(ctx, pass); found.Today != 0 {
		t.Errorf("yesterday counts today: %+v", found)
	}
	if today, err := table.Count(ctx, made.ID, 5); err != nil || today != 5 {
		t.Errorf("%d, %v", today, err)
	}
	var whole int64
	if err := pool.QueryRow(ctx, `SELECT all_bytes FROM vpn_devices WHERE id = $1`, made.ID).Scan(&whole); err != nil || whole != 1405 {
		t.Errorf("%d in all, %v", whole, err)
	}

	// As many at once as there may be, and no more.
	made2 := make(chan error, 2*maxDevices)
	for range cap(made2) {
		all.Go(func() {
			_, _, err := table.Make(ctx, me, "computer", "Study", "iPad")
			made2 <- err
		})
	}
	all.Wait()
	close(made2)
	good := 0
	for err := range made2 {
		if err == nil {
			good++
		} else if !errors.Is(err, ErrTooMany) {
			t.Error(err)
		}
	}
	if of, err := table.Of(ctx, me); err != nil || good != maxDevices-1 || len(of) != maxDevices || of[maxDevices-1].ID != made.ID {
		t.Errorf("%d were made, %+v, %v", good, of, err)
	}
	if of, err := table.Of(ctx, other); err != nil || len(of) != 0 {
		t.Errorf("%+v, %v", of, err)
	}

	if err := table.End(ctx, other, made.ID); !errors.Is(err, ErrNone) {
		t.Errorf("somebody else ends it: %v", err)
	}
	if err := table.End(ctx, me, made.ID); err != nil {
		t.Error(err)
	}
	if err := table.End(ctx, me, made.ID); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	if _, err := table.Find(ctx, pass); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	if today, err := table.Count(ctx, made.ID, 5); !errors.Is(err, ErrNone) || today != 10 {
		t.Errorf("%d, %v", today, err)
	}
	if _, err := table.Count(ctx, "none", 5); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
}
