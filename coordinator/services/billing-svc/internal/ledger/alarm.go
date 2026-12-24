package ledger

import (
	"context"
	"fmt"
	"log/slog"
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

// Watch looks at the holds and mails the new alarms, now and once a minute. Every
// replica does it: what one has done, the others find done. A nil mail sends none.
func (l *Ledger) Watch(ctx context.Context, mail Mail, log *slog.Logger) {
	for tick := time.NewTicker(time.Minute); ; {
		if err := l.lookAtHolds(ctx); err != nil {
			log.Error("the holds could not be looked at", slog.String("error", err.Error()))
		}
		if mail != nil {
			if err := l.mailAlarms(ctx, mail); err != nil {
				log.Error("the alarms could not be mailed, they stand on the first page of the admin console",
					slog.String("error", err.Error()))
			}
		}
		select {
		case <-ctx.Done():
			tick.Stop()
			return
		case <-tick.C:
		}
	}
}

// lookAtHolds raises an alarm for each hold older than three days, longer than any
// build waits and runs, and deletes the holds of 0 after one day.
func (l *Ledger) lookAtHolds(ctx context.Context) error {
	if _, err := l.pool.Exec(ctx, `
		INSERT INTO alarm (kind, reference, text)
		SELECT 'old_hold', build_id, 'Build ' || build_id || ' has held credit of workspace ' || workspace_id
		       || ' for more than three days. If it has ended, give the credit back with a refund.'
		  FROM credit_hold WHERE closed_at IS NULL AND created_at < now() - interval '3 days'
		    ON CONFLICT (kind, reference) DO NOTHING`); err != nil {
		return err
	}
	_, err := l.pool.Exec(ctx,
		`DELETE FROM credit_hold WHERE reserved_minutes = 0 AND closed_at < now() - interval '1 day'`)
	return err
}

// mailAlarms sends what was not mailed yet as one mail. The rows are marked only
// after the server has taken it: a crash between the two mails them again.
func (l *Ledger) mailAlarms(ctx context.Context, mail Mail) error {
	return pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, text, created_at FROM alarm WHERE mailed_at IS NULL AND closed_at IS NULL
			 ORDER BY id LIMIT 50 FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return err
		}
		var ids []int64
		var text strings.Builder
		for rows.Next() {
			var id int64
			var line string
			var at time.Time
			if err := rows.Scan(&id, &line, &at); err != nil {
				return err
			}
			ids = append(ids, id)
			fmt.Fprintf(&text, "%s  %s\r\n\r\n", at.UTC().Format("2006-01-02 15:04 UTC"), line)
		}
		if err := rows.Err(); err != nil || len(ids) == 0 {
			return err
		}
		text.WriteString("Each one stands on the first page of the admin console until somebody closes it.\r\n")
		if err := mail(ctx, fmt.Sprintf("ioGrid: %d new alarm(s)", len(ids)), text.String()); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE alarm SET mailed_at = now() WHERE id = ANY($1)`, ids)
		return err
	})
}
