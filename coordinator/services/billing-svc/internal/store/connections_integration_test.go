//go:build integration

package store

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	shareddb "github.com/iogrid/iogrid/coordinator/shared/db"
)

// After 31 days nothing says any more which customer had which connection of the VPN, also not of one with a price: that
// stays for what its computer has passed on. Every other use stays as it is.
func TestForgetConnections(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	ctx := context.Background()
	if err := shareddb.MigrateUpFS(ctx, dsn, Migrations, "migrations"); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	s, customer, day := New(pool), uuid.New(), 24*time.Hour
	for _, use := range []struct {
		kind string
		cost int64
		ago  time.Duration
	}{
		{"BANDWIDTH_VPN", 0, 400 * day}, {"BANDWIDTH_VPN", 0, 31*day + time.Minute}, // gone
		{"BANDWIDTH_VPN", 0, 31*day - time.Minute}, {"BANDWIDTH_VPN", 0, 0},
		{"BANDWIDTH_VPN", 7, 32 * day}, {"BANDWIDTH", 0, 33 * day}, {"IOS_BUILD", 0, 34 * day}, {"ANDROID_BUILD", 9, 35 * day},
	} {
		e := UsageEvent{WorkspaceID: customer, WorkloadID: uuid.New(), WorkloadType: use.kind, CostCents: use.cost, Quantity: 1, RecordedAt: time.Now().Add(-use.ago)}
		if err := s.RecordUsageEvent(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	// How much is counted of a connection that is paid by the gigabyte: the first two are gone, the others can still be counted.
	for _, ago := range []int{400, 32, 31, 0} {
		if _, err := pool.Exec(ctx, `INSERT INTO vpn_use (connection, workspace_id, bytes, day)
			VALUES (gen_random_uuid(), $1, 1, (now() AT TIME ZONE 'UTC')::date - $2::int)`, customer, ago); err != nil {
			t.Fatal(err)
		}
	}
	if n, err := s.ForgetConnections(ctx); err != nil || n != 5 {
		t.Fatalf("%d forgotten, %v; want 5", n, err)
	}
	if n, err := s.ForgetConnections(ctx); err != nil || n != 0 {
		t.Fatalf("%d more, %v", n, err)
	}
	stay, _, err := s.ListUsageEvents(ctx, customer, time.Now().Add(-500*day), time.Now().Add(day), "", 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range stay {
		kinds = append(kinds, e.WorkloadType)
	}
	if want := []string{"BANDWIDTH_VPN", "BANDWIDTH_VPN", "BANDWIDTH", "IOS_BUILD", "ANDROID_BUILD"}; !slices.Equal(kinds, want) {
		t.Errorf("there are still %v, want %v", kinds, want)
	}
	var priced int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM usage_event WHERE workspace_id = workload_id AND workload_type = 'BANDWIDTH_VPN'
		AND cost_cents = 7 AND recorded_at = date_trunc('day', recorded_at, 'UTC')`).Scan(&priced); err != nil || priced != 1 {
		t.Errorf("%d connections with a price are nobody's, %v; want 1", priced, err)
	}
}
