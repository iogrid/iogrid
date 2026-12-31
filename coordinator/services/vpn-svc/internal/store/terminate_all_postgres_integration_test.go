//go:build integration

package store

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
)

// All connections of one customer end; those of everybody else stay open.
// A second call finds nothing to do.
func TestPostgresTerminateAllForCustomer_OnlyHis(t *testing.T) {
	pool, cleanup := newPostgresFixture(t)
	defer cleanup()
	p := &Postgres{pool: pool}
	ctx := context.Background()

	provider, his := uuid.New(), uuid.New()
	seedProviderRow(t, ctx, p, provider)
	var ids []uuid.UUID
	for _, key := range []string{"his-one", "his-two", "of-somebody-else"} {
		ids = append(ids, seedBoundSessionRow(t, ctx, p, provider, key, "", time.Now().UTC()))
	}
	if _, err := p.pool.Exec(ctx,
		`UPDATE vpn_sessions SET customer_id = $1 WHERE id = ANY($2)`, his, ids[:2]); err != nil {
		t.Fatal(err)
	}

	for call, want := range []int{2, 0} {
		n, err := p.TerminateAllForCustomer(ctx, his, "account_deleted")
		if err != nil || n != want {
			t.Fatalf("call %d: ended %d of %d connections (%v)", call+1, n, want, err)
		}
	}
	for i, id := range ids {
		s, err := p.GetSession(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if ended := s.TerminatedAt != nil; ended != (i < 2) {
			t.Errorf("connection %d: ended is %v", i+1, ended)
		}
	}
}
