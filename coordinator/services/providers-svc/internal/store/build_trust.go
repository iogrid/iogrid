package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrNotTrustable is returned for a provider that has no key, is suspended, or was
// deactivated or removed.
var ErrNotTrustable = errors.New("store: a provider that cannot connect cannot be trusted")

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

func (p *Provider) canConnect() bool {
	return len(p.PublicKey) > 0 && !p.Stopped() && !p.Removed()
}

// Stopped reports whether ioGrid has stopped the machine. Its owner cannot undo that, also not by
// removing the machine and adding it again.
func (p *Provider) Stopped() bool {
	return p.Status == StatusSuspended || p.Status == StatusDeactivated
}

// markTrust changes the mark on p and returns the audit entry for that.
func markTrust(p *Provider, trusted bool, by, reason string) (AuditEvent, error) {
	now := time.Now().UTC().Truncate(time.Microsecond)
	if trusted && !p.canConnect() {
		return AuditEvent{}, ErrNotTrustable
	}
	p.BuildTrust = BuildTrust{}
	if trusted {
		p.BuildTrust = BuildTrust{At: now, By: by, Key: p.PublicKey}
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

func (m *memStore) SetBuildTrust(ctx context.Context, id string, trusted bool, by, reason string) (*Provider, error) {
	m.mu.Lock()
	p, ok := m.providers[id]
	if !ok {
		m.mu.Unlock()
		return nil, ErrNotFound
	}
	event, err := markTrust(p, trusted, by, reason)
	out := *p
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return &out, m.AppendAuditEvent(ctx, event)
}

func (p *pgStore) SetBuildTrust(ctx context.Context, idStr string, trusted bool, by, reason string) (*Provider, error) {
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
		_, err = insertAuditEvent(ctx, tx, &event)
		return err
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotTrustable) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("set build trust: %w", err)
	}
	p.publishAuditEvent(event)
	return out, nil
}

// endOthersTrust takes the mark from every row that another owner has of the machine
// which p pairs now. Who has the key of a machine can sign for each row with that key, so
// the new owner could ask for builds as the old, trusted one. It returns what is to be
// published once tx is committed.
func endOthersTrust(ctx context.Context, tx pgx.Tx, p *Provider) ([]AuditEvent, error) {
	rows, err := tx.Query(ctx, `
		UPDATE providers
		   SET build_trusted_at = NULL, build_trusted_by = NULL, build_trusted_key = NULL
		 WHERE public_key = $1 AND owner_user_id <> $2 AND build_trusted_at IS NOT NULL
		RETURNING id::text`, p.PublicKey, p.OwnerUserID)
	if err != nil {
		return nil, fmt.Errorf("end the trust of the previous owner: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("end the trust of the previous owner: %w", err)
	}
	events := make([]AuditEvent, len(ids))
	for i, id := range ids {
		events[i] = pairedAway(&Provider{ID: id})
		if _, err := insertAuditEvent(ctx, tx, &events[i]); err != nil {
			return nil, fmt.Errorf("audit the end of the trust: %w", err)
		}
	}
	return events, nil
}

// pairedAway takes the mark from q, whose machine has another owner now.
func pairedAway(q *Provider) AuditEvent {
	event, _ := markTrust(q, false, "pairing", "the machine was paired with another account")
	return event
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}
