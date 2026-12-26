package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// FromPing is money that waits for the check of its payer or for a person: one receipt, one
// transfer, or a line of transfers below the price that one buyer sent in one day.
type FromPing struct {
	Number int64
	Money
	Transfers   int64
	Day         *time.Time // of a line
	PaymentID   string     // of a line the newest one
	Reference   string
	TopUpID     *uuid.UUID
	FirstSeen   time.Time
	State, Why  string
	WorkspaceID *uuid.UUID // where it was booked
	DoneBy      string
	unitAmount  int64 // what a unit of its top-up adds, 0 when we know none

	turn int64 // the first, second, ... entry of its buyer that waits
}

// Credit is what a person can book it for: the units that were paid, at what our own order says
// that a unit adds, or what one adds today when there is no such order.
func (a FromPing) Credit() int64 {
	if a.unitAmount == 0 {
		return int64(a.Quantity) * UnitAmount
	}
	return int64(a.Quantity) * a.unitAmount
}

// Text explains to a person why it is no credit, and says nothing that the page then refuses.
func (a FromPing) Text() string {
	if a.Day != nil && a.Outside == "" {
		return a.line()
	}
	switch {
	case a.Why == Played:
	case a.Check == Restricted:
		return whyText[Restricted]
	case a.Check == Unchecked:
		return stillChecked + reason(a.Why, a.Simulated)
	case !cleared(a.Check):
		return whyText[UnknownValue] + " Ask Ping."
	}
	return reason(a.Why, a.Simulated)
}

// line is the Text of a line that does not name its transfers.
func (a FromPing) line() string {
	what := "One transfer, less than the price or in another token, so it pays for nothing. "
	if a.Transfers > 1 {
		what = fmt.Sprintf("%d transfers of one buyer in one day, each less than the price or in another token, so they pay for nothing. "+
			"The newest came for the payment that stands here. ", a.Transfers)
	}
	switch a.Check {
	case "clear":
		return what + "Nothing goes back from this page: find it all in our own wallet first. When it makes up a price, give the sum as a grant. Then close this line."
	case Restricted:
		return what + "Ping's check of a payer says restricted. Give nothing and send nothing back. Ask Ping."
	}
	return what + "The check of a payer was not over when it arrived, and this line does not say how it ended. Ask Ping before you give anything, then close this line."
}

// MayBook, MayClose and MaySendBack say what a person can do with it.
func (a FromPing) MayBook() bool {
	return a.State == "operator" && a.Receipt && cleared(a.Check) && bookable[a.Why] && a.Quantity > 0
}

// MayClose is no as long as the payer is unchecked or restricted, for his money can still become
// credit. A line never does, nor what Ping has made itself.
func (a FromPing) MayClose() bool {
	return a.State == "operator" &&
		(a.Day != nil || a.Why == Played || a.Check != Unchecked && a.Check != Restricted)
}

// MaySendBack is only for one transfer that we can name, from a payer who is clear, and not for
// what may be the money of another entry, nor for a test payment: nobody paid that.
func (a FromPing) MaySendBack() bool {
	return a.MayClose() && a.Check == "clear" && a.Outside != "" && !a.Simulated && a.Why != SentBackAtPing && a.Why != SameTransaction
}

const fromPingColumns = `number, id, receipt, token, decimals, amount::text, quantity, kind, simulated, outside, payer, payer_check, received_at, transfers, day,
	payment_id, reference, topup_id, first_seen, state, why, workspace_id, done_by, coalesce((SELECT t.unit_amount FROM topup t WHERE t.id = topup_id), 0)`

func (a *FromPing) columns() []any {
	return []any{&a.Number, &a.ID, &a.Receipt, &a.Token, &a.Decimals, &a.Amount, &a.Quantity, &a.Kind, &a.Simulated, &a.Outside, &a.Payer, &a.Check, &a.ReceivedAt, &a.Transfers, &a.Day,
		&a.PaymentID, &a.Reference, &a.TopUpID, &a.FirstSeen, &a.State, &a.Why, &a.WorkspaceID, &a.DoneBy, &a.unitAmount}
}

// FromPingPage is how many entries WaitingFromPing returns at once.
const FromPingPage = 100

// WaitingFromPing returns a page of what nobody has handled, how much there is in all, and what to
// ask with for the page after it, "" after the last one. The first entry of each buyer stands
// before the second one of any, so nobody hides the money of somebody else.
func (l *Ledger) WaitingFromPing(ctx context.Context, after string) (list []FromPing, all int, next string, err error) {
	var turn, number int64
	if after != "" {
		if n, err := fmt.Sscanf(after, "%d.%d", &turn, &number); n != 2 || err != nil || after != fmt.Sprintf("%d.%d", turn, number) {
			return nil, 0, "", &Refusal{Code: UnknownMoney, Message: "no such page"}
		}
	}
	if err := l.pool.QueryRow(ctx, `SELECT count(*) FROM ping_money WHERE done_at IS NULL`).Scan(&all); err != nil {
		return nil, 0, "", err
	}
	rows, err := l.pool.Query(ctx, `
		SELECT `+fromPingColumns+`, turn
		  FROM (SELECT *, row_number() OVER (PARTITION BY buyer ORDER BY number) AS turn FROM ping_money WHERE done_at IS NULL) m
		 WHERE (turn, number) > ($1, $2) ORDER BY turn, number LIMIT $3`, turn, number, FromPingPage+1)
	if err != nil {
		return nil, 0, "", err
	}
	list, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (a FromPing, err error) {
		return a, row.Scan(append(a.columns(), &a.turn)...)
	})
	if len(list) > FromPingPage {
		list = list[:FromPingPage]
		next = fmt.Sprintf("%d.%d", list[FromPingPage-1].turn, list[FromPingPage-1].Number)
	}
	return list, all, next, err
}

func fromPing(ctx context.Context, q querier, number int64, rest string) (*FromPing, error) {
	var a FromPing
	err := q.QueryRow(ctx, `SELECT `+fromPingColumns+` FROM ping_money WHERE number = $1 `+rest, number).Scan(a.columns()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &Refusal{Code: UnknownMoney, Message: "no such receipt"}
	}
	return &a, err
}

// refusal turns the error of fromPing into the two results of locked.
func refusal(err error) (*Refusal, error) {
	var no *Refusal
	if errors.As(err, &no) {
		return no, nil
	}
	return nil, err
}

// BookFromPing makes credit of a receipt that is none by itself, in the workspace that a person has
// chosen, for as much as Credit says. Whoever comes second changes nothing.
func (l *Ledger) BookFromPing(ctx context.Context, number int64, workspace uuid.UUID, who, why string) error {
	a, err := fromPing(ctx, l.pool, number, "")
	if err != nil {
		return err
	}
	if err := l.knows(ctx, workspace); err != nil {
		return err
	}
	return l.locked(ctx, workspace, func(tx pgx.Tx, _ account) (*Refusal, error) {
		if err := lockTransactions(ctx, tx, []string{a.Outside}); err != nil {
			return nil, err
		}
		a, err := fromPing(ctx, tx, number, "")
		if err != nil {
			return refusal(err)
		}
		was, err := handledOf(ctx, tx, a.Outside)
		switch {
		case err != nil:
			return nil, err
		case a.State == "booked" && *a.WorkspaceID == workspace:
			return nil, nil
		case a.State != "operator" && a.State != "checking":
			return &Refusal{Code: AlreadyHandled, Message: became(a.State, a.WorkspaceID)}, nil
		case !a.MayBook():
			return &Refusal{Code: NotPossible, Message: "this cannot be booked: " + a.Text()}, nil
		case was.back:
			return &Refusal{Code: NotPossible, Message: "this cannot be booked: money of the same transaction was sent back already, and it may be the same money"}, nil
		case was.nameless:
			return &Refusal{Code: NotPossible, Message: "this cannot be booked: money of the same transaction is credit, under a number that Ping names no more, and it may be the same money"}, nil
		}
		if err := post(ctx, tx, entry{workspace, "topup", a.ID, a.Credit(), 0, who, marked(a.Simulated, why)}); err != nil {
			return nil, err
		}
		return nil, finishFromPing(ctx, tx, number, "booked", &workspace, a.Credit(), who, why)
	})
}

// CloseFromPing is CloseMoney for what came through Ping.
// Transfers is how many the person has seen in it: more of them is something else.
func (l *Ledger) CloseFromPing(ctx context.Context, number int64, sentBack bool, transfers int64, who, why string) error {
	a, err := fromPing(ctx, l.pool, number, "")
	if err != nil {
		return err
	}
	state := "closed"
	if sentBack {
		state = "sent_back"
	}
	var no *Refusal
	err = pgx.BeginFunc(ctx, l.pool, func(tx pgx.Tx) error {
		if err := lockTransactions(ctx, tx, []string{a.Outside}); err != nil {
			return err
		}
		a, err := fromPing(ctx, tx, number, "FOR UPDATE")
		if err != nil {
			no, err = refusal(err)
			return err
		}
		// Of one transaction either the receipts count, each for itself, or one entry of wrong
		// money goes back, or what a person wrote down. Whoever has closed one may have given a
		// grant for it.
		var other bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM ping_money WHERE outside = $1 AND id <> $2
			                  AND (state IN ('sent_back', 'closed') AND NOT receipt OR NOT $3 AND receipt))
			    OR EXISTS (SELECT 1 FROM credit_money WHERE `+byHandLike+` AND done_by <> $4)`,
			a.Outside, a.ID, a.Receipt, byPing).Scan(&other); err != nil {
			return err
		}
		switch {
		case a.State == state && a.DoneBy == who: // the same press of the button, repeated
			return nil
		case a.State != "operator" && a.State != "checking":
			no = &Refusal{Code: AlreadyHandled, Message: became(a.State, a.WorkspaceID)}
		case a.Transfers != transfers:
			no = &Refusal{Code: NotPossible, Message: fmt.Sprintf("more has arrived since you looked, these are %d transfers now: look again", a.Transfers)}
		case !a.MayClose():
			no = &Refusal{Code: NotPossible, Message: "this stays open, and nothing goes back: " + a.Text()}
		case sentBack && !a.MaySendBack():
			no = &Refusal{Code: NotPossible, Message: "send nothing back, and close it with a no: " + a.Text()}
		case sentBack && other:
			no = &Refusal{Code: NotPossible, Message: "send nothing back: another entry of the same transaction is credit, was sent back or closed, or waits, and it may be the same money"}
		default:
			return finishFromPing(ctx, tx, number, state, nil, 0, who, why)
		}
		return nil
	})
	if err == nil && no != nil {
		return no
	}
	return err
}
