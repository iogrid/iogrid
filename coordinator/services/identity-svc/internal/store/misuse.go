package store

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// The steps of a report of misuse. It ends with Answered or with EndedNothing.
const (
	misuseCame      = "came"
	misuseComputer  = "computer"  // a computer was stopped
	misuseCustomer  = "customer"  // the balance of a customer was stopped
	misuseVPN       = "vpn"       // the VPN of a customer was stopped
	misuseForgotten = "forgotten" // who told us was forgotten, because they wanted that
	EndedNothing    = "nothing"
)

// ErrMisuseEnded: nothing is done about a report after its end.
var ErrMisuseEnded = errors.New("identity-svc: this report of misuse has ended")

// misuseKept is how long after its end a report still says who told us, their words, the exit and our notes. As long as
// we keep what a mail to somebody was about (package mails).
const misuseKept = 90 * 24 * time.Hour

// Misuse is what somebody told us, from its arrival to the decision.
type Misuse struct {
	ID         uuid.UUID  `json:"id"`
	ArrivedOn  string     `json:"arrived_on"`
	HappenedAt time.Time  `json:"happened_at"`
	Address    string     `json:"address,omitempty"`
	Port       *int       `json:"port,omitempty"`
	Order      *uuid.UUID `json:"order,omitempty"`
	Mail       string     `json:"mail,omitempty"`
	Says       string     `json:"says,omitempty"`
	NotedAt    time.Time  `json:"noted_at"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	EndedHow   string     `json:"ended_how,omitempty"`
	// Did are the words of its steps after the first, in their order.
	Did   []string     `json:"did"`
	Steps []MisuseStep `json:"steps,omitempty" db:"-"`
}

// MisuseStep is what was done, and who did it.
type MisuseStep struct {
	At       time.Time  `json:"at"`
	Who      *string    `json:"who"`
	What     string     `json:"what"`
	Note     string     `json:"note"`
	Machine  *uuid.UUID `json:"machine,omitempty"`
	Customer *uuid.UUID `json:"customer,omitempty"`
}

const misuseColumns = `SELECT m.id, to_char(m.arrived_on, 'YYYY-MM-DD'), m.happened_at, coalesce(host(m.address), ''), m.port, m.order_id,
	m.mail, m.says, m.noted_at, m.ended_at, coalesce(m.ended_how, ''),
	ARRAY(SELECT s.what FROM misuse_steps s WHERE s.report_id = m.id AND s.what <> 'came' ORDER BY s.id)
	FROM misuse_reports m `

// OpenMisuse are the reports without a decision, the oldest on top. A list has no words of anybody.
func (s *Store) OpenMisuse(ctx context.Context, most int) ([]Misuse, error) {
	return s.misuse(ctx, `WHERE m.ended_at IS NULL ORDER BY m.arrived_on, m.noted_at LIMIT $1`, most)
}

// AllMisuse are the newest reports, or those that were written down before a time.
func (s *Store) AllMisuse(ctx context.Context, before *time.Time, most int) ([]Misuse, error) {
	return s.misuse(ctx, `WHERE $1::timestamptz IS NULL OR m.noted_at < $1 ORDER BY m.noted_at DESC LIMIT $2`, before, most)
}

func (s *Store) misuse(ctx context.Context, which string, args ...any) ([]Misuse, error) {
	rows, err := s.Pool.Query(ctx, misuseColumns+which, args...)
	if err != nil {
		return nil, err
	}
	all, err := pgx.AppendRows([]Misuse{}, rows, pgx.RowToStructByPos[Misuse])
	for i := range all {
		all[i].Says = ""
	}
	return all, err
}

// MisuseOf is one report with its words and its steps. ErrNotFound: there is none.
func (s *Store) MisuseOf(ctx context.Context, id uuid.UUID) (*Misuse, error) {
	rows, err := s.Pool.Query(ctx, misuseColumns+`WHERE m.id = $1`, id)
	if err != nil {
		return nil, err
	}
	one, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Misuse])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	if rows, err = s.Pool.Query(ctx, `SELECT s.at, (SELECT u.primary_email::text FROM users u WHERE u.id = s.by), s.what, s.note, s.machine_id, s.workspace_id
		FROM misuse_steps s WHERE s.report_id = $1 ORDER BY s.id`, id); err != nil {
		return nil, err
	}
	one.Steps, err = pgx.CollectRows(rows, pgx.RowToStructByPos[MisuseStep])
	return &one, err
}

// Told is what an administrator writes down of a report. Exit or Order has to be there.
type Told struct {
	Arrived, Happened time.Time
	Exit              netip.Addr
	Port              int
	Order             *uuid.UUID
	Mail, Says        string
}

// NoteMisuse writes a report down.
func (s *Store) NoteMisuse(ctx context.Context, t Told, by uuid.UUID) (id uuid.UUID, err error) {
	var exit *netip.Addr
	if t.Exit.IsValid() {
		exit = &t.Exit
	}
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO misuse_reports (arrived_on, happened_at, address, port, order_id, mail, says)
			VALUES ($1::date, $2, $3, NULLIF($4, 0), $5, $6, $7) RETURNING id`,
			t.Arrived.Format(time.DateOnly), t.Happened, exit, t.Port, t.Order, t.Mail, t.Says).Scan(&id); err != nil {
			return err
		}
		return addMisuseStep(ctx, tx, id, by, misuseCame, "", nil, nil)
	})
	return id, err
}

func addMisuseStep(ctx context.Context, tx pgx.Tx, report, by uuid.UUID, what, note string, machine, workspace *uuid.UUID) error {
	_, err := tx.Exec(ctx, `INSERT INTO misuse_steps (report_id, by, what, note, machine_id, workspace_id) VALUES ($1, $2, $3, $4, $5, $6)`,
		report, by, what, note, machine, workspace)
	return err
}

// onMisuse holds a report while something is done about it. Forgetting who told us is the only thing after its end.
func (s *Store) onMisuse(ctx context.Context, id uuid.UUID, alsoEnded bool, do func(tx pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var ended bool
		err := tx.QueryRow(ctx, `SELECT ended_at IS NOT NULL FROM misuse_reports WHERE id = $1 FOR UPDATE`, id).Scan(&ended)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case ended && !alsoEnded:
			return ErrMisuseEnded
		}
		return do(tx)
	})
}

// ComputerStopped writes down that a computer was stopped because of a report, CustomerStopped the same of the balance of a
// customer, and VPNStopped of the VPN of one.
func (s *Store) ComputerStopped(ctx context.Context, report, by, machine uuid.UUID, note string) error {
	return s.onMisuse(ctx, report, false, func(tx pgx.Tx) error {
		return addMisuseStep(ctx, tx, report, by, misuseComputer, note, &machine, nil)
	})
}

func (s *Store) CustomerStopped(ctx context.Context, report, by, workspace uuid.UUID, note string) error {
	return s.onMisuse(ctx, report, false, func(tx pgx.Tx) error {
		return addMisuseStep(ctx, tx, report, by, misuseCustomer, note, nil, &workspace)
	})
}

// VPNStopped names the customer as the VPN does: a workspace, an account, or the number of a phone without one.
func (s *Store) VPNStopped(ctx context.Context, report, by, customer uuid.UUID, note string) error {
	return s.onMisuse(ctx, report, false, func(tx pgx.Tx) error {
		return addMisuseStep(ctx, tx, report, by, misuseVPN, note, nil, &customer)
	})
}

// EndMisuse ends a report with Answered or EndedNothing.
func (s *Store) EndMisuse(ctx context.Context, report, by uuid.UUID, how, note string) error {
	return s.onMisuse(ctx, report, false, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE misuse_reports SET ended_at = now(), ended_how = $2 WHERE id = $1`, report, how); err != nil {
			return err
		}
		return addMisuseStep(ctx, tx, report, by, how, note, nil, nil)
	})
}

// ForgetWhoTold takes a person out of a report who has no account and wants to be forgotten. Whoever has an account goes
// with it (erasing).
func (s *Store) ForgetWhoTold(ctx context.Context, report, by uuid.UUID) error {
	return s.onMisuse(ctx, report, true, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE misuse_reports SET mail = '', says = '' WHERE id = $1`, report); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE misuse_steps SET note = '' WHERE report_id = $1 AND note <> ''`, report); err != nil {
			return err
		}
		return addMisuseStep(ctx, tx, report, by, misuseForgotten, "", nil, nil)
	})
}

// PurgeMisuse empties what is over since misuseKept, and after a year the customer who was stopped.
func (s *Store) PurgeMisuse(ctx context.Context) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE misuse_steps SET workspace_id = NULL WHERE workspace_id IS NOT NULL AND at < now() - interval '1 year'`); err != nil {
			return fmt.Errorf("who was stopped for misuse: %w", err)
		}
		for _, sql := range []string{
			`UPDATE misuse_reports SET mail = '', says = '', address = NULL, port = NULL
			  WHERE ended_at < now() - make_interval(secs => $1) AND (mail <> '' OR says <> '' OR address IS NOT NULL OR port IS NOT NULL)`,
			`UPDATE misuse_steps SET note = ''
			  WHERE note <> '' AND report_id IN (SELECT id FROM misuse_reports WHERE ended_at < now() - make_interval(secs => $1))`,
		} {
			if _, err := tx.Exec(ctx, sql, misuseKept.Seconds()); err != nil {
				return fmt.Errorf("old reports of misuse: %w", err)
			}
		}
		return nil
	})
}
