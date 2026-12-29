package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// AIReport is what a computer that runs ioGrid's own programs for AI natively says about itself
// (docs/adr/0019). It says it once with each version of iogridd, and again when something changes.
type AIReport struct {
	Version string `json:"version"`
	// Chip is its name, like "Apple M1", and MacOS the version of the system.
	Chip  string `json:"chip"`
	MacOS string `json:"macos"`
	// Cores of the processor, FastCores of them the fast ones, and GraphicsCores of the graphics chip.
	Cores         int `json:"cores"`
	FastCores     int `json:"fast_cores"`
	GraphicsCores int `json:"graphics_cores"`
	MemoryMiB     int `json:"memory_mib"`
	// GraphicsMiB is what the system lets the graphics chip use of it; 0: the programs did not say.
	GraphicsMiB int `json:"graphics_mib"`
	// Models that it has and has room for.
	Models []string `json:"models"`
	// Missing says in the words for the owner what keeps it from more.
	Missing  []string     `json:"missing"`
	Measured []AIMeasured `json:"measured"`
}

// AIMeasured is what the computer needed for five calls to one model, one after the other.
type AIMeasured struct {
	Model string `json:"model"`
	// Kind: transcription, speech or chat.
	Kind string `json:"kind"`
	// Neural: with the Neural Engine, and not on the graphics chip alone.
	Neural   bool `json:"neural"`
	LoadedMS int  `json:"loaded_ms"`
	MiddleMS int  `json:"middle_ms"`
	SlowMS   int  `json:"slowest_ms"`
	FirstMS  int  `json:"first_ms"`
	// Work: milliseconds of sound that one call wrote down or spoke, or tokens that it answered.
	Work int `json:"work"`
	// One call more, with a longer sound of LongWork milliseconds, took LongMS.
	LongMS   int `json:"long_ms,omitempty"`
	LongWork int `json:"long_work,omitempty"`
	// LongestSoundS is how long a sound may be that this computer takes, in seconds; it follows from both.
	LongestSoundS int `json:"longest_sound_s,omitempty"`
	// WrongPercent of the words in our own sound; nil for a model that writes nothing down.
	WrongPercent *int `json:"wrong_percent,omitempty"`
	// Why it could not be measured; the numbers are then 0.
	Why string `json:"why,omitempty"`
}

// AIComputer is a report with its computer.
type AIComputer struct {
	ProviderID string    `json:"provider_id"`
	Name       string    `json:"name"`
	SaidAt     time.Time `json:"said_at"`
	AIReport
}

// keptReports of one computer, the newest ones: a changed program can name a new version each time.
const keptReports = 10

func (m *memStore) AISays(_ context.Context, id string, r AIReport) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.providers[id]
	if !ok {
		return ErrNotFound
	}
	m.ai = slices.DeleteFunc(m.ai, func(c AIComputer) bool { return c.ProviderID == id && c.Version == r.Version })
	m.ai = append(m.ai, AIComputer{ProviderID: id, Name: p.DisplayName, SaidAt: time.Now().UTC(), AIReport: r})
	n := 0
	for i := len(m.ai) - 1; i >= 0; i-- {
		if m.ai[i].ProviderID != id {
			continue
		}
		if n++; n > keptReports {
			m.ai = slices.Delete(m.ai, i, i+1)
		}
	}
	return nil
}

func (m *memStore) AIComputers(context.Context) ([]AIComputer, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := slices.DeleteFunc(slices.Clone(m.ai), func(c AIComputer) bool { return m.providers[c.ProviderID].Removed() })
	slices.SortStableFunc(out, func(a, b AIComputer) int {
		return cmp.Or(cmp.Compare(a.ProviderID, b.ProviderID), b.SaidAt.Compare(a.SaidAt))
	})
	return out, nil
}

func (m *memStore) SetAIListeners(_ context.Context, id string, models []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.providers[id]; !ok && id != "" {
		return ErrNotFound
	}
	if m.listeners == nil {
		m.listeners = map[string][]string{}
	}
	if m.listeners[id] = slices.Clone(models); len(models) == 0 {
		delete(m.listeners, id)
	}
	return nil
}

func (m *memStore) AIListeners(_ context.Context, id string) ([]string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if own, ok := m.listeners[id]; ok {
		return slices.Clone(own), nil
	}
	return slices.Clone(m.listeners[""]), nil
}

func (p *pgStore) SetAIListeners(ctx context.Context, idStr string, models []string) error {
	var id *uuid.UUID // of all
	if idStr != "" {
		one, err := parseUUID("id", idStr)
		if err != nil {
			return ErrNotFound
		}
		id = &one
	}
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM ai_listeners WHERE provider_id IS NOT DISTINCT FROM $1`, id); err != nil {
			return fmt.Errorf("take back which models a computer shall have: %w", err)
		}
		if len(models) == 0 {
			return nil
		}
		done, err := tx.Exec(ctx, `
			INSERT INTO ai_listeners (provider_id, models)
			SELECT $1::uuid, $2::text[] WHERE $1::uuid IS NULL OR EXISTS (SELECT 1 FROM providers WHERE id = $1::uuid)`, id, models)
		if err != nil {
			return fmt.Errorf("keep which models a computer shall have: %w", err)
		}
		if done.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
}

func (p *pgStore) AIListeners(ctx context.Context, idStr string) (models []string, err error) {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return nil, ErrNotFound
	}
	err = p.pool.QueryRow(ctx, `
		SELECT models FROM ai_listeners WHERE provider_id = $1 OR provider_id IS NULL
		 ORDER BY provider_id NULLS LAST, said_at DESC LIMIT 1`, id).Scan(&models)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read which models a computer shall have: %w", err)
	}
	return models, nil
}

func (p *pgStore) AISays(ctx context.Context, idStr string, r AIReport) error {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return ErrNotFound
	}
	report, err := json.Marshal(r)
	if err != nil {
		return err
	}
	done, err := p.pool.Exec(ctx, `
		INSERT INTO ai_computers (provider_id, version, said_at, report)
		SELECT id, $2, NOW(), $3 FROM providers WHERE id = $1
		ON CONFLICT (provider_id, version) DO UPDATE SET said_at = EXCLUDED.said_at, report = EXCLUDED.report`,
		id, r.Version, report)
	if err != nil {
		return fmt.Errorf("keep what a computer says about AI: %w", err)
	}
	if done.RowsAffected() == 0 {
		return ErrNotFound
	}
	if _, err = p.pool.Exec(ctx, `
		DELETE FROM ai_computers WHERE provider_id = $1 AND version IN (
			SELECT version FROM ai_computers WHERE provider_id = $1 ORDER BY said_at DESC, version DESC OFFSET $2)`,
		id, keptReports); err != nil {
		return fmt.Errorf("forget what a computer has said long ago: %w", err)
	}
	return nil
}

func (p *pgStore) AIComputers(ctx context.Context) ([]AIComputer, error) {
	rows, err := p.pool.Query(ctx, `
		SELECT p.id::text, p.display_name, a.said_at, a.report
		  FROM ai_computers a JOIN providers p ON p.id = a.provider_id
		 WHERE p.removed_at IS NULL ORDER BY p.id::text, a.said_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("read what the computers say about AI: %w", err)
	}
	defer rows.Close()
	var out []AIComputer
	for rows.Next() {
		var c AIComputer
		if err := rows.Scan(&c.ProviderID, &c.Name, &c.SaidAt, &c.AIReport); err != nil {
			return nil, fmt.Errorf("read what a computer says about AI: %w", err)
		}
		c.SaidAt = c.SaidAt.UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}
