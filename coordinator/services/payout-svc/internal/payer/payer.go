// Package payer sends the payouts that the ledger has approved, each of them exactly once
// (docs/adr/0009). What it signs is stored before it is sent, and nothing is signed a second
// time before the chain has said for certain that the first transaction can never count.
package payer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/iogrid/iogrid/coordinator/services/payout-svc/internal/chain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Settings are the limits of payout-svc itself. The ledger has its own; the lower one counts.
type Settings struct {
	OwnerPerDay    int64 // for one owner, in the smallest part of a GRID
	AllPerDay      int64 // for all together
	LamportsPerDay int64 // the fees and the opened accounts of all together

	Every  time.Duration // from one round to the next
	Open   time.Duration // the same while a transfer is under way
	Second time.Duration // between the two looks that find a transaction lost
	Check  time.Duration // from one check of the wallet to the next while nothing is to be paid
	Late   time.Duration // so long may the chain not answer before a person hears of it
}

// Payer is one worker. Any number may run; one of them works.
type Payer struct {
	pool  *pgxpool.Pool
	chain *chain.Client
	set   Settings
	log   *slog.Logger

	failing time.Time // since when no round has gone well; zero when the last one has
}

// New makes a worker.
func New(pool *pgxpool.Pool, c *chain.Client, set Settings, log *slog.Logger) *Payer {
	return &Payer{pool: pool, chain: c, set: set, log: log}
}

// Run works until the context ends.
func (p *Payer) Run(ctx context.Context) {
	for ctx.Err() == nil {
		if err := p.turn(ctx); err != nil && ctx.Err() == nil {
			p.log.ErrorContext(ctx, "the turn of the payouts ended", "err", err)
		}
		sleep(ctx, p.set.Every)
	}
}

func sleep(ctx context.Context, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

// turn is the time in which this worker is the one that works: as long as its connection to
// the database holds the lock. All that it writes goes over that same connection, so a worker
// that has lost the lock cannot write either.
type turn struct {
	*Payer
	db *pgx.Conn

	settled uint64    // from this final height on nothing that was signed before the turn can come
	seen    uint64    // the newest final slot that a node has shown
	checked time.Time // when the wallet was last found sound
	refused map[uuid.UUID]int
}

func (p *Payer) turn(ctx context.Context) error {
	c, err := p.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	db := c.Hijack() // the lock belongs to the connection: it is closed, never handed back
	defer func() {
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = db.Close(end)
	}()
	var mine bool
	err = db.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended('payout-svc', 0))`).Scan(&mine)
	if err != nil || !mine {
		return err
	}
	t := &turn{Payer: p, db: db, refused: map[uuid.UUID]int{}}
	for {
		open, err := t.round(ctx)
		if ctx.Err() != nil {
			return nil
		}
		t.went(ctx, err)
		if db.IsClosed() {
			return err
		}
		if open {
			sleep(ctx, p.set.Open)
		} else {
			sleep(ctx, p.set.Every)
		}
	}
}

// went keeps for how long the rounds have been failing.
func (t *turn) went(ctx context.Context, err error) {
	if err == nil {
		t.failing = time.Time{}
		return
	}
	t.log.ErrorContext(ctx, "a round of the payouts failed", "err", err)
	if t.failing.IsZero() {
		t.failing = time.Now()
	}
	if time.Since(t.failing) >= t.set.Late {
		t.alarm(ctx, "stuck", "No round of the payouts has gone well for "+t.set.Late.String()+
			". Nothing is lost, and nothing goes out. The last reason: "+err.Error())
	}
}

// alarm tells a person, at most once a day about the same thing.
func (t *turn) alarm(ctx context.Context, what, text string) {
	t.log.ErrorContext(ctx, "payout alarm", "about", what, "text", text)
	if err := alarm(ctx, t.db, what, text); err != nil {
		t.log.ErrorContext(ctx, "the alarm is not stored", "err", err)
	}
}

func alarm(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, what, text string) error {
	rows, _ := db.Query(ctx, `
		INSERT INTO alarm (kind, reference, text)
		VALUES ('payout_svc', $1 || ' ' || (now() AT TIME ZONE 'UTC')::date, $2)
		ON CONFLICT (kind, reference) DO NOTHING`, what, text)
	rows.Close()
	return rows.Err()
}

// round follows what is under way, and then pays what waits. It says whether something is
// under way when it ends.
func (t *turn) round(ctx context.Context) (open bool, err error) {
	if err := t.chain.Check(ctx); err != nil {
		if errors.Is(err, chain.ErrOtherChain) {
			t.alarm(ctx, "other chain", "The node of the payouts serves another chain than the settings name. Nothing goes out.")
		}
		return false, err
	}
	final, err := t.final(ctx)
	if err != nil {
		return false, err
	}
	if t.settled == 0 {
		newest, err := t.chain.Newest(ctx)
		if err != nil {
			return false, err
		}
		// A transaction is good for 150 blocks. This waits for twice as many, for whatever
		// the worker before us, or a database that was since restored, may have sent last.
		t.settled = newest.Height + 300
	}
	all, err := t.underway(ctx)
	if err != nil {
		return false, err
	}
	var errs []error
	for _, a := range all {
		if err := t.follow(ctx, a, final); err != nil {
			errs = append(errs, fmt.Errorf("attempt %d: %w", a.id, err))
		}
	}
	if err := errors.Join(errs...); err != nil && t.db.IsClosed() {
		return false, err
	}
	waiting, amount, err := t.waiting(ctx)
	if err != nil {
		return false, errors.Join(append(errs, err)...)
	}
	if len(waiting) > 0 || time.Since(t.checked) >= t.set.Check {
		fine, err := t.sound(ctx, final, amount)
		if err != nil || !fine {
			return len(all) > 0, errors.Join(append(errs, err)...)
		}
		t.checked = time.Now()
	}
	if len(waiting) == 0 || final.Height < t.settled {
		return len(all)+len(waiting) > 0, errors.Join(errs...)
	}
	for _, id := range waiting {
		if err := t.pay(ctx, id, final); err != nil {
			errs = append(errs, fmt.Errorf("payout %s: %w", id, err))
			if t.db.IsClosed() || ctx.Err() != nil {
				break
			}
		}
	}
	all, err = t.underway(ctx)
	return len(all) > 0, errors.Join(append(errs, err)...)
}

// final is the newest final block. A node that is behind what was already seen is refused:
// it would not know of a transaction that has long gone through.
func (t *turn) final(ctx context.Context) (chain.Tip, error) {
	if t.seen == 0 {
		err := t.db.QueryRow(ctx, `
			SELECT greatest((SELECT max(slot) FROM payout_look), (SELECT max(first_slot) FROM payout_attempt), 0)`).
			Scan(&t.seen)
		if err != nil {
			return chain.Tip{}, err
		}
	}
	final, err := t.chain.Final(ctx)
	if err != nil {
		return chain.Tip{}, err
	}
	if final.Slot < t.seen {
		return chain.Tip{}, fmt.Errorf("the node is behind: its final slot is %d, and %d was seen before", final.Slot, t.seen)
	}
	t.seen = final.Slot
	return final, nil
}

// waiting is every approved payout that needs a transaction, the oldest first, and their sum.
func (t *turn) waiting(ctx context.Context) (ids []uuid.UUID, sum int64, err error) {
	rows, _ := t.db.Query(ctx, `
		SELECT p.id, p.amount FROM owner_payout p
		WHERE p.paid_at IS NULL AND p.returned_at IS NULL
		  AND NOT EXISTS (SELECT FROM payout_attempt a WHERE a.payout_id = p.id AND a.outcome IN ('', 'paid'))
		ORDER BY p.created_at, p.id`)
	var id uuid.UUID
	var amount int64
	_, err = pgx.ForEachRow(rows, []any{&id, &amount}, func() error {
		ids, sum = append(ids, id), sum+amount
		return nil
	})
	return ids, sum, err
}
