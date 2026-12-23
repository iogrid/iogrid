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

// ErrNotTrustable is returned for a provider that has no key, is suspended or was
// deactivated.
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
	return len(p.PublicKey) > 0 && p.Status != StatusSuspended && p.Status != StatusDeactivated
}

// markTrust changes the mark on p and returns the audit entry for that.
func markTrust(p *Provider, trusted bool, by, reason string) (AuditEvent, error) {
	now := time.Now().UTC()
	if trusted && !p.canConnect() {
		return AuditEvent{}, ErrNotTrustable
	}
	p.BuildTrust = BuildTrust{}
	if trusted {
		p.BuildTrust = BuildTrust{At: now, By: by, Key: p.PublicKey}
	}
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
		out, err = scanProvider(tx.QueryRow(ctx, `SELECT `+selectProviderCols+` FROM providers WHERE id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if event, err = markTrust(out, trusted, by, reason); err != nil {
			return err
		}
		t := out.BuildTrust
		if _, err := tx.Exec(ctx, `
			UPDATE providers SET build_trusted_at = $2, build_trusted_by = $3, build_trusted_key = $4 WHERE id = $1`,
			id, nullTime(t.At), nullUUID(t.By), t.Key); err != nil {
			return err
		}
		return insertAuditEvent(ctx, tx, &event)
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

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}
