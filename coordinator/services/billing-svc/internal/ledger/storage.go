package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// gigabyte is what a page calls one GB.
const gigabyte = 1 << 30

// StartedGB is how many GB began in so many bytes.
func StartedGB(bytes int64) int64 { return (bytes + gigabyte - 1) / gigabyte }

// ErrOtherDay says that a day is not around the present one by the clock of the ledger.
var ErrOtherDay = errors.New("the day must be today, by UTC, or the one before or after it")

// Storage charges one day of the data that is kept for a phone, and returns what it cost. The day
// is that of UTC, and the entry is for the phone and the day: a call that comes once more, late or
// from another copy of the caller, finds it and charges nothing, whatever size it names. All of it
// is ours, no owner of a Mac keeps the data. Without enough credit nothing is charged and nothing
// is owed: the same day may be asked for again.
func (l *Ledger) Storage(ctx context.Context, workspace uuid.UUID, phone string, day time.Time, bytes int64) (int64, error) {
	var cost int64
	err := l.locked(ctx, workspace, func(tx pgx.Tx, a account) (*Refusal, error) {
		e := entry{workspace: workspace, kind: "storage", reference: phone + "/" + day.Format(time.DateOnly), who: buildGateway}
		var owner uuid.UUID
		err := tx.QueryRow(ctx, `SELECT workspace_id, -available FROM credit_entry WHERE kind = $1 AND reference = $2`,
			e.kind, e.reference).Scan(&owner, &cost)
		switch {
		case err == nil && owner != workspace:
			return &Refusal{Code: OtherContent, Message: "this phone belongs to another workspace"}, nil
		case err == nil:
			return nil, nil
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, err
		}

		var price *int64
		var near bool
		if err := tx.QueryRow(ctx, `
			SELECT (SELECT amount FROM price WHERE item = $1), abs((clock_timestamp() AT TIME ZONE 'UTC')::date - $2::date) <= 1`,
			phoneGBDay, day.Format(time.DateOnly)).Scan(&price, &near); err != nil {
			return nil, err
		}
		if price == nil {
			return nil, ErrNoPrice
		}
		if !near {
			return nil, ErrOtherDay
		}
		gb := StartedGB(bytes)
		cost = *price * gb
		switch {
		case a.frozen:
			return refuse(AccountFrozen, cost, a.available), nil
		case a.available < cost:
			return refuse(InsufficientCredit, cost, a.available), nil
		}
		e.available, e.why = -cost, fmt.Sprintf("%d GB", gb)
		return nil, post(ctx, tx, e)
	})
	return cost, err
}
