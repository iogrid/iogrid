// Package mailnews tells of what happens in the ledger and what its person gets a mail about: the
// first GRID for a computer, GRID that somebody bought, and a wallet that comes to an account or goes. Package news of the coordinator says how,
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
	news.New(identityURL, serviceToken, log, first(pool), paid(pool), wallet(pool), walletOff(pool)).Run(ctx)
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

// wallet are the wallets of the last day, each by its id. Whoever did not set it themselves has until the day on
// which something is sent to it. No mail has the address of a wallet: the page has it.
func wallet(pool *pgxpool.Pool) news.Look {
	return func(ctx context.Context) ([]news.Event, error) {
		return look(ctx, pool, func(row pgx.CollectableRow) (news.Event, error) {
			e := news.Event{Kind: news.Wallet}
			var usable time.Time
			err := row.Scan(&e.Name, &e.User, &e.At, &usable)
			e.About, e.Facts.Day = e.User.String(), usable.UTC().Format(time.DateOnly)
			return e, err
		}, `SELECT id::text, owner_user_id, set_at, usable_at FROM payout_wallet
			 WHERE network = $1 AND set_at > now() - interval '24 hours' ORDER BY id`, ledger.Network)
	}
}

// walletOff are those that somebody took back or disconnected. One that another one followed is none of them.
func walletOff(pool *pgxpool.Pool) news.Look {
	return func(ctx context.Context) ([]news.Event, error) {
		return look(ctx, pool, func(row pgx.CollectableRow) (news.Event, error) {
			e := news.Event{Kind: news.WalletOff}
			err := row.Scan(&e.Name, &e.User, &e.At)
			e.About = e.User.String()
			return e, err
		}, `SELECT w.id::text, w.owner_user_id, o.at
			  FROM payout_wallet w JOIN (SELECT wallet_id, at FROM payout_wallet_undone WHERE why = 'undone'
			                       UNION ALL SELECT wallet_id, at FROM payout_wallet_ended) o ON o.wallet_id = w.id
			 WHERE w.network = $1 AND o.at > now() - interval '24 hours' ORDER BY o.at, w.id`, ledger.Network)
	}
}

func look(ctx context.Context, pool *pgxpool.Pool, event pgx.RowToFunc[news.Event], sql string, args ...any) ([]news.Event, error) {
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, event)
}
