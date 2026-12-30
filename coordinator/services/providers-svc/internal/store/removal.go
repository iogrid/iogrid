package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Removed reports whether its owner has removed the machine from his account. That is apart from
// the status: he can remove a machine that ioGrid has stopped, and it stays stopped. The row
// stays too, because what the machine has earned belongs to it.
func (p *Provider) Removed() bool { return !p.RemovedAt.IsZero() }

// removedByOwner stands as the answer to a question that was open when the machine was removed.
const removedByOwner = "the owner has removed the machine"

// remove takes p from its owner's account, and the mark of an administrator with it: whoever adds
// the machine again asks again. It returns the audit entry.
func remove(p *Provider) AuditEvent {
	now := time.Now().UTC().Truncate(time.Microsecond)
	p.RemovedAt, p.IsPrimary, p.BuildTrust, p.PausedAt = now, false, BuildTrust{}, time.Time{}
	p.before = withoutTrust(p.before)
	if p.Check.Open() {
		answerCheck(p, false, removedByOwner, now)
	}
	return AuditEvent{
		ProviderID: p.ID,
		Kind:       "EVENT_KIND_SCHEDULER_TRANSITION",
		OccurredAt: now,
		Metadata:   map[string]string{"transition": "removed", "by": p.OwnerUserID},
	}
}

func (m *memStore) RemoveProvider(ctx context.Context, ownerUserID, id string) error {
	m.mu.Lock()
	p, ok := m.providers[id]
	if !ok || p.OwnerUserID != ownerUserID {
		m.mu.Unlock()
		return ErrNotFound
	}
	if p.Removed() {
		m.mu.Unlock()
		return nil
	}
	wasPrimary := p.IsPrimary
	event := remove(p)
	var next *Provider
	for _, q := range m.providers {
		if wasPrimary && q.OwnerUserID == ownerUserID && !q.Removed() && (next == nil || providerBeatsForOwner(q, next)) {
			next = q
		}
	}
	if next != nil {
		next.IsPrimary = true
	}
	m.mu.Unlock()
	return m.AppendAuditEvent(ctx, event)
}

func (p *pgStore) RemoveProvider(ctx context.Context, ownerUserID, idStr string) error {
	return p.removeProvider(ctx, ownerUserID, idStr, func(_ pgx.Tx, pr *Provider) (bool, error) {
		return pr.Removed(), nil
	}, func(tx pgx.Tx, pr *Provider, wasPrimary bool) error {
		if !wasPrimary {
			return nil
		}
		_, err := tx.Exec(ctx, `
			UPDATE providers SET is_primary = TRUE
			 WHERE id = (SELECT id FROM providers WHERE owner_user_id = $1 AND removed_at IS NULL
			              ORDER BY last_seen_at DESC, registered_at DESC, id LIMIT 1)`, pr.OwnerUserID)
		return err
	})
}

// removeProvider removes a machine of the owner. before says whether there is nothing left to do, and after stores
// what follows for the other machines of the owner.
func (p *pgStore) removeProvider(ctx context.Context, ownerUserID, idStr string,
	before func(tx pgx.Tx, pr *Provider) (done bool, err error), after func(tx pgx.Tx, pr *Provider, wasPrimary bool) error,
) error {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return ErrNotFound
	}
	owner, err := parseUUID("ownerUserID", ownerUserID)
	if err != nil {
		return ErrNotFound
	}
	var event *AuditEvent
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if err := lockOwner(ctx, tx, owner); err != nil {
			return err
		}
		pr, err := lockProvider(ctx, tx, id)
		if err != nil {
			return err
		}
		if pr.OwnerUserID != owner.String() {
			return ErrNotFound
		}
		if done, err := before(tx, pr); done || err != nil {
			return err
		}
		wasPrimary, wasOpen := pr.IsPrimary, pr.Check.Open()
		e := remove(pr)
		if _, err := tx.Exec(ctx, `
			UPDATE providers
			   SET removed_at = $2, is_primary = FALSE, paused_at = NULL,
			       build_trusted_at = NULL, build_trusted_by = NULL, build_trusted_key = NULL
			 WHERE id = $1`, id, pr.RemovedAt); err != nil {
			return err
		}
		if wasOpen {
			if err := saveAnswer(ctx, tx, pr, ownerUserID); err != nil {
				return err
			}
		}
		if err := saveBefore(ctx, tx, pr); err != nil {
			return err
		}
		if err := after(tx, pr, wasPrimary); err != nil {
			return err
		}
		event = &e
		_, err = insertAuditEvent(ctx, tx, event)
		return err
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrAnotherComputer) {
		return err
	}
	if err != nil {
		return fmt.Errorf("remove a machine: %w", err)
	}
	if event != nil {
		p.publishAuditEvent(*event)
	}
	return nil
}

// comeBack is for a machine of p's row that pairs again: whoever has a new code of the owner has
// his yes.
func comeBack(ctx context.Context, tx pgx.Tx, p *Provider) error {
	_, err := tx.Exec(ctx, `UPDATE providers SET removed_at = NULL, is_primary = $2 WHERE id = $1 AND removed_at IS NOT NULL`, p.ID, p.IsPrimary)
	return err
}

// lockProvider reads a row that nobody else changes until tx ends.
func lockProvider(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Provider, error) {
	// Two statements: one that waits for the lock sees the newest row, but the questions of
	// build_checks as they were before it waited.
	if _, err := tx.Exec(ctx, `SELECT FROM providers WHERE id = $1 FOR UPDATE`, id); err != nil {
		return nil, err
	}
	p, err := scanProvider(tx.QueryRow(ctx, `SELECT `+selectProviderCols+` FROM providers WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

// lockOwner lets one change at a time through to what depends on all machines of an owner: their
// names, and which one is the primary.
func lockOwner(ctx context.Context, tx pgx.Tx, owner uuid.UUID) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, owner.String()); err != nil {
		return fmt.Errorf("lock the owner's machines: %w", err)
	}
	return nil
}
