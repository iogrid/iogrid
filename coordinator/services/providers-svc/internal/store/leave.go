package store

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Leaver is what both stores can do for an owner who has deleted the account: every computer is
// given back as if they had pressed it, no code of theirs pairs one any more, and what would say
// who and where they were goes: names, addresses, places, hours, what each computer has said
// about itself for AI, the mark of its hardware, and what they answered to the terms for owners. It returns every computer they ever had. What a computer did and earned stays under its number. It can be repeated.
type Leaver interface {
	EndOwner(ctx context.Context, owner string) (machines []string, err error)
}

func (m *memStore) EndOwner(ctx context.Context, owner string) ([]string, error) {
	m.mu.Lock()
	for token, t := range m.tokens {
		if t.OwnerUserID == owner {
			delete(m.tokens, token)
		}
	}
	delete(m.terms, owner)
	machines := []string{}
	for id, p := range m.providers {
		if p.OwnerUserID == owner {
			machines = append(machines, id)
		}
	}
	m.mu.Unlock()
	for _, id := range machines {
		if err := m.RemoveProvider(ctx, owner, id); err != nil {
			return nil, err
		}
		m.mu.Lock()
		m.providers[id].DisplayName, m.providers[id].NetworkInfo = "", NetworkInfo{}
		m.providers[id].mark, m.providers[id].sameAs = nil, ""
		m.providers[id].twoComputers, m.providers[id].oldKeySeenAt = false, time.Time{}
		m.providers[id].before = slices.Clone(m.providers[id].before)
		for i := range m.providers[id].before {
			m.providers[id].before[i].Key = []byte{}
		}
		delete(m.configs, id)
		delete(m.listeners, id)
		m.ai = slices.DeleteFunc(m.ai, func(c AIComputer) bool { return c.ProviderID == id })
		m.mu.Unlock()
	}
	return machines, nil
}

func (p *pgStore) EndOwner(ctx context.Context, owner string) ([]string, error) {
	id, err := parseUUID("ownerUserID", owner)
	if err != nil {
		return nil, ErrNotFound
	}
	// The lock is the one that pairing takes: whoever pairs at this moment is done, or finds no code.
	machines := []string{}
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if err := lockOwner(ctx, tx, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pairing_tokens WHERE owner_user_id = $1`, id); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id::text FROM providers WHERE owner_user_id = $1 ORDER BY id`, id)
		if err != nil {
			return err
		}
		machines, err = pgx.AppendRows(machines, rows, pgx.RowTo[string])
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("the computers of an owner: %w", err)
	}
	for _, machine := range machines {
		if err := p.RemoveProvider(ctx, owner, machine); err != nil {
			return nil, err
		}
	}
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			UPDATE providers SET display_name = '', public_ip = NULL, asn = NULL, isp = NULL, throughput_mbps = NULL, latency_ms = NULL,
			                     region_slug = NULL, region_name = NULL, country_code = NULL,
			                     computer_mark = NULL, maybe_same_as = NULL, two_computers = FALSE, old_key_seen_at = NULL
			 WHERE owner_user_id = $1 AND removed_at IS NOT NULL`, id); err != nil {
			return err
		}
		// Until when what it had earned was good to be paid stays, like what it earned.
		if _, err := tx.Exec(ctx, `
			UPDATE programs_before SET public_key = ''
			 WHERE provider_id IN (SELECT id FROM providers WHERE owner_user_id = $1 AND removed_at IS NOT NULL)`, id); err != nil {
			return err
		}
		for _, table := range []string{"provider_addresses", "scheduling_configs", "ai_computers", "ai_listeners", "proofs", "room_challenges", "rooms"} {
			if _, err := tx.Exec(ctx, `
				DELETE FROM `+table+`
				 WHERE provider_id IN (SELECT id FROM providers WHERE owner_user_id = $1 AND removed_at IS NOT NULL)`, id); err != nil {
				return err
			}
		}
		// Last: a question for the check of a Mac, which is a yes too, is over once the computers are given back.
		_, err := tx.Exec(ctx, `DELETE FROM owner_terms WHERE owner_user_id = $1`, id)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("forget where an owner was: %w", err)
	}
	return machines, nil
}

var _, _ Leaver = (*memStore)(nil), (*pgStore)(nil)
