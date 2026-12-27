package programs

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// That a program is ready is the word of its computer. For one with a port we see it ourselves: program-gateway
// asks it through the line, the way that its customer's requests take, and what those get counts as well. Charged
// is only the time in which it answers. So a computer earns nothing by saying "ready", and a customer pays nothing
// while its requests cannot get in, also when that is our fault.
const (
	// AskEvery is how often a program that answers is asked.
	AskEvery = time.Minute
	// silentFrom: once the last answer is older, all the time since then is not charged.
	silentFrom = 3 * time.Minute
	// answersWithin is how long a run gives no answer, though it is asked, until the copy gets another computer.
	answersWithin = 5 * time.Minute
)

// Asked is a run that has to show that requests reach it.
type Asked struct {
	Run
	Ready string // its path for ready; empty: every answer is a good one
}

// Asked are the runs with a port that are ready, but for those of ioGrid's own programs, which cost nobody.
func (t *Tables) Asked(ctx context.Context) ([]Asked, error) {
	rows, err := t.pool.Query(ctx, `
SELECT r.id, r.provider_id, coalesce(p.spec->>'ready', '') FROM program_runs r JOIN programs p ON p.id = r.program_id
 WHERE r.state = $1 AND r.ended_at IS NULL AND r.provider_id <> '' AND p.port > 0 AND NOT p.ours`, Ready)
	if err != nil {
		return nil, fmt.Errorf("programs: who has to answer: %w", err)
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (a Asked, err error) {
		return a, row.Scan(&a.ID, &a.ProviderID, &a.Ready)
	})
	if err != nil {
		return nil, fmt.Errorf("programs: who has to answer: %w", err)
	}
	return all, nil
}

// Answered takes down that a run gave a good answer.
func (t *Tables) Answered(ctx context.Context, runID string, at time.Time) error {
	_, err := t.pool.Exec(ctx, `
UPDATE program_runs SET answers_from = coalesce(answers_from, $2), answers_to = greatest(answers_to, $2), asked_since = NULL, asked_at = $2,
       silent_secs = silent_secs + CASE WHEN $2 - answers_to > $3::interval THEN ceil(extract(epoch FROM $2 - answers_to))::int ELSE 0 END
 WHERE id = $1 AND ended_at IS NULL`, runID, at, silentFrom)
	if err != nil {
		return fmt.Errorf("programs: an answer of a run: %w", err)
	}
	return nil
}

// Unanswered takes down that a run was asked and gave none. It counts from the first time in a row: when nobody
// has asked for a while, the row begins anew.
func (t *Tables) Unanswered(ctx context.Context, runID string, at time.Time) error {
	_, err := t.pool.Exec(ctx, `
UPDATE program_runs SET asked_since = CASE WHEN asked_at > $2::timestamptz - $3::interval THEN coalesce(asked_since, $2) ELSE $2 END, asked_at = $2
 WHERE id = $1 AND ended_at IS NULL AND (answers_to IS NULL OR answers_to < $2)`, runID, at, 2*AskEvery)
	if err != nil {
		return fmt.Errorf("programs: a run without an answer: %w", err)
	}
	return nil
}

// begins is since when a run is charged, nil while it is not: since it is ready, and with a port since its first
// answer.
func (r *run) begins(p *program) *time.Time {
	if r.ReadyAt == nil || p.Order.Port == 0 || p.Ours {
		return r.ReadyAt
	}
	return r.AnswersFrom
}

// idle is how many seconds from then until at are not charged, because it gave no answer.
func (r *run) idle(p *program, at time.Time) int {
	from := r.begins(p)
	if from == nil || from == r.ReadyAt {
		return 0
	}
	secs := r.SilentSecs
	if since := at.Sub(*r.AnswersTo); since > silentFrom {
		secs += int((since + time.Second - 1) / time.Second)
	}
	return max(min(secs, int(at.Sub(*from)/time.Second)), 0)
}

// counts is the time until at that is charged.
func (r *run) counts(p *program, at time.Time) time.Duration {
	from := r.begins(p)
	if from == nil {
		return 0
	}
	return max(at.Sub(*from)-time.Duration(r.idle(p, at))*time.Second, 0)
}

// paidTo is until when a run is charged, at most until at: until its end, or until its customer has stopped it. The
// queue may hear of that later, when it was away, and its computer runs it until then.
func (r *run) paidTo(p *program, at time.Time) time.Time {
	for _, end := range []*time.Time{r.EndedAt, p.StopAt} {
		if end != nil {
			at = earlier(at, *end)
		}
	}
	return at
}

// shown is until when, at most until seen, it is sure that the time counts. After its last answer it is not yet.
func (r *run) shown(p *program, seen time.Time) time.Time {
	if from := r.begins(p); from != nil && from != r.ReadyAt {
		return earlier(seen, *r.AnswersTo)
	}
	return seen
}

// unheard: it was asked for so long and gave no answer that the copy goes on elsewhere.
func (r *run) unheard(p *program) bool {
	return p.Order.Port > 0 && !p.Ours && r.AskedSince != nil && r.AskedAt != nil && r.AskedAt.Sub(*r.AskedSince) >= answersWithin
}
