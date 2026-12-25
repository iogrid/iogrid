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
	Site string // our web address, as an owner signs it

	OwnerPerDay    int64 // for one owner, in the smallest part of a GRID
	AllPerDay      int64 // for all together
	LamportsPerDay int64 // the fees and the opened accounts of all together

	Every  time.Duration // from one round to the next
	Open   time.Duration // the same while a transfer is under way
	Second time.Duration // between the two looks that find a transaction lost
	Check  time.Duration // from one check of the wallet to the next while nothing is to be paid
	Late   time.Duration // so long may the chain not answer before a person hears of it
	Skew   time.Duration // so far may the clock of the chain be ahead of ours
}

// Payer is one worker. Any number may run; one of them works.
type Payer struct {
	pool  *pgxpool.Pool
	chain *chain.Client
	set   Settings
	log   *slog.Logger

	failing time.Time // since when no round has gone well; zero when the last one has

	// The newest attempt that the books have shown. It is kept here and not in the database,
	// so that a database which was taken back to an earlier hour is found out.
	last struct {
		id        int64
		signature string
	}
	forgotten bool // the books do not have it any more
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

	began   time.Time // since when the lock is ours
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
	t := &turn{Payer: p, db: db, began: time.Now(), refused: map[uuid.UUID]int{}}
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
		what := "stuck"
		if errors.Is(err, chain.ErrUnread) {
			what = "unread"
		}
		t.alarm(ctx, what, "No round of the payouts has gone well for "+t.set.Late.String()+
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
	if whole, err := t.remembered(ctx); err != nil || !whole {
		return false, err
	}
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
	if t.settled == 0 && !final.Made.Before(t.began.Add(t.set.Skew)) {
		// Whatever was signed before this turn, by the worker before us or by a database that
		// was since restored, is good for 150 blocks more than there were then. The first final
		// block from after the start is higher than that, however far this node is behind.
		// Twice as many blocks are waited for.
		t.settled = final.Height + 300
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
	if len(waiting) == 0 || t.settled == 0 || final.Height < t.settled {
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

// remembered says whether the books still have the newest attempt that this worker has seen.
// When they do not, they were taken back to an earlier hour while it worked: what else they
// have lost only a person can find out, so nothing goes out until payout-svc is started again.
func (t *turn) remembered(ctx context.Context) (bool, error) {
	if !t.forgotten {
		var there bool
		var id *int64
		var signature *string
		err := t.db.QueryRow(ctx, `
			SELECT $1::bigint = 0 OR EXISTS (SELECT FROM payout_attempt WHERE id = $1 AND signature = $2), n.id, n.signature
			FROM (SELECT) one
			LEFT JOIN (SELECT id, signature FROM payout_attempt ORDER BY id DESC LIMIT 1) n ON true`,
			t.last.id, t.last.signature).Scan(&there, &id, &signature)
		if err != nil {
			return false, err
		}
		if there {
			if id != nil {
				t.last.id, t.last.signature = *id, *signature
			}
			return true, nil
		}
		t.forgotten = true
	}
	t.alarm(ctx, "books", "Nothing goes out: the books have lost a payout that was signed, so the database was taken back to an earlier hour. "+
		"Set payout-svc to 0 replicas and go on with docs/RUNBOOKS.md, section 10.4. The lost transaction: "+t.last.signature)
	return false, nil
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
