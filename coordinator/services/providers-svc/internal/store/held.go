package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
)

// Held reports whether an administrator has stopped the machine by hand: it gets no new work and no
// new connection. A build there goes to its end and an open phone stays until its user closes it; a
// program without an end leaves (workloads-svc, mustLeave). Stopped is harder: that takes its key too,
// so what runs there is lost. The word stands for the machine and not for its entry in an account, so
// its owner cannot end it by removing the machine and adding it again, nor by setting it up again: see
// heldBefore. Without a mark of its hardware a machine is its key: one whose owner has deleted that is
// a new machine, see StoppedPrograms.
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

// heldBefore finds the entry whose hold goes along with p: a computer that comes with a new key is still the same one
// when its owner has a held entry with its mark. It counts whether p goes on with that entry or gets one of its own. was
// is the entry with which p goes on, nil if there is none.
func heldBefore(p, was *Provider, owned []*Provider) (it *Provider) {
	if len(p.mark) == 0 || was != nil && bytes.Equal(was.PublicKey, p.PublicKey) {
		return nil
	}
	for _, q := range owned {
		if q.Held() && bytes.Equal(q.mark, p.mark) && (it == nil || q.HeldAt.Before(it.HeldAt)) {
			it = q
		}
	}
	return it
}

// holdToo gives the hold of from to the key of p as well, and returns the audit entry of p. The old key keeps it, so
// nobody gets rid of it by going back to that one. A reason that was for this owner stays for this owner.
func (m *memStore) holdToo(p, from *Provider) []AuditEvent {
	key := string(p.PublicKey)
	if _, held := m.held[key]; held {
		return nil
	}
	w := m.held[string(from.PublicKey)]
	if w.as == from.ID {
		w.as = p.ID // the same owner: the reason is for him, too
	}
	m.held[key], p.HeldAt = w, w.at
	m.readHeld()
	w.at = time.Now().UTC()
	return []AuditEvent{heldEvent(p, true, w)}
}

func holdToo(ctx context.Context, tx pgx.Tx, p, from *Provider) ([]AuditEvent, error) {
	var w hold
	err := tx.QueryRow(ctx, `
		INSERT INTO held_computers (public_key, held_at, held_by, reason, provider_id)
		SELECT $1, held_at, held_by, reason, CASE WHEN provider_id = $3::text::uuid THEN $4::text::uuid ELSE provider_id END
		  FROM held_computers WHERE public_key = $2
		ON CONFLICT (public_key) DO NOTHING
		RETURNING held_at, held_by::text, reason`, p.PublicKey, from.PublicKey, from.ID, p.ID).Scan(&w.at, &w.by, &w.reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("keep a machine stopped that has a new key: %w", err)
	}
	p.HeldAt, w.at = w.at.UTC(), time.Now().UTC().Truncate(time.Microsecond)
	event := heldEvent(p, true, w)
	if _, err := insertAuditEvent(ctx, tx, &event); err != nil {
		return nil, fmt.Errorf("audit that a machine stays stopped: %w", err)
	}
	return []AuditEvent{event}, nil
}

// readHeld brings the entries up to date with m.held. The caller holds the lock.
func (m *memStore) readHeld() {
	for _, q := range m.providers {
		q.HeldAt = m.held[string(q.PublicKey)].at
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
		for _, b := range p.before { // the keys that it had, where they are nobody's now
			if !slices.ContainsFunc(slices.Collect(maps.Values(m.providers)), func(q *Provider) bool { return bytes.Equal(q.PublicKey, b.Key) }) {
				delete(m.held, string(b.Key))
			}
		}
	}
	m.readHeld()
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
			// With the keys that it had before it was set up again, where they are nobody's now.
			_, err = tx.Exec(ctx, `
				DELETE FROM held_computers h
				 WHERE h.public_key = $1
				    OR h.public_key IN (SELECT b.public_key FROM programs_before b WHERE b.provider_id = $2)
				       AND NOT EXISTS (SELECT 1 FROM providers q WHERE q.public_key = h.public_key)`, it.PublicKey, id)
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
