package ledger

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
		       mailed_at = NULL, mail_tries = 0, mail_next_at = now()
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

// Mail sends one text to the operators.
type Mail func(ctx context.Context, subject, text string) error

// Watch looks at the holds and top-ups and mails the new alarms, now and once a minute, and
// checks the books and mixes the customers of the VPN, now and once a day. Every replica does it: what one has done, the others
// find done. It also puts what the owners of the Macs earned into their balances, approves the
// payouts and mails them. A nil mail sends none.
func (l *Ledger) Watch(ctx context.Context, mail Mail, owners MailTo, log *slog.Logger) {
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
		if mail != nil {
			if err := l.mailAlarms(ctx, mail); err != nil {
				log.Error("the alarms could not be mailed, they stand on the first page of the admin console",
					slog.String("error", err.Error()))
			}
		}
		if err := l.mailOwners(ctx, owners); err != nil {
			log.Error("the owners of the Macs could not be mailed", slog.String("error", err.Error()))
		}
		if err := l.forgetAsks(ctx); err != nil {
			log.Error("the old asks for a Ping wallet could not be deleted", slog.String("error", err.Error()))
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

// mailAlarms sends what is due: the new alarms together in one mail, and each that failed
// before alone, so that a text which the mail server refuses holds back no other. An
// alarm is mailed again when the server's yes did not arrive.
func (l *Ledger) mailAlarms(ctx context.Context, mail Mail) error {
	return errors.Join(l.mailDue(ctx, mail, false), l.mailDue(ctx, mail, true))
}

// mailDue goes on until nothing is due or a mail fails.
func (l *Ledger) mailDue(ctx context.Context, mail Mail, again bool) error {
	for {
		alarms, err := l.claim(ctx, again)
		if err != nil || len(alarms) == 0 {
			return err
		}
		var ids []int64
		var text strings.Builder
		for _, a := range alarms {
			ids = append(ids, a.ID)
			fmt.Fprintf(&text, "%s  %s\r\n\r\n", a.CreatedAt.UTC().Format("2006-01-02 15:04 UTC"), a.Text)
		}
		text.WriteString("Each one stands on the first page of the admin console until somebody closes it.\r\n")
		if err := mail(ctx, fmt.Sprintf("ioGrid: %d new alarm(s)", len(ids)), text.String()); err != nil {
			return err
		}
		if _, err := l.pool.Exec(ctx, `UPDATE alarm SET mailed_at = now() WHERE id = ANY($1)`, ids); err != nil {
			return err
		}
	}
}

// claim takes the new alarms, or one that failed before, and sets when their mail is due
// again should it fail: after 1, 2, 4 and at most 60 minutes, longer than a mail may take.
// So no row is locked while a mail is on its way.
func (l *Ledger) claim(ctx context.Context, again bool) ([]Alarm, error) {
	rows, err := l.pool.Query(ctx, `
		WITH due AS (
			SELECT id FROM alarm
			 WHERE mailed_at IS NULL AND closed_at IS NULL AND mail_next_at <= now() AND (mail_tries > 0) = $1
			 ORDER BY mail_next_at, id LIMIT CASE WHEN $1 THEN 1 ELSE 50 END FOR UPDATE SKIP LOCKED)
		UPDATE alarm
		   SET mail_tries = mail_tries + 1, mail_next_at = now() + least(60, 1 << least(mail_tries, 6)) * interval '1 minute'
		  FROM due WHERE alarm.id = due.id
		RETURNING alarm.id, alarm.text, alarm.created_at`, again)
	if err != nil {
		return nil, err
	}
	alarms, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (a Alarm, err error) {
		return a, row.Scan(&a.ID, &a.Text, &a.CreatedAt)
	})
	slices.SortFunc(alarms, func(a, b Alarm) int { return cmp.Compare(a.ID, b.ID) })
	return alarms, err
}
