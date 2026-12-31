// Package mailnews tells of what happens in the ledger and what its person gets a mail about: the
// first GRID for a computer, and GRID that somebody bought. Package news of the coordinator says how,
// docs/adr/0017-mails-that-people-need.md why.
package mailnews

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/services/billing-svc/internal/ledger"
	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// Run tells it until ctx ends.
func Run(ctx context.Context, pool *pgxpool.Pool, identityURL, serviceToken string, log *slog.Logger) {
	news.New(identityURL, serviceToken, log, first(pool), paid(pool)).Run(ctx)
}

// first are the owners whose first GRID are of the last day. Less than 0.01 is not worth a mail, so
// it waits until there is more.
func first(pool *pgxpool.Pool) news.Look {
	return func(ctx context.Context) ([]news.Event, error) {
		return look(ctx, pool, func(row pgx.CollectableRow) (news.Event, error) {
			var owner uuid.UUID
			var at time.Time
			err := row.Scan(&owner, &at)
			return news.Event{Kind: news.First, Name: owner.String(), About: owner.String(), User: owner, At: at}, err
		}, `SELECT owner_user_id, min(closed_at) FROM earning
			 WHERE owner_user_id IS NOT NULL AND amount > 0 AND reversed_at IS NULL
			 GROUP BY owner_user_id
			HAVING min(closed_at) > now() - interval '24 hours' AND sum(amount) >= $1`, ledger.Grid/100)
	}
}

// paid are the payments of the last day that are in a balance. Each is credit once, by its id at Ping,
// so that is the name of its one mail too. The mail goes to the person who placed the order, not to the
// others of the workspace. Where nobody knows that person, as of money that one of us booked for another
// workspace, it goes to the owner of the workspace that has the GRID. So it does where the person has
// deleted the account, which only identity-svc knows: About tells it the workspace, also for the mail's button.
func paid(pool *pgxpool.Pool) news.Look {
	return func(ctx context.Context) ([]news.Event, error) {
		return look(ctx, pool, func(row pgx.CollectableRow) (news.Event, error) {
			var workspace uuid.UUID
			var who string
			e := news.Event{Kind: news.Paid}
			err := row.Scan(&e.Name, &workspace, &e.At, &e.Facts.Minutes, &e.Facts.Late, &e.Facts.Test, &who)
			e.About = workspace.String()
			if buyer, bad := uuid.Parse(who); bad == nil && buyer != uuid.Nil {
				e.User = buyer
			} else {
				e.Workspace = workspace
			}
			return e, err
		}, `SELECT m.id, m.workspace_id, m.done_at, greatest(0, floor(extract(epoch FROM m.done_at - m.received_at) / 60))::int,
			       m.kind = 'late', m.simulated, coalesce(t.who, '')
			  FROM ping_money m LEFT JOIN topup t ON t.id = m.topup_id AND t.workspace_id = m.workspace_id
			 WHERE m.state = 'booked' AND m.taken_back = 0 AND m.done_at > now() - interval '24 hours' AND m.credit >= $1
			 ORDER BY m.done_at, m.id`, ledger.Grid/100)
	}
}

func look(ctx context.Context, pool *pgxpool.Pool, event pgx.RowToFunc[news.Event], sql string, args ...any) ([]news.Event, error) {
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, event)
}
