package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// Held reports whether an administrator has stopped the machine by hand: it gets no new work and no
// new connection. A build there goes to its end and an open phone stays until its user closes it; a
// program without an end leaves (workloads-svc, mustLeave). Stopped is harder: that takes its key too,
// so what runs there is lost. The word stands for the machine and not for its entry in an account, so
// its owner cannot end it by removing the machine and adding it again. But a machine is its key: one
// whose owner has deleted that is a new machine, see StoppedPrograms.
func (p *Provider) Held() bool { return !p.HeldAt.IsZero() }

// hold is one word of an administrator about a machine.
type hold struct {
	at     time.Time
	by     string
	reason string
	as     string // the id of the entry on which it was said: the reason is for its owner
}

func heldEvent(p *Provider, on bool, w hold) AuditEvent {
	return AuditEvent{
		ProviderID: p.ID,
		Kind:       "EVENT_KIND_SCHEDULER_TRANSITION",
		OccurredAt: w.at,
		Metadata: map[string]string{
			"transition": "held", "held": strconv.FormatBool(on), "by": w.by, "reason": w.reason,
		},
	}
}

func (m *memStore) Hold(ctx context.Context, id string, on bool, by, reason string) (was bool, err error) {
	m.mu.Lock()
	p, ok := m.providers[id]
	if !ok || len(p.PublicKey) == 0 {
		m.mu.Unlock()
		if ok {
			return false, ErrNotTrustable
		}
		return false, ErrNotFound
	}
	key := string(p.PublicKey)
	before, was := m.held[key]
	w := hold{at: time.Now().UTC(), by: by, reason: reason, as: id}
	event := heldEvent(p, on, w)
	if was {
		w.at = before.at
	}
	if on {
		m.held[key] = w
	} else {
		delete(m.held, key)
	}
	for _, q := range m.providers {
		if string(q.PublicKey) == key {
			q.HeldAt = m.held[key].at
		}
	}
	m.mu.Unlock()
	return was, m.AppendAuditEvent(ctx, event)
}

func (p *pgStore) Hold(ctx context.Context, idStr string, on bool, by, reason string) (was bool, err error) {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return false, ErrNotFound
	}
	var event AuditEvent
	// No hold without its audit entry.
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		it, err := lockProvider(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(it.PublicKey) == 0 {
			return ErrNotTrustable
		}
		w := hold{at: time.Now().UTC().Truncate(time.Microsecond), by: by, reason: reason}
		was, event = it.Held(), heldEvent(it, on, w)
		if on {
			_, err = tx.Exec(ctx, `
				INSERT INTO held_computers (public_key, held_at, held_by, reason, provider_id) VALUES ($1, $2, $3, $4, $5)
				ON CONFLICT (public_key) DO UPDATE SET held_by = EXCLUDED.held_by, reason = EXCLUDED.reason, provider_id = EXCLUDED.provider_id`,
				it.PublicKey, w.at, w.by, w.reason, id)
		} else {
			_, err = tx.Exec(ctx, `DELETE FROM held_computers WHERE public_key = $1`, it.PublicKey)
		}
		if err != nil {
			return err
		}
		_, err = insertAuditEvent(ctx, tx, &event)
		return err
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotTrustable) {
		return false, err
	}
	if err != nil {
		return false, fmt.Errorf("stop a machine or let it work again: %w", err)
	}
	p.publishAuditEvent(event)
	return was, nil
}
