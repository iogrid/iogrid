package programs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// What becomes of programs when an account is deleted (docs/adr/0016). A run is an order in the queue and a
// hold in the ledger, and this service leads them. So it ends them itself, before workloads-svc empties its
// orders: a run that only the queue has ended would look for another computer.

const (
	// endWait is how long one call waits for the end of the runs, less than the time of its request. Then
	// whoever has called calls again, and meanwhile the usual rounds go on with them.
	endWait = 40 * time.Second
	endLook = 200 * time.Millisecond
	// ordererGone is what the others in a team read.
	ordererGone = "Whoever ordered it has deleted the account."
)

// EndWorkspace ends the programs of a workspace whose owner deletes the account, and forgets them: what was
// ordered, the settings, the logs and who has ordered it. Before that each run is over and its hold is closed:
// the owner of the computer has the share of what ran, and the rest has gone back. What was paid stays with
// billing-svc. The workspace has to be closed before, so that no order comes after this (insert). It may be
// called again, and has to be after an error.
func (s *Service) EndWorkspace(ctx context.Context, workspaceID string) error {
	if err := s.endAll(ctx, "", `p.workspace_id = $1`, workspaceID); err != nil {
		return err
	}
	return s.tables.EndWorkspace(ctx, workspaceID)
}

// orderedBy is a person, whose id a key in the settings may have in capitals. What ioGrid runs for its customers, as
// the models of AI, costs no workspace anything and is not that of whoever has ordered it: it ends with its
// workspace, or when somebody stops it.
const orderedBy = `lower(p.user_id) = lower($1) AND NOT p.ours`

// EndPerson ends what a person has ordered in the workspaces of others, which would go on paying for it. It
// stays in their list as every other program that is over, and says why it has ended.
func (s *Service) EndPerson(ctx context.Context, person string) error {
	return s.endAll(ctx, ordererGone, orderedBy, person)
}

// endAll stops the programs that where names and returns when all of their runs are settled.
func (s *Service) endAll(ctx context.Context, why, where, id string) error {
	ctx, cancel := context.WithTimeout(ctx, endWait)
	defer cancel()
	if _, err := s.halt(ctx, why, where, id); err != nil {
		return err
	}
	theirs := `FROM program_runs r JOIN programs p ON p.id = r.program_id WHERE NOT r.settled AND ` + where
	for {
		s.pass(ctx, `id IN (SELECT r.id `+theirs+`)`, id)
		var left int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) `+theirs, id).Scan(&left); err != nil {
			return fmt.Errorf("programs: what still runs: %w", err)
		}
		if left == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("programs: %d runs are not over yet, or not charged: %w", left, ctx.Err())
		case <-time.After(endLook):
		}
	}
}

// halt stops the programs that where names (p is the program) and that are not stopped or over yet, and says
// how many. why is what is read about them afterwards, "" for the usual words.
func (s *Service) halt(ctx context.Context, why, where string, args ...any) (n int, err error) {
	at, reason := len(args)+1, len(args)+2
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Always in the same order: two may stop some of the same.
		rows, err := tx.Query(ctx, fmt.Sprintf(`
UPDATE programs SET stop_at = $%d, stop_why = $%d, state = 'stopping', reason = '' WHERE id IN (
    SELECT p.id FROM programs p WHERE p.stop_at IS NULL AND p.ended_at IS NULL AND %s ORDER BY p.id FOR UPDATE) RETURNING id`, at, reason, where),
			append(args, s.now(), why)...)
		if err != nil {
			return err
		}
		ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if n = len(ids); err != nil || n == 0 {
			return err
		}
		// No new requests from here on. What it costs goes on until it has ended.
		_, err = tx.Exec(ctx, `UPDATE program_runs SET poked = true, state = 'stopping', reason = '' WHERE program_id = ANY ($1) AND ended_at IS NULL`, ids)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("programs: stop: %w", err)
	}
	return n, nil
}

// errNotOver: only a Service can end a run and pay for it.
var errNotOver = errors.New("programs: some are not over, or not charged. Programs have to be switched on for that")

// EndPerson is that of a Service for where programs are off. What is over stays in the list of the others, so it
// forgets nothing: it returns an error while a run is not over or not charged, or the account would go and
// leave them with it.
func (t *Tables) EndPerson(ctx context.Context, person string) error {
	var left bool
	if err := t.pool.QueryRow(ctx, `
SELECT EXISTS (SELECT FROM programs p WHERE `+orderedBy+` AND (p.ended_at IS NULL
    OR EXISTS (SELECT FROM program_runs r WHERE r.program_id = p.id AND NOT r.settled)))`, person).Scan(&left); err != nil {
		return fmt.Errorf("programs: what is left of a person: %w", err)
	}
	if left {
		return errNotOver
	}
	return nil
}

// EndWorkspace is that of a Service for where programs are off, and its last step where they are on: it
// forgets what is over.
func (t *Tables) EndWorkspace(ctx context.Context, workspaceID string) error {
	if _, err := t.pool.Exec(ctx, `
DELETE FROM programs p WHERE p.workspace_id = $1 AND p.ended_at IS NOT NULL
   AND NOT EXISTS (SELECT FROM program_runs r WHERE r.program_id = p.id AND NOT r.settled)`, workspaceID); err != nil {
		return fmt.Errorf("programs: forget those of a workspace: %w", err)
	}
	var left bool
	if err := t.pool.QueryRow(ctx, `SELECT EXISTS (SELECT FROM programs WHERE workspace_id = $1)`, workspaceID).Scan(&left); err != nil {
		return fmt.Errorf("programs: what is left of a workspace: %w", err)
	}
	if left {
		return errNotOver
	}
	return nil
}
