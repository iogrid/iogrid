package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ErrNotTrustable is returned for a provider that has no key, is suspended, or was
// deactivated or removed.
var ErrNotTrustable = errors.New("store: a provider that cannot connect cannot be trusted")

// ErrPairedAway is returned for a machine that was paired with another account after its owner
// had paired it. Who has the machine can sign for each entry with its key, so a yes for the old
// entry would be one for somebody whom nobody has checked.
var ErrPairedAway = errors.New("store: the machine was paired with another account since")

// ErrLookAgain is returned for a yes when the machine was set up again and the yes does not name the program that is
// there since then: whoever gives it may have looked at the one before.
var ErrLookAgain = errors.New("store: the machine was set up again since somebody looked at it")

// byPairing stands in an audit entry where else the administrator stands: the machine was paired
// with another account.
const byPairing = "pairing"

// BuildTrust is an administrator's mark that a Mac may get builds with private
// code or secrets. The zero value: there is none.
type BuildTrust struct {
	At  time.Time
	By  string // user id
	Key []byte // the public key of the Mac at that moment
}

// Trusted reports whether the mark holds now: for the machine that it was given
// to, and while that one may connect at all.
func (p *Provider) Trusted() bool {
	return !p.BuildTrust.At.IsZero() && p.canConnect() && bytes.Equal(p.BuildTrust.Key, p.PublicKey)
}

// lookedAt reports whether at names the program that is there now. Under the id of a machine that was set up again
// there was another one, so a yes has to name this one: with SetUpAt, or with the time of a question that its owner has
// asked since then. Both are times that we have said, so no clock of anybody else decides.
func (p *Provider) lookedAt(at time.Time) bool {
	return p.SetUpAt.IsZero() || at.Equal(p.SetUpAt) || at.Equal(p.Check.AskedAt) && at.After(p.SetUpAt)
}

func (p *Provider) canConnect() bool {
	return len(p.PublicKey) > 0 && !p.Stopped() && !p.Removed()
}

// Stopped reports whether ioGrid has stopped the machine. Its owner cannot undo that, also not by
// removing the machine and adding it again.
func (p *Provider) Stopped() bool {
	return p.Status == StatusSuspended || p.Status == StatusDeactivated
}

// earns decides Earns. words are the audit entries of p's mark, the newest first.
func earns(p *Provider, words []AuditEvent) bool {
	if p.Stopped() {
		return false
	}
	left := p.Removed()
	for _, w := range words {
		if w.Metadata["by"] != byPairing {
			return p.Trusted() || left && w.Metadata["trusted"] == "true"
		}
		left = true
	}
	return p.Trusted()
}

func (m *memStore) Earns(_ context.Context, p *Provider) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return earns(p, m.wordsOf(p.ID)), nil
}

// wordsOf are the audit entries of a mark. The caller holds the lock.
func (m *memStore) wordsOf(id string) (words []AuditEvent) {
	for _, e := range slices.Backward(m.audits) {
		if e.ProviderID == id && e.Metadata["transition"] == "build_trust" {
			words = append(words, e)
		}
	}
	return words
}

func (p *pgStore) Earns(ctx context.Context, q *Provider) (bool, error) {
	id, err := parseUUID("id", q.ID)
	if err != nil {
		return false, ErrNotFound
	}
	return earnsNow(ctx, p.pool, id, q)
}

// earnsNow is that, also within a transaction.
func earnsNow(ctx context.Context, db interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}, id uuid.UUID, q *Provider) (bool, error) {
	// Nothing but the newest word of an administrator counts, and whether a pairing came after it.
	rows, err := db.Query(ctx, `
		(SELECT occurred_at, metadata FROM audit_events
		  WHERE provider_id = $1 AND metadata->>'transition' = 'build_trust' AND metadata->>'by' <> $2
		  ORDER BY occurred_at DESC, id DESC LIMIT 1)
		UNION ALL
		(SELECT occurred_at, metadata FROM audit_events
		  WHERE provider_id = $1 AND metadata->>'transition' = 'build_trust' AND metadata->>'by' = $2
		  ORDER BY occurred_at DESC, id DESC LIMIT 1)
		ORDER BY occurred_at DESC`, id, byPairing)
	if err != nil {
		return false, fmt.Errorf("read who trusted the machine: %w", err)
	}
	words, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (AuditEvent, error) {
		var e AuditEvent
		err := row.Scan(&e.OccurredAt, &e.Metadata)
		return e, err
	})
	if err != nil {
		return false, fmt.Errorf("read who trusted the machine: %w", err)
	}
	return earns(q, words), nil
}

// markTrust changes the mark on p and returns the audit entry for that.
func markTrust(p *Provider, trusted bool, by, reason string) (AuditEvent, error) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	if trusted && !p.canConnect() {
		return AuditEvent{}, ErrNotTrustable
	}
	p.BuildTrust = BuildTrust{}
	switch {
	case trusted:
		p.BuildTrust = BuildTrust{At: now, By: by, Key: p.PublicKey}
	case by != bySetUp && by != byPairing: // a no of ioGrid is one to all that came from this entry
		p.before = withoutTrust(p.before)
		for i := range p.before {
			p.before[i].Earned = false
		}
	}
	answerCheck(p, trusted, reason, now)
	return AuditEvent{
		ProviderID: p.ID,
		Kind:       "EVENT_KIND_SCHEDULER_TRANSITION",
		OccurredAt: now,
		Metadata: map[string]string{
			"transition": "build_trust", "trusted": strconv.FormatBool(trusted), "by": by, "reason": reason,
		},
	}, nil
}

func (m *memStore) SetBuildTrust(ctx context.Context, id string, trusted bool, by, reason string, lookedAt time.Time) (*Provider, error) {
	m.mu.Lock()
	p, ok := m.providers[id]
	if !ok {
		m.mu.Unlock()
		return nil, ErrNotFound
	}
	if trusted && p.canConnect() && m.pairedElsewhere(p) {
		m.mu.Unlock()
		return nil, ErrPairedAway
	}
	if trusted && p.canConnect() && !p.lookedAt(lookedAt) {
		m.mu.Unlock()
		return nil, ErrLookAgain
	}
	event, err := markTrust(p, trusted, by, reason)
	out := *p
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &out, m.AppendAuditEvent(ctx, event)
}

func (p *pgStore) SetBuildTrust(ctx context.Context, idStr string, trusted bool, by, reason string, lookedAt time.Time) (*Provider, error) {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return nil, ErrNotFound
	}
	var out *Provider
	var event AuditEvent
	// No mark without its audit entry.
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		var err error
		if out, err = lockProvider(ctx, tx, id); err != nil {
			return err
		}
		if trusted && out.canConnect() {
			if elsewhere, err := pairedElsewhere(ctx, tx, out); err != nil {
				return err
			} else if elsewhere {
				return ErrPairedAway
			}
			if !out.lookedAt(lookedAt) {
				return ErrLookAgain
			}
		}
		before := out.Check
		if event, err = markTrust(out, trusted, by, reason); err != nil {
			return err
		}
		t := out.BuildTrust
		if _, err := tx.Exec(ctx, `
			UPDATE providers SET build_trusted_at = $2, build_trusted_by = $3, build_trusted_key = $4 WHERE id = $1`,
			id, nullTime(t.At), nullUUID(t.By), t.Key); err != nil {
			return err
		}
		if out.Check != before {
			if err := saveAnswer(ctx, tx, out, by); err != nil {
				return err
			}
		}
		if !trusted {
			if err := saveBefore(ctx, tx, out); err != nil {
				return err
			}
		}
		_, err = insertAuditEvent(ctx, tx, &event)
		return err
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotTrustable) || errors.Is(err, ErrPairedAway) || errors.Is(err, ErrLookAgain) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("set build trust: %w", err)
	}
	p.publishAuditEvent(event)
	return out, nil
}

// endOthersTrust takes the mark from every row that another owner has of the machine
// which p pairs now, and answers a question that waits there. Who has the key of a machine
// can sign for each row with that key, so the new owner could ask for builds as the old,
// trusted one. It returns what is to be published once tx is committed.
func endOthersTrust(ctx context.Context, tx pgx.Tx, p *Provider) ([]AuditEvent, error) {
	// All of them, not only the trusted ones: a yes that is given at this moment holds the lock
	// of its row, and one that comes later waits for ours and then sees this pairing.
	rows, err := tx.Query(ctx, `
		SELECT id FROM providers WHERE public_key = $1 AND owner_user_id <> $2 ORDER BY id FOR UPDATE`, p.PublicKey, p.OwnerUserID)
	if err != nil {
		return nil, fmt.Errorf("end the trust of the previous owner: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, fmt.Errorf("end the trust of the previous owner: %w", err)
	}
	var events []AuditEvent
	for _, id := range ids {
		q, err := lockProvider(ctx, tx, id)
		if err != nil {
			return nil, fmt.Errorf("end the trust of the previous owner: %w", err)
		}
		if q.BuildTrust.At.IsZero() && !q.Check.Open() {
			continue
		}
		before := q.Check
		event := pairedAway(q)
		if _, err := tx.Exec(ctx, `
			UPDATE providers SET build_trusted_at = NULL, build_trusted_by = NULL, build_trusted_key = NULL WHERE id = $1`, id); err != nil {
			return nil, fmt.Errorf("end the trust of the previous owner: %w", err)
		}
		if q.Check != before {
			if err := saveAnswer(ctx, tx, q, ""); err != nil {
				return nil, fmt.Errorf("answer the previous owner: %w", err)
			}
		}
		if _, err := insertAuditEvent(ctx, tx, &event); err != nil {
			return nil, fmt.Errorf("audit the end of the trust: %w", err)
		}
		events = append(events, event)
	}
	return events, nil
}

// pairedElsewhere reports whether the last pairing of p's machine was with another account.
func pairedElsewhere(ctx context.Context, tx pgx.Tx, p *Provider) (elsewhere bool, err error) {
	err = tx.QueryRow(ctx, `
		SELECT COALESCE((SELECT o.owner_user_id <> $2
		                   FROM pairing_tokens t JOIN providers o ON o.id = t.consumed_by
		                  WHERE o.public_key = $1
		                  ORDER BY t.consumed_at DESC LIMIT 1), FALSE)`, p.PublicKey, p.OwnerUserID).Scan(&elsewhere)
	if err != nil {
		return false, fmt.Errorf("who paired the machine last: %w", err)
	}
	return elsewhere, nil
}

// pairedElsewhere is the same here. The caller holds the lock.
func (m *memStore) pairedElsewhere(p *Provider) bool {
	var last time.Time
	owner := p.OwnerUserID
	for _, t := range m.tokens {
		q := m.providers[t.ConsumedBy]
		if q != nil && t.ConsumedAt != nil && t.ConsumedAt.After(last) && bytes.Equal(q.PublicKey, p.PublicKey) {
			last, owner = *t.ConsumedAt, q.OwnerUserID
		}
	}
	return owner != p.OwnerUserID
}

// pairedAway takes the mark from q, whose machine has another owner now.
func pairedAway(q *Provider) AuditEvent {
	event, _ := markTrust(q, false, byPairing, "the machine was paired with another account")
	return event
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}
