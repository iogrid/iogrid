//go:build integration

package ledger

import (
	"context"
	"errors"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

// Two replicas and the watcher, every call on builds, grants and money that others use too, with
// wrong workspaces among them, while the database cuts connections at random moments.
func TestCutConnectionsKeepEverySum(t *testing.T) {
	limits := wide
	limits.OpenBuilds = 8
	l := fresh(t, limits)
	replicas := []*Ledger{l, New(connect(t, nil), limits)}
	spaces := []uuid.UUID{l.funded(t, 90), l.funded(t, 90), l.funded(t, 90)}
	builds, grants, mac := make([]string, 90), make([]uuid.UUID, 30), uuid.New()
	for i := range builds {
		builds[i] = build()
	}
	for i := range grants {
		grants[i] = uuid.New()
	}
	money := make([]Arrived, 30)
	for i := range money {
		money[i] = found(int64(1 + i%5))
	}

	ctx := context.Background()
	stop, cutter := make(chan struct{}), connect(t, nil)
	var beside sync.WaitGroup
	var cuts, worked, unknown atomic.Int64
	beside.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(15 * time.Millisecond):
			}
			if tag, err := cutter.Exec(ctx, `
				SELECT pg_terminate_backend(pid) FROM pg_stat_activity
				 WHERE datname = current_database() AND pid <> pg_backend_pid() AND state <> 'idle' ORDER BY random() LIMIT 2`); err == nil {
				cuts.Add(tag.RowsAffected())
			}
			_ = replicas[rand.IntN(2)].lookAtHolds(ctx)
		}
	})
	l.atOnce(t, 40, func(worker int) error {
		r := rand.New(rand.NewPCG(892, uint64(worker)))
		for range 150 {
			l, i := replicas[r.IntN(2)], r.IntN(len(builds))
			ws := spaces[i%3]
			if r.IntN(12) == 0 {
				ws = spaces[r.IntN(3)]
			}
			var err error
			switch r.IntN(16) {
			case 0, 1, 2, 3:
				_, err = l.Reserve(ctx, Order{BuildID: builds[i], WorkspaceID: ws, APIKey: "ci", Minutes: 1 + i%20})
			case 4, 5, 6:
				_, err = l.Close(ctx, builds[i], ws, ran(time.Duration(i%25)*time.Minute, mac))
			case 7:
				_, err = l.Close(ctx, builds[i], ws, nil)
			case 8:
				_, err = l.Refund(ctx, builds[i], who, "x")
			case 9, 10:
				g := r.IntN(len(grants))
				err = l.Grant(ctx, grants[g], spaces[r.IntN(3)], int64(1+g)*minutePrice, who, "x")
			case 11:
				err = l.Freeze(ctx, ws, r.IntN(3) == 0, who, "x")
			case 12:
				g := r.IntN(len(grants))
				err = l.TakeBack(ctx, grants[g], spaces[r.IntN(3)], int64(1+g)*minutePrice, who, "x")
			case 13:
				_, err = l.WriteDown(ctx, money[r.IntN(len(money))])
			case 14:
				err = l.Book(ctx, int64(1+r.IntN(len(money))), ws, who, "x")
			case 15:
				err = l.CloseMoney(ctx, int64(1+r.IntN(len(money))), r.IntN(2) == 0, who, "x")
			}
			var no *Refusal
			if err == nil {
				worked.Add(1)
			} else if !errors.As(err, &no) {
				unknown.Add(1)
			}
		}
		return nil
	})
	close(stop)
	beside.Wait()
	if cuts.Load() == 0 || worked.Load() == 0 || unknown.Load() == 0 {
		t.Errorf("%d connections were cut, %d calls worked, of %d nobody knows: that tried nothing", cuts.Load(), worked.Load(), unknown.Load())
	}
	t.Logf("%d connections were cut, %d calls worked, of %d nobody knows", cuts.Load(), worked.Load(), unknown.Load())

	// A cut can come so late that its call has ended: the connection lies idle in the pool, and the
	// next call on it gets the error. Here that happens every time, to all of them, and what follows
	// reads over new ones.
	if _, err := cutter.Exec(ctx, `
		SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()`); err != nil {
		t.Fatalf("cutting the idle connections: %v", err)
	}
	l.pool.Reset()

	// fresh checks the sums. Each hold also has exactly the entries that it says.
	for what, rows := range map[string]string{
		"holds without their reserve": `credit_hold h WHERE reserved_minutes > 0 AND NOT EXISTS (SELECT 1 FROM credit_entry e
			WHERE e.kind = 'reserve' AND e.reference = h.build_id AND e.workspace_id = h.workspace_id
			  AND e.reserved = h.price * h.reserved_minutes AND e.available = -e.reserved)`,
		"closed holds without their close": `credit_hold h WHERE reserved_minutes > 0 AND closed_at IS NOT NULL AND NOT EXISTS (SELECT 1 FROM credit_entry e
			WHERE e.kind = 'close' AND e.reference = h.build_id AND e.workspace_id = h.workspace_id
			  AND e.reserved = -h.price * h.reserved_minutes AND e.available = h.price * (h.reserved_minutes - h.charged_minutes))`,
		"refunds that are not the charge": `credit_entry e LEFT JOIN credit_hold h ON h.build_id = e.reference WHERE e.kind = 'refund'
			AND (h.closed_at IS NULL OR e.available <> h.price * h.charged_minutes OR e.workspace_id <> h.workspace_id)`,
		"entries of builds without a hold": `credit_entry e WHERE e.kind IN ('reserve', 'close', 'refund')
			AND NOT EXISTS (SELECT 1 FROM credit_hold h WHERE h.build_id = e.reference)`,
	} {
		if n := l.count(t, rows); n != 0 {
			t.Errorf("%d %s", n, what)
		}
	}
}
