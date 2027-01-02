package direct

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/iogrid/iogrid/coordinator/services/build-gateway/internal/credit"
)

const (
	// waitsFor is how long after a pass its receipts are waited for.
	waitsFor = 15 * time.Minute
	// givenUp is when billing-svc gives up a pass that nobody settles, for nothing. It is the most that it takes (MostAILost
	// there), so that this service can be away for hours and every owner of a computer still gets what was signed.
	givenUp = 6 * time.Hour
	// unanswered is how old a row is of which nobody can still be asking the ledger: give has settling for that.
	unanswered = time.Minute

	everyRound = 30 * time.Second
	atOnce     = 200
	// failures in a row say that billing-svc is not there. One alone may be the fault of one pass, which must not hold
	// back the others until they are given up.
	failures = 3
	keptFor  = 30 * 24 * time.Hour
)

// Ledger is where a pass is settled. The same end may be said again: the first one counts.
type Ledger interface {
	End(ctx context.Context, call, workspace string, units int) error
}

// Run settles what has ended, now, twice a minute, and when a computer says that a pass is over, until ctx is done.
func (a *Accounts) Run(ctx context.Context) {
	a.since = a.Table.now()
	tick := time.NewTicker(everyRound)
	defer tick.Stop()
	for {
		if err := a.Round(ctx); err != nil && ctx.Err() == nil {
			a.Log.ErrorContext(ctx, "not all passes could be settled; the next round goes on", "error", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-a.ended:
		}
	}
}

// Round ends the passes whose receipts nobody waits for any more, and those of which nobody knows whether the ledger has
// heard of them, and settles all that have ended.
func (a *Accounts) Round(ctx context.Context) error {
	t := a.Table
	now := t.now()
	over := now.Add(-waitsFor)
	if a.since.After(over) { // the computers could not hand in their receipts before, and do it now
		over = time.Time{}
	}
	if _, err := t.pool.Exec(ctx, `UPDATE build_gateway_direct_passes SET ended_at = $1`+these(`ended_at IS NULL AND (expires_at <= $2 OR most IS NULL AND issued_at < $3)`),
		now, over, now.Add(-unanswered)); err != nil {
		a.since = now // without the database no receipt was taken either
		return fmt.Errorf("direct: end old passes: %w", err)
	}
	for more := true; more; {
		var err error
		if more, err = a.settle(ctx); err != nil {
			return err
		}
	}
	if _, err := t.pool.Exec(ctx, `DELETE FROM build_gateway_direct_passes`+these(`closed_at < $1`), t.now().Add(-keptFor)); err != nil {
		return fmt.Errorf("direct: forget old passes: %w", err)
	}
	return nil
}

// settle tells the ledger what some of the ended passes have used. more: there may be others. The lock only saves work
// when two pods run: the sum is right without it, because a row that has ended does not change and the ledger takes the
// first end.
func (a *Accounts) settle(ctx context.Context) (more bool, err error) {
	tx, err := a.Table.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("direct: settle: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var mine bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtextextended('direct: settle', 0))`).Scan(&mine); err != nil || !mine {
		return false, err
	}
	rows, err := tx.Query(ctx, `SELECT jti, workspace_id, signed, counted, own, issued_at FROM build_gateway_direct_passes
 WHERE ended_at IS NOT NULL AND closed_at IS NULL AND (most IS NOT NULL OR issued_at < $2) ORDER BY issued_at, jti LIMIT $1`,
		atOnce, a.Table.now().Add(-unanswered)) // else the ledger may hear of its end first
	if err != nil {
		return false, fmt.Errorf("direct: settle: %w", err)
	}
	type over struct {
		JTI, Workspace  string
		Signed, Counted int64
		Own             bool
		Issued          time.Time
	}
	all, err := pgx.CollectRows(rows, pgx.RowToStructByPos[over])
	if err != nil {
		return false, fmt.Errorf("direct: settle: %w", err)
	}
	slices.SortFunc(all, func(x, y over) int { return strings.Compare(x.JTI, y.JTI) }) // see these
	var silent error
	failed := 0
	for _, p := range all {
		if !p.Own {
			err := a.Ledger.End(ctx, p.JTI, p.Workspace, int(p.Signed))
			if no := (*credit.Refusal)(nil); errors.As(err, &no) {
				// It will say the same tomorrow.
				if p.Signed > 0 {
					a.Log.ErrorContext(ctx, "the ledger does not know a pass, so it is not charged", "pass", p.JTI, "units", p.Signed, "error", err.Error())
				}
			} else if err != nil {
				silent = fmt.Errorf("direct: settle %s: %w", p.JTI, err)
				if failed++; failed == failures {
					break
				}
				continue
			}
			failed = 0
			if p.Signed > 0 && a.Table.now().Sub(p.Issued) >= givenUp {
				a.Log.ErrorContext(ctx, "a pass was settled so late that the ledger may have given it up for nothing", "pass", p.JTI, "units", p.Signed)
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE build_gateway_direct_passes SET closed_at = $2 WHERE jti = $1`, p.JTI, a.Table.now()); err != nil {
			return false, fmt.Errorf("direct: settle: %w", err)
		}
		a.Log.InfoContext(ctx, "a pass is settled", "pass", p.JTI, "units", p.Signed, "counted", p.Counted, "free", p.Own)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("direct: settle: %w", err)
	}
	return len(all) == atOnce && silent == nil, silent
}
