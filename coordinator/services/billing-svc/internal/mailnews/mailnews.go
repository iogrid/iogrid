// Package mailnews tells of what happens in the ledger and what its person gets a mail about: the
// first GRID for a computer, and a payment that took longer than it should. Package news of the
// coordinator says how, docs/adr/0017-mails-that-people-need.md why.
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

// long is how long a payment may take without a word about it.
const long = 5 * time.Minute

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

// paid are the payments of the last day that are in a balance and took long to get there.
func paid(pool *pgxpool.Pool) news.Look {
	return func(ctx context.Context) ([]news.Event, error) {
		return look(ctx, pool, func(row pgx.CollectableRow) (news.Event, error) {
			var id string
			var workspace uuid.UUID
			var at time.Time
			var took float64
			err := row.Scan(&id, &workspace, &at, &took)
			return news.Event{
				Kind: news.Paid, Name: id, About: workspace.String(), Workspace: workspace, At: at,
				Facts: news.Facts{Minutes: int(time.Duration(took * float64(time.Second)).Minutes())},
			}, err
		}, `SELECT id, workspace_id, done_at, extract(epoch FROM done_at - received_at)::float8 FROM ping_money
			 WHERE state = 'booked' AND taken_back = 0 AND done_at > now() - interval '24 hours'
			   AND done_at - received_at > make_interval(secs => $1) AND credit >= $2
			 ORDER BY done_at, id`, long.Seconds(), ledger.Grid/100)
	}
}

func look(ctx context.Context, pool *pgxpool.Pool, event pgx.RowToFunc[news.Event], sql string, args ...any) ([]news.Event, error) {
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, event)
}
