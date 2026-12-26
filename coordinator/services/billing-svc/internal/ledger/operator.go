package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Arrived is money that an operator found in our wallet: all that one transaction on the
// chain brought.
type Arrived struct {
	Number        int64
	Transaction   string // its signature on the chain
	Sender        string // the wallet that it came from, "" when nobody knows
	Amount        int64
	Note, NotedBy string
	Checked       bool // against the chain, when it was written down
	CreatedAt     time.Time

	State       string     // operator, booked, sent_back or closed
	WorkspaceID *uuid.UUID // where it was booked
	DoneBy      string
}

// became says what has happened to it.
func (a Arrived) became() string {
	if a.DoneBy == byPing {
		return "Ping has named its transaction since: go on with the entry from Ping"
	}
	return became(a.State, a.WorkspaceID)
}

func became(state string, workspace *uuid.UUID) string {
	switch state {
	case "booked":
		return "it was already booked into workspace " + workspace.String()
	case "sent_back":
		return "it was already sent back"
	case "closed":
		return "it was already closed"
	}
	return "it waits on the page of the credit"
}

const arrivedColumns = `number, transaction, sender, amount, note, noted_by, checked, created_at, state, workspace_id, done_by`

func (a *Arrived) columns() []any {
	return []any{&a.Number, &a.Transaction, &a.Sender, &a.Amount, &a.Note, &a.NotedBy, &a.Checked, &a.CreatedAt, &a.State, &a.WorkspaceID, &a.DoneBy}
}

// The transaction $1, also when a person copied its signature with a letter lost or wrong: it then
// still begins or ends like it. No two real ones do. Of an entry by hand, and of what Ping has named.
const (
	byHandLike = `(left(transaction, 40) = left($1, 40) OR right(transaction, 40) = right($1, 40))`
	byPingLike = `(left(outside, 40) = left($1, 40) OR right(outside, 40) = right($1, 40))`
)

// arrived returns nil when there is none.
func arrived(ctx context.Context, q querier, rest string, arg any) (*Arrived, error) {
	var a Arrived
	err := q.QueryRow(ctx, `SELECT `+arrivedColumns+` FROM credit_money `+rest, arg).Scan(a.columns()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &a, err
}

// WriteDown puts money from our wallet on the list of what waits for a person, once for each
// transaction, and returns its number there. What came through Ping is there already.
func (l *Ledger) WriteDown(ctx context.Context, a Arrived) (number int64, err error) {
	var no *Refusal
	err = pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := lockTransactions(ctx, tx, []string{a.Transaction}); err != nil {
			return err
		}
		there, err := arrived(ctx, tx, `WHERE `+byHandLike+` ORDER BY transaction <> $1, number LIMIT 1`, a.Transaction)
		switch {
		case err != nil:
			return err
		case there == nil:
		case there.Transaction != a.Transaction:
			no = &Refusal{Code: AlreadyHandled, Message: fmt.Sprintf(
				"entry %d has almost the same signature, %s: one of the two is copied wrong. About that entry: %s", there.Number, there.Transaction, there.became())}
			return nil
		case there.Sender == a.Sender && there.Amount == a.Amount && there.Note == a.Note && there.NotedBy == a.NotedBy:
			number = there.Number
			return nil
		default:
			no = &Refusal{Code: AlreadyHandled, Message: fmt.Sprintf(
				"this transaction is written down already, as entry %d with %s: %s", there.Number, GridText(there.Amount), there.became())}
			return nil
		}
		var payment, state string
		var workspace *uuid.UUID
		err = tx.QueryRow(ctx, `SELECT payment_id, state, workspace_id FROM ping_money WHERE `+byPingLike+` ORDER BY number DESC LIMIT 1`, a.Transaction).
			Scan(&payment, &state, &workspace)
		if err == nil {
			no = &Refusal{Code: AlreadyHandled, Message: fmt.Sprintf("this transaction came through Ping, for payment %s: %s", payment, became(state, workspace))}
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		return tx.QueryRow(ctx, `INSERT INTO credit_money (transaction, sender, amount, note, noted_by, checked) VALUES ($1, $2, $3, $4, $5, $6) RETURNING number`,
			a.Transaction, a.Sender, a.Amount, a.Note, a.NotedBy, a.Checked).Scan(&number)
	})
	if err == nil && no != nil {
		return 0, no
	}
	return number, err
}

// Waiting returns the 100 oldest entries that nobody has handled, and how many there are in all.
func (l *Ledger) Waiting(ctx context.Context) (list []Arrived, all int, err error) {
	rows, err := l.pool.Query(ctx, `
		SELECT `+arrivedColumns+`, count(*) OVER () FROM credit_money WHERE done_at IS NULL ORDER BY number LIMIT 100`)
	if err != nil {
		return nil, 0, err
	}
	list, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (a Arrived, err error) {
		return a, row.Scan(append(a.columns(), &all)...)
	})
	return list, all, err
}

func finish(ctx context.Context, tx pgx.Tx, number int64, state string, workspace *uuid.UUID, who, why string) error {
	_, err := tx.Exec(ctx, `
		UPDATE credit_money SET state = $2, workspace_id = $3, done_at = clock_timestamp(), done_by = $4, done_why = $5
		 WHERE number = $1`, number, state, workspace, who, why)
	return err
}

// NotConfirmed returns an entry that waits and that the chain had not confirmed, or nil.
func (l *Ledger) NotConfirmed(ctx context.Context, number int64) (*Arrived, error) {
	return arrived(ctx, l.pool, `WHERE number = $1 AND done_at IS NULL AND NOT checked`, number)
}

var noEntry = &Refusal{Code: UnknownMoney, Message: "no such entry"}

// Book makes credit of money from our wallet, in the workspace that a person has chosen.
// Whoever comes second changes nothing.
func (l *Ledger) Book(ctx context.Context, number int64, workspace uuid.UUID, who, why string) error {
	if err := l.knows(ctx, workspace); err != nil {
		return err
	}
	return l.locked(ctx, workspace, func(tx pgx.Tx, _ account) (*Refusal, error) {
		a, err := arrived(ctx, tx, `WHERE number = $1 FOR UPDATE`, number)
		switch {
		case err != nil:
			return nil, err
		case a == nil:
			return noEntry, nil
		case a.State == "booked" && *a.WorkspaceID == workspace: // the same press of the button, repeated
			return nil, nil
		case a.State != "operator":
			return &Refusal{Code: AlreadyHandled, Message: a.became()}, nil
		}
		// The limit of the day is over all workspaces, so bookings come one after another.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('credit_money booked'))`); err != nil {
			return nil, err
		}
		var inLimit bool
		if err := tx.QueryRow(ctx,
			`SELECT coalesce(sum(amount), 0) + $1::bigint <= $2::bigint FROM credit_money
			  WHERE state = 'booked' AND done_at > clock_timestamp() - interval '24 hours'`,
			a.Amount, l.limits.BookedPerDay).Scan(&inLimit); err != nil {
			return nil, err
		}
		if !inLimit {
			return &Refusal{Code: BookingsUsedUp, Message: "of money from our wallet, " + GridText(l.limits.BookedPerDay) +
				" can be booked in 24 hours, and with this it would be more. The setting is IOGRID_CREDIT_BOOKED_PER_DAY"}, nil
		}
		if err := post(ctx, tx, entry{workspace, "topup", a.Transaction, a.Amount, 0, who, why}); err != nil {
			return nil, err
		}
		if a.Amount > l.limits.GrantMax {
			checked := "The chain has confirmed the amount: compare the workspace"
			if !a.Checked {
				checked = "The chain had not confirmed it when " + a.NotedBy + " wrote it down: look there, and compare the workspace"
			}
			if err := raise(ctx, tx, "money_booked", a.Transaction, fmt.Sprintf(
				"%s has booked %s from our wallet into workspace %s, more than one grant may be. Transaction %s. %s. "+
					"If it is wrong, take the credit back (8.1 of the runbook).", who, GridText(a.Amount), workspace, a.Transaction, checked)); err != nil {
				return nil, err
			}
		}
		return nil, finish(ctx, tx, number, "booked", &workspace, who, why)
	})
}

// CloseMoney takes money off the list that will never be credit. With sentBack it is written
// down before somebody sends it, so that it goes back once and is never booked as well.
func (l *Ledger) CloseMoney(ctx context.Context, number int64, sentBack bool, who, why string) error {
	state := "closed"
	if sentBack {
		state = "sent_back"
	}
	var no *Refusal
	err := pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		a, err := arrived(ctx, tx, `WHERE number = $1 FOR UPDATE`, number)
		switch {
		case err != nil:
			return err
		case a == nil:
			no = noEntry
		case a.State == state && a.DoneBy == who: // the same press of the button, repeated
		case a.State != "operator":
			no = &Refusal{Code: AlreadyHandled, Message: a.became()}
		default:
			return finish(ctx, tx, number, state, nil, who, why)
		}
		return nil
	})
	if err == nil && no != nil {
		return no
	}
	return err
}

// TakeBack takes credit out of a workspace again, once per id: at most what grants, money from
// our wallet and Ping have given it, and also when it is spent. The balance is below zero then, and
// new builds wait until it is filled up.
func (l *Ledger) TakeBack(ctx context.Context, id, workspace uuid.UUID, amount int64, who, why string) error {
	if err := l.knows(ctx, workspace); err != nil {
		return err
	}
	return l.locked(ctx, workspace, func(tx pgx.Tx, _ account) (*Refusal, error) {
		e := entry{workspace, "takeback", id.String(), -amount, 0, who, why}
		if there, no, err := repeated(ctx, tx, e); there || err != nil {
			return no, err
		}
		var given int64
		if err := tx.QueryRow(ctx, `
			SELECT coalesce(sum(available), 0)::bigint FROM credit_entry
			 WHERE workspace_id = $1 AND kind IN ('grant', 'topup', 'takeback')`, workspace).Scan(&given); err != nil {
			return nil, err
		}
		if amount > given {
			return &Refusal{Code: NotPossible, Message: "of the credit that this workspace was given, " + GridText(max(given, 0)) + " can be taken back"}, nil
		}
		if _, err := tx.Exec(ctx, `UPDATE credit_account SET taken_back = taken_back + $2 WHERE workspace_id = $1`, workspace, amount); err != nil {
			return nil, err
		}
		return nil, post(ctx, tx, e)
	})
}

// knows refuses a workspace that never had an entry here: most likely its id is mistyped.
func (l *Ledger) knows(ctx context.Context, workspace uuid.UUID) error {
	var known bool
	err := l.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM credit_account WHERE workspace_id = $1)`, workspace).Scan(&known)
	if err == nil && !known {
		return &Refusal{Code: UnknownWorkspace, Message: "this workspace never had credit: check the id"}
	}
	return err
}
