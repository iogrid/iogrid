package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// A paid month lasts from ends_on - MonthDays to ends_on and has places for devices. The fingerprints of its places are
// made from its secret (server/month.go), so whoever shows the secret finds them all, and nobody finds them without it.
// The first one is the row that the payment has opened.

const (
	// MonthDays is how long a paid month lasts, after the day on which it begins.
	MonthDays = 30
	// MonthDevices is how many devices use a paid month at the same time.
	MonthDevices = 5
	// MonthPlaces is how many different ones use it in all. A place is never given to another device: a hundred could
	// take turns.
	MonthPlaces = 10
	// MonthConnections is how many a device on a paid month has at the same time. It has one, two on the way through two
	// countries, and three while it changes between them. Whoever copies the number of a device to a hundred others
	// has one place and these connections for all.
	MonthConnections = 3
)

// Why a session ended.
const (
	// ExitReasonTakenOff: its device was taken off a paid month.
	ExitReasonTakenOff = "month_taken_off"
	// ExitReasonTooMany: its device has MonthConnections newer ones.
	ExitReasonTooMany = "month_too_many"
)

// What JoinMonths says to a device that gets no place.
var (
	ErrMonthFull    = errors.New("as many devices as can use a paid month use this one")
	ErrMonthWornOut = errors.New("no more devices can use this paid month")
	ErrTakenOff     = errors.New("this device was taken off the paid month")
)

// MonthDevice is a device that uses a paid month.
type MonthDevice struct {
	Customer uuid.UUID
	Kind     string
	Place    string // its fingerprint
}

// monthRow is one device on one paid month.
type monthRow struct {
	used     string
	customer uuid.UUID
	endsOn   time.Time  // the last day, of UTC
	off      *time.Time // since when the device is taken off
	kind     string
}

func (r monthRow) device() MonthDevice { return MonthDevice{r.customer, r.kind, r.used} }

func utcToday() time.Time { return time.Now().UTC().Truncate(24 * time.Hour) }

// paidRun is until when somebody has paid who has these months, in the order of their ends: the end of those that follow
// each other from today. It is the zero time when none covers today.
func paidRun(ends []time.Time, today time.Time) (until time.Time) {
	last := today
	for _, end := range ends {
		if end.Before(today) {
			continue
		}
		if end.AddDate(0, 0, -MonthDays).After(last) {
			break // it begins later, and the days before it are not paid
		}
		last = end
		until = end.AddDate(0, 0, 1) // the whole last day is paid
	}
	return until
}

// join gives a customer a place on each of the months that run or begin later. It returns the rows to write, and who uses
// the first of these months now. months are the places of months that follow each other, rows what is known of them.
func join(rows map[string]monthRow, months [][]string, customer uuid.UUID, kind string, back bool, today time.Time) (write []monthRow, on []MonthDevice, err error) {
	// Whoever was taken off stays off, also in the months after that one, until somebody puts the device back.
newest:
	for i := len(months) - 1; i >= 0 && !back; i-- {
		for _, used := range months[i] {
			if row, ok := rows[used]; ok && row.customer == customer {
				if row.off != nil {
					return nil, nil, ErrTakenOff
				}
				break newest
			}
		}
	}
	first := true
	for _, places := range months {
		paid, ok := rows[places[0]]
		if !ok || paid.endsOn.Before(today) {
			continue
		}
		mine := monthRow{customer: customer, endsOn: paid.endsOn, off: &today}
		var devices []MonthDevice
		for _, used := range places {
			row, taken := rows[used]
			switch {
			case !taken && mine.used == "":
				mine.used = used
			case taken && row.customer == customer:
				mine = row
			}
			if taken && row.off == nil {
				devices = append(devices, row.device())
			}
		}
		var no error
		switch {
		case mine.off == nil: // it has its place
		case len(devices) >= MonthDevices:
			no = ErrMonthFull
		case mine.used == "":
			no = ErrMonthWornOut
		}
		if no == nil && (mine.off != nil || kind != "" && kind != mine.kind) {
			if mine.off != nil {
				devices = append(devices, MonthDevice{customer, kind, mine.used})
			}
			mine.off, mine.kind = nil, kind
			write = append(write, mine)
		}
		if first {
			// Of a later month that is full nobody hears before it begins.
			first, on, err = false, devices, no
		}
	}
	return write, on, err
}

// lockMonthsOf holds back every other change to what a customer has paid, and his new sessions. It comes after the locks
// of the months, and before all others.
func lockMonthsOf(ctx context.Context, tx pgx.Tx, customer uuid.UUID) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 11))`, customer)
	return err
}

// endOldest leaves a customer on a paid month his newest sessions. Of somebody who is signed in, each device has as many:
// any number of them can be on.
func endOldest(ctx context.Context, tx pgx.Tx, newest *Session) error {
	_, err := tx.Exec(ctx, `
		UPDATE vpn_sessions SET terminated_at = now(), exit_reason = $3, state = 'TERMINATING', last_activity_at = now()
		 WHERE id IN (SELECT id FROM vpn_sessions WHERE customer_id = $1 AND key_id IS NOT DISTINCT FROM $6 AND terminated_at IS NULL
		               ORDER BY id = $2 DESC, created_at DESC OFFSET $4)
		   AND EXISTS (SELECT 1 FROM vpn_months WHERE customer_id = $1 AND off_at IS NULL
		                  AND (now() AT TIME ZONE 'UTC')::date BETWEEN ends_on - $5::int AND ends_on)`,
		newest.CustomerID, newest.ID, ExitReasonTooMany, MonthConnections, MonthDays, newest.KeyID)
	return err
}

// inMonths runs do with the rows of these months, while nobody else changes those that have not ended.
func (p *Postgres) inMonths(ctx context.Context, months [][]string, do func(tx pgx.Tx, rows map[string]monthRow) error) error {
	var first, all []string
	for _, places := range months {
		first, all = append(first, places[0]), append(all, places...)
	}
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		// MixMonths writes all rows anew: what is read below has to be there still when it is changed.
		if _, err := tx.Exec(ctx, `LOCK TABLE vpn_months IN ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			SELECT pg_advisory_xact_lock(hashtextextended(used, 17))
			  FROM (SELECT used FROM vpn_months WHERE used = ANY($1) AND ends_on >= (now() AT TIME ZONE 'UTC')::date ORDER BY used) m`, first); err != nil {
			return err
		}
		found, err := tx.Query(ctx, `SELECT used, customer_id, ends_on, off_at, kind FROM vpn_months WHERE used = ANY($1)`, all)
		if err != nil {
			return err
		}
		rows := map[string]monthRow{}
		var r monthRow
		if _, err := pgx.ForEachRow(found, []any{&r.used, &r.customer, &r.endsOn, &r.off, &r.kind}, func() error {
			rows[r.used] = r
			return nil
		}); err != nil {
			return err
		}
		return do(tx, rows)
	})
}

// MonthsOpened implements Store.
func (p *Postgres) MonthsOpened(ctx context.Context, used []string) (n int, err error) {
	err = p.pool.QueryRow(ctx, `
		SELECT COALESCE(min(u.n) FILTER (WHERE m.used IS NULL), count(*) + 1) - 1
		  FROM unnest($1::text[]) WITH ORDINALITY AS u(used, n) LEFT JOIN vpn_months m USING (used)`, used).Scan(&n)
	return n, err
}

// JoinMonths implements Store.
func (p *Postgres) JoinMonths(ctx context.Context, customer uuid.UUID, months [][]string, kind string, back bool) (on []MonthDevice, err error) {
	err = p.inMonths(ctx, months, func(tx pgx.Tx, rows map[string]monthRow) error {
		write, devices, no := join(rows, months, customer, kind, back, utcToday())
		if on = devices; no != nil {
			return no
		}
		for _, m := range write {
			if _, err := tx.Exec(ctx, `
				INSERT INTO vpn_months (used, customer_id, ends_on, kind) VALUES ($1, $2, $3, $4)
				ON CONFLICT (used) DO UPDATE SET off_at = NULL, kind = EXCLUDED.kind`, m.used, m.customer, m.endsOn, m.kind); err != nil {
				return err
			}
		}
		return nil
	})
	return on, err
}

// TakeOffMonths implements Store.
func (p *Postgres) TakeOffMonths(ctx context.Context, months [][]string, which func(MonthDevice) bool) (found bool, err error) {
	err = p.inMonths(ctx, months, func(tx pgx.Tx, rows map[string]monthRow) error {
		var customer uuid.UUID
		for _, r := range rows {
			if which(r.device()) {
				customer = r.customer
			}
		}
		var used []string
		for _, r := range rows {
			if r.customer == customer && !r.endsOn.Before(utcToday()) {
				used = append(used, r.used)
			}
		}
		if found = len(used) > 0; !found {
			return nil
		}
		if err := lockMonthsOf(ctx, tx, customer); err != nil {
			return err
		}
		if off, err := tx.Exec(ctx, `UPDATE vpn_months SET off_at = clock_timestamp() WHERE used = ANY($1) AND off_at IS NULL`, used); err != nil || off.RowsAffected() == 0 {
			return err
		}
		// Whoever has another month goes on.
		_, err = tx.Exec(ctx, `
			UPDATE vpn_sessions SET terminated_at = now(), exit_reason = $2, state = 'TERMINATING', last_activity_at = now()
			 WHERE customer_id = $1 AND terminated_at IS NULL AND NOT EXISTS (
			     SELECT 1 FROM vpn_months WHERE customer_id = $1 AND off_at IS NULL
			        AND (now() AT TIME ZONE 'UTC')::date BETWEEN ends_on - $3::int AND ends_on)`, customer, ExitReasonTakenOff, MonthDays)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("take a device off a paid month: %w", err)
	}
	return found, nil
}

// AddMonth implements Store.
func (p *Postgres) AddMonth(ctx context.Context, customerID uuid.UUID, used, after, kind string) error {
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `LOCK TABLE vpn_months IN ROW EXCLUSIVE MODE`); err != nil {
			return err
		}
		// Two months of one customer at the same time would both follow the same one.
		if err := lockMonthsOf(ctx, tx, customerID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO vpn_months (used, customer_id, ends_on, kind)
			SELECT $1::text, $2::uuid, GREATEST(max(ends_on), (now() AT TIME ZONE 'UTC')::date) + $3::int, $5::text
			  FROM vpn_months WHERE CASE WHEN $4::text = '' THEN customer_id = $2::uuid AND off_at IS NULL ELSE used = $4::text END
			ON CONFLICT (used) DO NOTHING`, used, customerID, MonthDays, after, kind)
		return err
	})
}

// PaidUntil implements Store.
func (p *Postgres) PaidUntil(ctx context.Context, customerID uuid.UUID) (time.Time, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT ends_on FROM vpn_months
		 WHERE customer_id = $1 AND off_at IS NULL AND ends_on >= (now() AT TIME ZONE 'UTC')::date ORDER BY ends_on`, customerID)
	if err != nil {
		return time.Time{}, err
	}
	ends, err := pgx.CollectRows(rows, pgx.RowTo[time.Time])
	return paidRun(ends, utcToday()), err
}

// MixMonths writes all paid months anew, at once and in the order of their fingerprints. PostgreSQL keeps with each row
// the number of the transaction that wrote it, and billing-svc has its books in the same cluster: a payment and the month
// that it bought would have neighbouring numbers for ever. A month that ended KnownFor ago also loses its customer: what
// stays is that its secret is used up.
func MixMonths(ctx context.Context, pool *pgxpool.Pool) error {
	return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		// Reading goes on. A month that is added waits for some milliseconds.
		if _, err := tx.Exec(ctx, `LOCK TABLE vpn_months IN EXCLUSIVE MODE`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			WITH gone AS (DELETE FROM vpn_months RETURNING *, ends_on < (now() AT TIME ZONE $1)::date - $2::int AS old)
			INSERT INTO vpn_months (used, customer_id, ends_on, off_at, kind)
			SELECT used, CASE WHEN old THEN gen_random_uuid() ELSE customer_id END, ends_on,
			       CASE WHEN NOT old THEN off_at END, CASE WHEN old THEN '' ELSE kind END
			  FROM gone ORDER BY used`, "UTC", int(KnownFor.Hours()/24))
		return err
	})
}

// MixMonthsEveryDay does so now and every day until ctx ends.
func MixMonthsEveryDay(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) {
	day := time.NewTicker(24 * time.Hour)
	defer day.Stop()
	for {
		if err := MixMonths(ctx, pool); err != nil && ctx.Err() == nil {
			logger.Error("the paid months were not mixed: their order says more than it should", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			return
		case <-day.C:
		}
	}
}
