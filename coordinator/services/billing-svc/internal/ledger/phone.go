package ledger

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/shared/phoneday"
)

// PhonePrice is what a phone of "My phones" costs: the first minutes of its day at the full
// price of a minute, the others at the low one, and its data for each started GB and day.
type PhonePrice struct {
	Low   int64
	GBDay int64
	First int           // so many minutes of a day have the full price
	Day   time.Duration // so long is a day
	Days  []PhoneDay
}

// PhoneDay is one day of a phone: when it began and how many of its minutes had the full price.
type PhoneDay struct {
	PhoneID string
	Begins  time.Time
	Minutes int
}

// Phones answers what the phones of a workspace cost, with their days: those that still run, and
// those that ended a short time ago, because an open phone may have minutes of one that are not
// charged yet. Whoever counts them needs the day they belong to. A phone that is open longer than
// that may still have all its minutes uncharged: so also the days from one Length before the first
// opening that goes on.
func (l *Ledger) Phones(ctx context.Context, workspace uuid.UUID) (PhonePrice, error) {
	p := PhonePrice{First: phoneday.First, Day: phoneday.Length}
	if err := l.pool.QueryRow(ctx, `
		SELECT coalesce(max(amount) FILTER (WHERE item = $1), 0), coalesce(max(amount) FILTER (WHERE item = $2), 0)
		FROM price`, phoneLowMinute, phoneGBDay).Scan(&p.Low, &p.GBDay); err != nil {
		return p, err
	}
	rows, err := l.pool.Query(ctx, `
		SELECT phone_id, begins_at, minutes FROM phone_day
		WHERE workspace_id = $1 AND begins_at > least(clock_timestamp() - $2::interval,
			(SELECT min(created_at) FROM credit_hold WHERE workspace_id = $1 AND phone_id <> '' AND closed_at IS NULL) - $3::interval)
		ORDER BY phone_id, begins_at`, workspace, phoneday.Told, phoneday.Length)
	if err != nil {
		return p, err
	}
	p.Days, err = pgx.CollectRows(rows, pgx.RowToStructByPos[PhoneDay])
	return p, err
}

// The rows of the table price that only a phone has.
const (
	phoneLowMinute = "phone_low_minute"
	phoneGBDay     = "phone_gb_day"
)

// next is where the minutes of a hold go on that no slice has charged yet: when the first of
// them begins, and the days of its phone then. The days change only under the lock of the
// workspace, so of two openings of one phone each sees what the other has charged.
type next struct {
	h    Hold
	from time.Time
	days phoneday.Days
}

// following loads next. began is when the first minute of the hold began, later by the time in
// which nobody could use the phone; zero: the hold's own start.
func following(ctx context.Context, tx pgx.Tx, h Hold, began time.Time) (next, error) {
	n := next{h: h}
	if h.LowPrice == 0 {
		return n, nil
	}
	if began.IsZero() {
		began = h.CreatedAt
	}
	n.from = began.Add(time.Duration(h.EarnedMinutes) * time.Minute)
	rows, err := tx.Query(ctx, `
		SELECT begins_at, minutes FROM phone_day
		WHERE workspace_id = $1 AND phone_id = $2 AND begins_at > $3::timestamptz - $4::interval
		ORDER BY begins_at`, h.WorkspaceID, h.PhoneID, n.from, phoneday.Length)
	if err != nil {
		return n, err
	}
	days, err := pgx.CollectRows(rows, pgx.RowToStructByPos[phoneday.Day])
	n.days = days
	return n, err
}

// pays says how many of the minutes an amount pays for.
func (n next) pays(minutes int, amount int64) int {
	if n.h.LowPrice == 0 {
		return int(min(int64(minutes), max(amount, 0)/n.h.Price))
	}
	return n.days.Pays(n.h.prices(), n.from, minutes, amount)
}

// count says how many of the minutes have the low price when no more than full have the full one.
func (n next) count(minutes, full int) (low int, after phoneday.Days) {
	if n.h.LowPrice == 0 {
		return 0, nil
	}
	return n.days.Count(n.from, minutes, full)
}

// within says how many of the minutes may have the full price so that the amount pays for all.
func (n next) within(minutes int, amount int64) int {
	if n.h.LowPrice == 0 {
		return minutes
	}
	return int(min(int64(minutes), max(0, amount-n.h.LowPrice*int64(minutes))/(n.h.Price-n.h.LowPrice)))
}

// keep writes the days after minutes were charged.
func (n next) keep(ctx context.Context, tx pgx.Tx, after phoneday.Days) error {
	for _, day := range after {
		if _, err := tx.Exec(ctx, `
			INSERT INTO phone_day (workspace_id, phone_id, begins_at, minutes) VALUES ($1, $2, $3, $4)
			ON CONFLICT (workspace_id, phone_id, begins_at) DO UPDATE SET minutes = EXCLUDED.minutes
			WHERE phone_day.minutes <> EXCLUDED.minutes`,
			n.h.WorkspaceID, n.h.PhoneID, day.Begins, day.Full); err != nil {
			return err
		}
	}
	return nil
}
