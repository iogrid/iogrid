// Package mailnews tells of what happens to a computer and what its owner gets a mail about: it was
// looked at and may work, and there was no sign of it for an hour. Package news of the coordinator
// says how, docs/adr/0017-mails-that-people-need.md why.
package mailnews

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iogrid/iogrid/coordinator/shared/news"
)

// mayWork leaves out the computers that their owner or ioGrid lets rest.
const mayWork = ` p.build_trusted_at IS NOT NULL AND p.removed_at IS NULL AND p.paused_at IS NULL AND p.status IN ('active', 'offline')
			   AND NOT EXISTS (SELECT 1 FROM held_computers h WHERE h.public_key = p.public_key) `

// Run tells it until ctx ends.
func Run(ctx context.Context, pool *pgxpool.Pool, identityURL, serviceToken string, log *slog.Logger) {
	news.New(identityURL, serviceToken, log, ready(pool), silent(pool)).Run(ctx)
}

// ready are the computers that somebody has looked at in the last day and that may work. A computer
// is ready once: another yes after a no is no news.
func ready(pool *pgxpool.Pool) news.Look {
	return func(ctx context.Context) ([]news.Event, error) {
		return look(ctx, pool, news.Ready, `
			SELECT p.id, p.owner_user_id, max(c.answered_at), p.id::text
			  FROM build_checks c JOIN providers p ON p.id = c.provider_id
			 WHERE c.answer AND c.answered_at > now() - interval '24 hours'
			   AND `+mayWork+`
			 GROUP BY p.id ORDER BY p.id`)
	}
}

// silent are the computers that may work and gave no sign for more than an hour, and less than three.
// One that its owner has paused or taken away, or that ioGrid has stopped, is silent with a reason.
//
// When most of all computers fall silent together, it is not they that are silent but we that do
// not hear them. Nobody gets a mail about that.
func silent(pool *pgxpool.Pool) news.Look {
	return func(ctx context.Context) ([]news.Event, error) {
		return look(ctx, pool, news.Silent, `
			WITH heard AS (
				SELECT count(*) FILTER (WHERE last_seen_at > now() - interval '10 minutes') AS now,
				       count(*) FILTER (WHERE last_seen_at BETWEEN now() - interval '3 hours' AND now() - interval '10 minutes') AS before
				  FROM providers WHERE removed_at IS NULL)
			SELECT p.id, p.owner_user_id, p.last_seen_at, p.id || ' ' || extract(epoch FROM p.last_seen_at)::bigint
			  FROM providers p, heard h
			 WHERE p.last_seen_at BETWEEN now() - interval '3 hours' AND now() - interval '1 hour'
			   AND `+mayWork+`
			   AND NOT (h.before >= 3 AND h.before > h.now)
			 ORDER BY p.id`)
	}
}

func look(ctx context.Context, pool *pgxpool.Pool, kind, sql string) ([]news.Event, error) {
	rows, err := pool.Query(ctx, sql)
	if err != nil {
		return nil, fmt.Errorf("look for %s computers: %w", kind, err)
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (news.Event, error) {
		var id uuid.UUID
		e := news.Event{Kind: kind}
		err := row.Scan(&id, &e.User, &e.At, &e.Name)
		e.About = id.String()
		return e, err
	})
}
