package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrNoBuilds is returned when an owner asks for the check of a machine that builds nothing:
// the check says who may see customers' apps, and such a machine sees none.
var ErrNoBuilds = errors.New("store: the machine takes no builds")

// BuildCheck is the last question of an owner whether ioGrid checks his Mac (docs/RUNBOOKS.md
// 7.4). The zero value: he never asked. The answer is given with SetBuildTrust, and it counts
// only as long as Trusted says so.
type BuildCheck struct {
	AskedAt time.Time
	AskedBy string // user id
	// TermsVersion is the text for owners that he accepted with the question.
	TermsVersion string
	AnsweredAt   time.Time
	Yes          bool
	Reason       string
}

// Open reports whether the question waits for its answer.
func (c BuildCheck) Open() bool { return !c.AskedAt.IsZero() && c.AnsweredAt.IsZero() }

// CheckNow is the question as far as it says something about the machine as it is now. A yes for
// a key that it has no longer does not, nor does one that its owner took back by removing it:
// without the yes both would read like a no of ioGrid.
func (p *Provider) CheckNow() BuildCheck {
	if p.Check.Yes && !p.Trusted() || p.Check.Reason == removedByOwner {
		return BuildCheck{}
	}
	return p.Check
}

// ask puts a new question on p and returns the audit entry for it, nil when there is nothing to
// ask: one is open, or the Mac is checked. elsewhere: see ErrPairedAway.
func ask(p *Provider, by, termsVersion string, elsewhere bool) (*AuditEvent, error) {
	switch {
	case p.OwnerUserID != by || p.Removed():
		return nil, ErrNotFound
	case !p.canConnect():
		return nil, ErrNotTrustable
	case elsewhere:
		return nil, ErrPairedAway
	case !p.Capabilities.IOSBuildEnabled && !p.Capabilities.AndroidBuildEnabled:
		return nil, ErrNoBuilds
	case p.Trusted() || p.Check.Open():
		return nil, nil
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	p.Check = BuildCheck{AskedAt: now, AskedBy: by, TermsVersion: termsVersion}
	return &AuditEvent{
		ProviderID: p.ID,
		Kind:       "EVENT_KIND_SCHEDULER_TRANSITION",
		OccurredAt: now,
		Metadata:   map[string]string{"transition": "build_check_asked", "by": by, "terms_version": termsVersion},
	}, nil
}

// answerCheck writes the decision about the mark to the owner's question, so that he can read it
// where he asked. A yes answers only an open one. A no also replaces an earlier yes: the mark
// was taken away. It reports whether the question has changed.
func answerCheck(p *Provider, yes bool, reason string, now time.Time) bool {
	if p.Check.AskedAt.IsZero() || yes && !p.Check.Open() {
		return false
	}
	p.Check.AnsweredAt, p.Check.Yes, p.Check.Reason = now, yes, reason
	return true
}

func (m *memStore) AskForCheck(ctx context.Context, id, by, termsVersion string) (*Provider, error) {
	m.mu.Lock()
	p, ok := m.providers[id]
	if !ok {
		m.mu.Unlock()
		return nil, ErrNotFound
	}
	event, err := ask(p, by, termsVersion, m.pairedElsewhere(p))
	if err == nil {
		m.acceptTerms(by, termsVersion)
	}
	out := *p
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if event != nil {
		err = m.AppendAuditEvent(ctx, *event)
	}
	return &out, err
}

func (p *pgStore) AskForCheck(ctx context.Context, idStr, by, termsVersion string) (*Provider, error) {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return nil, ErrNotFound
	}
	var out *Provider
	var event *AuditEvent
	err = pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		var err error
		// The lock makes a second press wait for the first one and see its question.
		if out, err = lockProvider(ctx, tx, id); err != nil {
			return err
		}
		elsewhere, err := pairedElsewhere(ctx, tx, out)
		if err != nil {
			return err
		}
		if event, err = ask(out, by, termsVersion, elsewhere); err != nil {
			return err
		}
		person, err := parseUUID("by", by)
		if err != nil {
			return err
		}
		if err := acceptTerms(ctx, tx, person, termsVersion); err != nil || event == nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO build_checks (provider_id, asked_at, asked_by, terms_version) VALUES ($1, $2, $3, $4)`,
			id, out.Check.AskedAt, by, termsVersion); err != nil {
			return err
		}
		_, err = insertAuditEvent(ctx, tx, event)
		return err
	})
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrNotTrustable) || errors.Is(err, ErrPairedAway) || errors.Is(err, ErrNoBuilds) {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("ask for the check: %w", err)
	}
	if event != nil {
		p.publishAuditEvent(*event)
	}
	return out, nil
}

// saveAnswer stores what answerCheck has changed on pr, the newest question of its machine.
func saveAnswer(ctx context.Context, tx pgx.Tx, pr *Provider, by string) error {
	c := pr.Check
	_, err := tx.Exec(ctx, `
		UPDATE build_checks SET answered_at = $2, answered_by = $3, answer = $4, reason = $5
		 WHERE id = (SELECT id FROM build_checks WHERE provider_id = $1 ORDER BY asked_at DESC LIMIT 1)`,
		pr.ID, c.AnsweredAt, nullUUID(by), c.Yes, c.Reason)
	return err
}

// selectCheck is the column with the newest question of a machine, for scanCheck.
const selectCheck = `(SELECT jsonb_build_object('asked_at', c.asked_at, 'asked_by', c.asked_by, 'terms_version', c.terms_version,
	'answered_at', c.answered_at, 'answer', c.answer, 'reason', c.reason)
	FROM build_checks c WHERE c.provider_id = providers.id ORDER BY c.asked_at DESC LIMIT 1)`

func scanCheck(raw []byte) (BuildCheck, error) {
	if raw == nil {
		return BuildCheck{}, nil
	}
	var row struct {
		AskedAt      time.Time  `json:"asked_at"`
		AskedBy      string     `json:"asked_by"`
		TermsVersion string     `json:"terms_version"`
		AnsweredAt   *time.Time `json:"answered_at"`
		Answer       bool       `json:"answer"` // null leaves it false
		Reason       string     `json:"reason"`
	}
	if err := json.Unmarshal(raw, &row); err != nil {
		return BuildCheck{}, fmt.Errorf("read the question for the check: %w", err)
	}
	c := BuildCheck{AskedAt: row.AskedAt.UTC(), AskedBy: row.AskedBy, TermsVersion: row.TermsVersion}
	if row.AnsweredAt != nil {
		c.AnsweredAt, c.Yes, c.Reason = row.AnsweredAt.UTC(), row.Answer, row.Reason
	}
	return c, nil
}
