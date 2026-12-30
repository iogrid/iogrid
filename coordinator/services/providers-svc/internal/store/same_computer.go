package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A computer that is set up again has a new key, and it is still the same one for its owner (#1075).
//
// The program sends a mark of the hardware when it pairs. Among the machines of ONE owner, and only in a pairing with
// one of his codes, the same mark lets the new program go on with the entry that is there. What belongs to the
// computer and its owner stays: the id, the name, the history, what it has earned, what he has set on the website.
// What belongs to the program that was there ends: its key, each yes that was given at the computer, and the yes of
// ioGrid to private apps. For a computer without a mark its owner is asked, see SameAs.

// HardwareMark is the mark as a program has sent it: a hash over the number of the hardware. It shows itself in no
// log and in no answer, and it is not stored: see of.
type HardwareMark string

var markForm = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ReadHardwareMark reads what a program has sent. Whatever does not look like a mark is none: it must not stand in the
// way of a pairing.
func ReadHardwareMark(s string) HardwareMark {
	if !markForm.MatchString(s) {
		return ""
	}
	return HardwareMark(s)
}

// String, GoString and MarshalText keep it out of whatever is printed.
func (m HardwareMark) String() string {
	if m == "" {
		return "no mark"
	}
	return "a mark"
}

func (m HardwareMark) GoString() string             { return m.String() }
func (m HardwareMark) MarshalText() ([]byte, error) { return []byte(m.String()), nil }

// of is what is stored: the mark, bound to its owner. So the entries of two owners never show that they are one computer.
func (m HardwareMark) of(owner string) []byte {
	if m == "" {
		return nil
	}
	sum := sha256.Sum256([]byte("iogrid computer of an owner 1\n" + owner + "\n" + string(m)))
	return sum[:]
}

const (
	// speaks is how long a program that runs is silent at most. It says something every five seconds.
	speaks = 15 * time.Second
	// silent is how long a machine has not been heard when its owner is asked about it.
	silent = 5 * time.Minute
	// changesOver is how long the program from before may still speak after the new one is there. One that speaks
	// later runs next to the new one: these are two computers.
	changesOver = 2 * time.Minute

	// bySetUp stands in an audit entry where else the administrator stands, and SetUpAgain is the reason: the mark was
	// for the program that was there before. The website has words of its own for this reason
	// (web/src/lib/home/macs.ts).
	bySetUp    = "setup"
	SetUpAgain = "it was set up again, so ioGrid has to look at it once more"
)

// ErrAnotherComputer is returned when an owner says that two machines are one, and both are at work.
var ErrAnotherComputer = errors.New("store: the machine from before is still at work")

// lastPairing tells when a machine was paired last, and whether another owner has an entry with the same key.
type lastPairing func(q *Provider) (at time.Time, elsewhere bool, err error)

// sameComputer finds the entry with which p goes on: the same hardware, set up again. nil: there is none.
//
//   - One that ioGrid has stopped stays stopped: ErrBlocked, as for its old key.
//   - One whose program speaks right now is not taken: that is a copy of a disk, or two computers with one number.
//     To take it would throw a computer out that works. Its owner is asked later, when it has gone silent. Whoever
//     was only paired, and has never spoken since, is no such one: of two pairings at once one entry is left.
//   - One whose key another owner has too is not taken: who may ask for the check of that key is read from its
//     entries (ErrPairedAway).
//   - One that its owner has removed comes back, as it does with its old key: the website has promised him that. But
//     one that stands on his page goes first.
func sameComputer(p *Provider, owned []*Provider, now time.Time, last lastPairing) (*Provider, error) {
	if len(p.mark) == 0 {
		return nil, nil
	}
	var best *Provider
	for _, q := range owned {
		if !bytes.Equal(q.mark, p.mark) {
			continue
		}
		if q.Stopped() {
			return nil, ErrBlocked
		}
		at, elsewhere, err := last(q)
		if err != nil {
			return nil, err
		}
		atWork := !q.Removed() && q.LastSeenAt.After(at) && now.Sub(q.LastSeenAt) < speaks
		if elsewhere || atWork {
			continue
		}
		if best == nil || best.Removed() && !q.Removed() || best.Removed() == q.Removed() && q.LastSeenAt.After(best.LastSeenAt) {
			best = q
		}
	}
	return best, nil
}

// setUpAgain takes from p what belonged to the program that was there before, and returns the audit entries. was is
// the entry until now, p the one that goes on.
func setUpAgain(p, was *Provider) []AuditEvent {
	// Each yes that was given at the computer. The new program asks there again, and says what it was told.
	p.Capabilities = Capability{}
	p.HostInfo.DaemonVersion = ""
	p.SetUpAt = p.LastSeenAt // which is the time of this pairing
	p.BuildTrust, p.Check = was.BuildTrust, was.Check
	events := []AuditEvent{{
		ID:         uuid.NewString(),
		ProviderID: p.ID,
		Kind:       "EVENT_KIND_SCHEDULER_TRANSITION",
		OccurredAt: time.Now().UTC().Truncate(time.Microsecond),
		Metadata:   map[string]string{"transition": "set_up_again"},
	}}
	if !was.BuildTrust.At.IsZero() || was.Check.Open() {
		event, _ := markTrust(p, false, bySetUp, SetUpAgain)
		events = append(events, event)
	}
	return events
}

// takeOver stores that: the row was belongs to the key of p from now on.
func takeOver(ctx context.Context, tx pgx.Tx, p, was *Provider) ([]AuditEvent, error) {
	id, err := parseUUID("id", was.ID)
	if err != nil {
		return nil, err
	}
	// A yes of ioGrid that is given at this moment holds the lock, and we see it. One that comes later waits for us.
	if was, err = lockProvider(ctx, tx, id); err != nil {
		return nil, fmt.Errorf("lock the entry of a machine that was set up again: %w", err)
	}
	events := setUpAgain(p, was)
	if _, err := tx.Exec(ctx, `
		UPDATE providers
		   SET public_key = $2, set_up_at = $3, build_trusted_at = NULL, build_trusted_by = NULL, build_trusted_key = NULL
		 WHERE id = $1`, id, p.PublicKey, p.SetUpAt); err != nil {
		return nil, fmt.Errorf("give the entry to the new key: %w", err)
	}
	if p.Check != was.Check {
		if err := saveAnswer(ctx, tx, p, ""); err != nil {
			return nil, fmt.Errorf("answer the question for the check: %w", err)
		}
	}
	// What the program before said of itself, and has shown of itself. What its owner wants on the website stays.
	if _, err := tx.Exec(ctx, `
		UPDATE programs
		   SET said_at = NULL, changed_at = NULL, version = '', can = FALSE, state = '', wanted = '', customers = 0, why = '', pressed = ''
		 WHERE provider_id = $1`, id); err != nil {
		return nil, fmt.Errorf("forget the program from before: %w", err)
	}
	for _, table := range []string{"proofs", "room_challenges"} {
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE provider_id = $1`, id); err != nil {
			return nil, fmt.Errorf("forget the proofs of the program from before: %w", err)
		}
	}
	for i := range events {
		if _, err := insertAuditEvent(ctx, tx, &events[i]); err != nil {
			return nil, fmt.Errorf("audit that a machine was set up again: %w", err)
		}
	}
	return events, nil
}

// lastPairingIn reads it within tx.
func lastPairingIn(ctx context.Context, tx pgx.Tx) lastPairing {
	return func(q *Provider) (at time.Time, elsewhere bool, err error) {
		var last *time.Time
		err = tx.QueryRow(ctx, `
			SELECT (SELECT MAX(consumed_at) FROM pairing_tokens WHERE consumed_by = $1),
			       EXISTS (SELECT 1 FROM providers WHERE public_key = $2 AND owner_user_id <> $3)`,
			q.ID, q.PublicKey, q.OwnerUserID).Scan(&last, &elsewhere)
		if err != nil {
			return at, false, fmt.Errorf("when a machine was paired last: %w", err)
		}
		if last != nil {
			at = *last
		}
		return at, elsewhere, nil
	}
}

// lastPairing is the same here. The caller holds the lock.
func (m *memStore) lastPairing(q *Provider) (at time.Time, elsewhere bool, err error) {
	for _, t := range m.tokens {
		if t.ConsumedBy == q.ID && t.ConsumedAt != nil && t.ConsumedAt.After(at) {
			at = *t.ConsumedAt
		}
	}
	for _, o := range m.providers {
		elsewhere = elsewhere || o.OwnerUserID != q.OwnerUserID && bytes.Equal(o.PublicKey, q.PublicKey)
	}
	return at, elsewhere, nil
}

// SameAs is the machine of which its owner is asked whether the new one is it.
type SameAs struct {
	ID     string
	Name   string
	SeenAt time.Time
}

var numbered = regexp.MustCompile(` \(\d+\)$`)

// plainName is a name without the number that mergePaired gives to the second one.
func plainName(name string) string { return numbered.ReplaceAllString(name, "") }

// maybeSame returns the id of the entry of which the owner of the new machine p is asked. It is one that has the same
// mark and was at work, or one without a mark and with the same name. A name proves nothing: two computers may have
// the same one, so nothing happens before he has answered.
func maybeSame(p *Provider, owned []*Provider) string {
	var best *Provider
	var bestMark bool
	name := plainName(p.DisplayName)
	for _, q := range owned {
		mark := len(p.mark) > 0 && bytes.Equal(q.mark, p.mark)
		if q.Removed() || q.Stopped() || !mark && (len(q.mark) > 0 || name == "" || plainName(q.DisplayName) != name) {
			continue
		}
		if best == nil || mark && !bestMark || mark == bestMark && q.LastSeenAt.After(best.LastSeenAt) {
			best, bestMark = q, mark
		}
	}
	if best == nil {
		return ""
	}
	return best.ID
}

// asks reports whether an owner is still asked if a machine that was added at registered is the one that was last
// heard at seen: that one is silent, and has been since.
func asks(registered, seen, now time.Time) bool {
	return now.Sub(seen) >= silent && seen.Before(registered.Add(changesOver))
}

// heir checks that the owner of next is asked whether it is the machine old. done: he has said yes already.
func heir(next, old *Provider, owner string, now time.Time) (done bool, err error) {
	switch {
	case next.OwnerUserID != owner || old.OwnerUserID != owner || next.Removed() || next.sameAs != old.ID:
		return false, ErrNotFound
	case old.Removed():
		return true, nil
	case !asks(next.RegisteredAt, old.LastSeenAt, now):
		return false, ErrAnotherComputer
	}
	return false, nil
}

func (m *memStore) SameComputer(ctx context.Context, ownerUserID, id, old string) error {
	m.mu.Lock()
	next, was := m.providers[id], m.providers[old]
	if next == nil || was == nil {
		m.mu.Unlock()
		return ErrNotFound
	}
	if done, err := heir(next, was, ownerUserID, time.Now()); done || err != nil {
		m.mu.Unlock()
		return err
	}
	next.DisplayName, next.IsPrimary = was.DisplayName, next.IsPrimary || was.IsPrimary
	event := remove(was)
	m.mu.Unlock()
	return m.AppendAuditEvent(ctx, event)
}

func (m *memStore) OtherComputer(_ context.Context, ownerUserID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.providers[id]
	if !ok || p.OwnerUserID != ownerUserID || p.Removed() {
		return ErrNotFound
	}
	p.sameAs = ""
	return nil
}

func (p *pgStore) SameComputer(ctx context.Context, ownerUserID, idStr, oldStr string) error {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return ErrNotFound
	}
	return p.removeProvider(ctx, ownerUserID, oldStr, func(tx pgx.Tx, old *Provider) (done bool, err error) {
		next, err := lockProvider(ctx, tx, id)
		if err != nil {
			return false, err
		}
		return heir(next, old, old.OwnerUserID, time.Now())
	}, func(tx pgx.Tx, old *Provider, wasPrimary bool) error {
		_, err := tx.Exec(ctx, `UPDATE providers SET display_name = $2, is_primary = is_primary OR $3 WHERE id = $1`, id, old.DisplayName, wasPrimary)
		return err
	})
}

func (p *pgStore) OtherComputer(ctx context.Context, ownerUserID, idStr string) error {
	id, err := parseUUID("id", idStr)
	if err != nil {
		return ErrNotFound
	}
	owner, err := parseUUID("ownerUserID", ownerUserID)
	if err != nil {
		return ErrNotFound
	}
	done, err := p.pool.Exec(ctx, `
		UPDATE providers SET maybe_same_as = NULL WHERE id = $1 AND owner_user_id = $2 AND removed_at IS NULL`, id, owner)
	if err != nil {
		return fmt.Errorf("keep that two machines are two: %w", err)
	}
	if done.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
