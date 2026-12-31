package store

import (
	"context"
	"fmt"
	"time"
)

// Paused reports whether its owner has paused the machine on the website. It is told so with the
// next answer to its heartbeat, and gets nothing new until he takes this back. A pause that he has
// made at the machine itself is another one: nobody can end it from here. Neither one changes the
// status, so a machine that ioGrid has stopped stays stopped.
func (p *Provider) Paused() bool { return !p.PausedAt.IsZero() }

// Rests reports whether the machine gets no new connection, whoever has said so: its owner on the
// website or at the machine itself, or an administrator. What is open there goes to its end, but a phone
// moves to another machine when it was the owner.
func (p *Provider) Rests() bool { return p.Paused() || p.SaysPaused || p.Held() }

// Hears is what a machine is told with the answer to its heartbeat.
type Hears struct {
	Paused  bool // it takes nothing new: Provider.Paused or Provider.Held
	ByOwner bool // Provider.Paused: he wants it back, so its phones move
}

func (m *memStore) SetPaused(_ context.Context, id, owner string, on bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.providers[id]
	if !ok || p.OwnerUserID != owner || p.Removed() {
		return ErrNotFound
	}
	switch {
	case !on:
		p.PausedAt = time.Time{}
	case !p.Paused():
		p.PausedAt = time.Now().UTC()
	}
	return nil
}

func (p *pgStore) SetPaused(ctx context.Context, idStr, ownerStr string, on bool) error {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return ErrNotFound
	}
	owner, err := parseUUID("owner", ownerStr)
	if err != nil {
		return ErrNotFound
	}
	done, err := p.pool.Exec(ctx, `
		UPDATE providers SET paused_at = CASE WHEN $3 THEN COALESCE(paused_at, NOW()) END
		 WHERE id = $1 AND owner_user_id = $2 AND removed_at IS NULL`, id, owner, on)
	if err != nil {
		return fmt.Errorf("pause a machine: %w", err)
	}
	if done.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
