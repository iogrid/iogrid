package ledger

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// Alarm is something that an operator has to look at. It stands on the first page
// of the admin console until somebody closes it.
type Alarm struct {
	ID              int64
	Kind, Reference string
	Text            string
	CreatedAt       time.Time
	MailedAt        *time.Time
}

type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// raise makes one alarm for one thing, however often it is called.
func raise(ctx context.Context, db execer, kind, reference, text string) error {
	_, err := db.Exec(ctx,
		`INSERT INTO alarm (kind, reference, text) VALUES ($1, $2, $3) ON CONFLICT (kind, reference) DO NOTHING`,
		kind, reference, text)
	return err
}

// Raise is for an alarm that another service has found.
func (l *Ledger) Raise(ctx context.Context, kind, reference, text string) error {
	return raise(ctx, l.pool, kind, reference, text)
}

// RaiseAgain is for something that goes on. When somebody closed its alarm before at, the
// alarm is open again, with this text, and is mailed once more.
func (l *Ledger) RaiseAgain(ctx context.Context, kind, reference, text string, at time.Time) error {
	return raiseAgain(ctx, l.pool, kind, reference, text, at)
}

func raiseAgain(ctx context.Context, db execer, kind, reference, text string, at time.Time) error {
	_, err := db.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text) VALUES ($1, $2, $3)
		    ON CONFLICT (kind, reference) DO UPDATE
		   SET text = excluded.text, created_at = excluded.created_at, closed_at = NULL, closed_by = '',
		       mailed_at = NULL
		 WHERE alarm.closed_at < $4`, kind, reference, text, at)
	return err
}

// OpenAlarms returns the 200 newest alarms that nobody has closed.
func (l *Ledger) OpenAlarms(ctx context.Context) ([]Alarm, error) {
	rows, err := l.pool.Query(ctx, `
		SELECT id, kind, reference, text, created_at, mailed_at
		  FROM alarm WHERE closed_at IS NULL ORDER BY id DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Alarm, error) {
		var a Alarm
		err := row.Scan(&a.ID, &a.Kind, &a.Reference, &a.Text, &a.CreatedAt, &a.MailedAt)
		return a, err
	})
}

// CloseAlarm takes an alarm off the first page. Who closed it first stays.
func (l *Ledger) CloseAlarm(ctx context.Context, id int64, who string) error {
	tag, err := l.pool.Exec(ctx, `
		UPDATE alarm SET closed_at = coalesce(closed_at, now()), closed_by = CASE WHEN closed_at IS NULL THEN $2 ELSE closed_by END
		 WHERE id = $1`, id, who)
	if err == nil && tag.RowsAffected() == 0 {
		return &Refusal{Code: UnknownAlarm, Message: "no such alarm"}
	}
	return err
}

// Tell tells identity-svc of an event and returns its answer. It has the words and the address of the operators.
type Tell func(ctx context.Context, e news.Event) (string, error)

// Watch looks at the holds and top-ups and tells of the new alarms, now and once a minute, and
// checks the books and mixes the customers of the VPN, now and once a day. Every replica does it: what one has done, the others
// find done. It also puts what the owners of the Macs earned into their balances, and approves the
// payouts. A nil tell tells nobody.
func (l *Ledger) Watch(ctx context.Context, tell Tell, log *slog.Logger) {
	var checked time.Time
	for tick := time.NewTicker(time.Minute); ; {
		if time.Since(checked) >= 24*time.Hour {
			if err := errors.Join(l.checkBooks(ctx), l.mixVPNCustomers(ctx)); err != nil {
				log.Error("the books could not be checked, or the customers of the VPN not be mixed", slog.String("error", err.Error()))
			} else {
				checked = time.Now()
			}
		}
		if err := errors.Join(l.lookAtHolds(ctx), l.lookAtMoney(ctx)); err != nil {
			log.Error("the holds and top-ups could not be looked at", slog.String("error", err.Error()))
		}
		if err := errors.Join(l.makePayouts(ctx), l.lookAtPayouts(ctx)); err != nil {
			log.Error("the payouts could not be made", slog.String("error", err.Error()))
		}
		if err := l.creditEarnings(ctx); err != nil {
			log.Error("not all that the owners of the Macs earned could go into their balances", slog.String("error", err.Error()))
		}
		if tell != nil {
			if err := l.tellAlarms(ctx, tell); err != nil {
				log.Error("nobody could be told of the new alarms, they stand on the first page of the admin console",
					slog.String("error", err.Error()))
			}
		}
		if err := l.forgetAsks(ctx); err != nil {
			log.Error("the old asks for a Ping wallet and the old mails could not be deleted", slog.String("error", err.Error()))
		}
		select {
		case <-ctx.Done():
			tick.Stop()
			return
		case <-tick.C:
		}
	}
}

// lookAtHolds raises an alarm for each hold that nobody has renewed for three days, longer
// than any build with a fixed time waits and runs, and deletes the holds of 0 after one day.
func (l *Ledger) lookAtHolds(ctx context.Context) error {
	if _, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'old_hold', build_id, 'Build ' || build_id || ' has held credit of workspace ' || workspace_id
		       || ' for more than three days. If it has ended, give the credit back with a refund.'
		  FROM credit_hold WHERE closed_at IS NULL AND coalesce(renewed_at, created_at) < now() - interval '3 days'
		    ON CONFLICT (kind, reference) DO NOTHING`); err != nil {
		return err
	}
	_, err := l.pool.Exec(ctx,
		`DELETE FROM credit_hold WHERE reserved_minutes = 0 AND closed_at < now() - interval '1 day'`)
	return err
}

// tellAlarms tells of all alarms that stand there and that no mail has told of, in one event. While identity-svc
// does not take it, because no such mail leaves yet or because one has just left, they stay as not mailed, and the
// next round tells of them again. Every replica does this: the same alarms make the same name, and one mail.
func (l *Ledger) tellAlarms(ctx context.Context, tell Tell) error {
	var ids []int64
	var newest *time.Time
	if err := l.pool.QueryRow(ctx, `
		SELECT coalesce(array_agg(id ORDER BY id), '{}'), max(created_at) FROM alarm WHERE mailed_at IS NULL AND closed_at IS NULL`).
		Scan(&ids, &newest); err != nil || len(ids) == 0 {
		return err
	}
	state, err := tell(ctx, news.Event{
		Kind: news.Alarm, Name: fmt.Sprintf("%d-%d-%d", len(ids), ids[len(ids)-1], newest.UnixMicro()), About: "operators",
		At: time.Now(), Facts: news.Facts{Alarms: len(ids)},
	})
	if err != nil || state != news.Taken && state != news.Known {
		return err
	}
	// One that was closed and raised again meanwhile is a new one.
	_, err = l.pool.Exec(ctx, `UPDATE alarm SET mailed_at = now() WHERE id = ANY($1) AND created_at <= $2`, ids, *newest)
	return err
}
