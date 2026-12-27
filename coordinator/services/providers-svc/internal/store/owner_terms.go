package store

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// TermsForPrograms is the first version of the terms for owners that names programs of others and our own
// models for AI, which run without a virtual machine and also while somebody works at the computer. The text is
// web/src/content/owner-terms.ts. Nothing of that kind goes to a computer whose owner has not said yes to it.
const TermsForPrograms = "2026-12-28"

// OwnerTerms is what an owner has answered to the terms for owners. The versions are dates, so they compare as
// texts. "" is none.
type OwnerTerms struct {
	Accepted string `json:"accepted"` // the newest version with a yes
	Answered string `json:"answered"` // the newest version with an answer, yes or no
}

// ForPrograms reports whether the computers of this owner may run programs and AI, as far as these answers go.
func (t OwnerTerms) ForPrograms() bool { return t.Accepted >= TermsForPrograms }

// add takes the last answer to one version.
func (t *OwnerTerms) add(version string, yes bool) {
	t.Answered = max(t.Answered, version)
	if yes {
		t.Accepted = max(t.Accepted, version)
	}
}

func (m *memStore) OwnerTerms(_ context.Context, owner string) (t OwnerTerms, _ error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for version, yes := range m.terms[owner] {
		t.add(version, yes)
	}
	return t, nil
}

func (m *memStore) AnswerTerms(_ context.Context, owner, version string, yes bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.answerTerms(owner, version, yes)
	return nil
}

func (m *memStore) answerTerms(owner, version string, yes bool) {
	if m.terms == nil {
		m.terms = map[string]map[string]bool{}
	}
	if m.terms[owner] == nil {
		m.terms[owner] = map[string]bool{}
	}
	m.terms[owner][version] = yes
}

// acceptTerms is the yes that lies in a question for the check of a Mac. An answer to this version that is there
// already, from the question about the terms alone, stays.
func (m *memStore) acceptTerms(owner, version string) {
	if _, said := m.terms[owner][version]; !said {
		m.answerTerms(owner, version, true)
	}
}

func (p *pgStore) OwnerTerms(ctx context.Context, owner string) (t OwnerTerms, _ error) {
	id, err := uuid.Parse(owner)
	if err != nil {
		return t, nil // nobody, so no answer
	}
	rows, err := p.pool.Query(ctx, `
		SELECT DISTINCT ON (version) version, yes FROM owner_terms WHERE owner_user_id = $1 ORDER BY version, id DESC`, id)
	if err != nil {
		return t, fmt.Errorf("read what an owner has agreed to: %w", err)
	}
	var version string
	var yes bool
	if _, err := pgx.ForEachRow(rows, []any{&version, &yes}, func() error {
		t.add(version, yes)
		return nil
	}); err != nil {
		return OwnerTerms{}, fmt.Errorf("read what an owner has agreed to: %w", err)
	}
	return t, nil
}

func (p *pgStore) AnswerTerms(ctx context.Context, owner, version string, yes bool) error {
	id, err := parseUUID("owner", owner)
	if err != nil {
		return ErrNotFound
	}
	return pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error { return answerTerms(ctx, tx, id, version, yes) })
}

// answerTerms adds a row, unless the last answer to this version is the same.
func answerTerms(ctx context.Context, tx pgx.Tx, owner uuid.UUID, version string, yes bool) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO owner_terms (owner_user_id, version, yes)
		SELECT $1::uuid, $2::text, $3::boolean WHERE $3::boolean IS DISTINCT FROM (
			SELECT yes FROM owner_terms WHERE owner_user_id = $1::uuid AND version = $2::text ORDER BY id DESC LIMIT 1)`,
		owner, version, yes); err != nil {
		return fmt.Errorf("keep what an owner has agreed to: %w", err)
	}
	return nil
}

// acceptTerms: see that of memStore.
func acceptTerms(ctx context.Context, tx pgx.Tx, owner uuid.UUID, version string) error {
	if _, err := tx.Exec(ctx, `
		INSERT INTO owner_terms (owner_user_id, version, yes)
		SELECT $1::uuid, $2::text, TRUE WHERE NOT EXISTS (
			SELECT 1 FROM owner_terms WHERE owner_user_id = $1::uuid AND version = $2::text)`,
		owner, version); err != nil {
		return fmt.Errorf("keep what an owner has accepted with the question for a check: %w", err)
	}
	return nil
}
