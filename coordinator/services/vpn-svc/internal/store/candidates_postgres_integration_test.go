//go:build integration

package store

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"

	pb "github.com/iogrid/iogrid/coordinator/internal/pb/iogrid/vpn/v1"
)

// The network addresses of a computer that reports no more go; those that
// somebody still reads stay, also those of every other computer.
func TestPostgresCleanCandidates_OldAddressesGoAndNobodyElses(t *testing.T) {
	pool, cleanup := newPostgresFixture(t)
	defer cleanup()
	p := &Postgres{pool: pool}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	gone, counted, reporting := uuid.New(), uuid.New(), uuid.New()
	for provider, age := range map[uuid.UUID]time.Duration{
		gone:      2 * time.Hour,
		counted:   30 * time.Minute, // expired, but the middle latency reads it
		reporting: 0,
	} {
		if err := p.RegisterCandidates(ctx, provider, []*pb.IceCandidate{{
			Foundation: "1", Component: 1, Transport: "udp", Priority: 1,
			ConnectionAddress: "192.0.2.7", ConnectionPort: 51820,
			CandidateType: "host", LatencyMs: 20,
		}}); err != nil {
			t.Fatal(err)
		}
		if _, err := p.pool.Exec(ctx, `
			UPDATE ice_candidates
			   SET discovered_at = NOW() - $2::interval,
			       expires_at = NOW() - $2::interval + INTERVAL '5 minutes'
			 WHERE provider_id = $1`, provider, age.String()); err != nil {
			t.Fatal(err)
		}
	}
	rows := func(provider uuid.UUID) (n int) {
		t.Helper()
		if err := p.pool.QueryRow(ctx,
			`SELECT count(*) FROM ice_candidates WHERE provider_id = $1`, provider).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	go CleanCandidates(ctx, p, time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for until := time.Now().Add(10 * time.Second); rows(gone) != 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(until) {
			t.Fatal("the addresses of a computer that reports no more are still there")
		}
	}
	if rows(counted) != 1 || rows(reporting) != 1 {
		t.Fatalf("addresses that are still read: %d of 1 and %d of 1 left", rows(counted), rows(reporting))
	}
}
